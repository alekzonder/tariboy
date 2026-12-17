// Package backup produces and restores portable agent archives (spec §12): a
// deterministic tar.gz of an agent's DB rows (generic, schema-drift tolerant)
// plus its on-disk dir, with secret values masked and workdir excluded by
// default. restore.go re-inserts on any host, id-remapping on --name.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/store"
)

// FormatVersion is the backup-archive layout version.
const FormatVersion = 1

type Options struct {
	IncludeWorkdir bool
	IncludeSecrets bool
	// Modules exports the agent's data kept by modules; nil means no modules.
	Modules ModuleExporter
}

// ModuleExporter exports the data modules keep for one agent (the
// agent.export hook). The daemon implements it over its module host.
type ModuleExporter interface {
	// Export returns each module's non-empty data of agent by module name. An
	// error (a module that keeps data but cannot export it, a failed hook)
	// fails the backup.
	Export(agent string) (map[string]json.RawMessage, error)
}

type Manifest struct {
	FormatVersion int    `json:"format_version"`
	SchemaVersion int    `json:"schema_version"`
	Agent         string `json:"agent"`
	CreatedAt     string `json:"created_at"`
}

type Meta struct {
	Manifest Manifest                    `json:"manifest"`
	Tables   map[string][]map[string]any `json:"tables"`
	// Modules holds each module's agent.export answer, by module name.
	Modules map[string]json.RawMessage `json:"modules,omitempty"`
}

// tableSpec describes how to dump one table for a single agent's backup.
// where is a parameterized clause scoping rows to the agent (the agent name is
// bound via a single ? placeholder — no string interpolation, so no injection).
// orderBy is a stable key so two dumps of the same rows are byte-identical
// across hosts (SQLite has no guaranteed row order without ORDER BY).
type tableSpec struct {
	name  string
	where string // parameterized scoping clause; exactly one ? = agent name
	// deleteWhere scopes what a forced restore deletes first, when it is
	// narrower than where (mail: the letters to the agent only).
	deleteWhere string
	orderBy     string   // stable sort key for cross-host determinism
	agentCol    string   // direct agent-scoping column ("" when scoped indirectly, e.g. mail)
	maskCols    []string // blanked unless IncludeSecrets
	// legacy is store.AgentTable.Legacy: the rows belong to a module, so the
	// core neither dumps nor restores them; restore hands an old archive's
	// rows to the module (store.LegacyModuleTables).
	legacy bool
}

// backupTables enumerates the agent-scoped tables: the store.AgentTables rows
// with a BackupOrder, in that order, then the Legacy tables in registry
// order. Every table has an explicit ORDER BY for determinism. mail holds the
// letters to and from the agent: its inbox, archive and sent letters. A
// Legacy table is neither dumped nor restored: it is listed so a restore
// hands an old archive's rows to their module and an overwrite deletes the
// agent's rows that remain in it.
var backupTables = registryBackupTables()

func registryBackupTables() []tableSpec {
	var tables, legacy []store.AgentTable
	for _, at := range store.AgentTables {
		switch {
		case at.Legacy:
			legacy = append(legacy, at)
		case at.BackupOrder > 0:
			tables = append(tables, at)
		}
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].BackupOrder < tables[j].BackupOrder })
	tables = append(tables, legacy...)
	out := make([]tableSpec, 0, len(tables))
	for _, at := range tables {
		deleteWhere := at.DeleteWhere
		if deleteWhere == "" {
			deleteWhere = at.Where
		}
		out = append(out, tableSpec{name: at.Name, where: at.Where, deleteWhere: deleteWhere, orderBy: at.OrderBy,
			agentCol: at.AgentCol, maskCols: at.MaskCols, legacy: at.Legacy})
	}
	return out
}

func Build(w io.Writer, s *store.Store, agentsDir, agentName string, opts Options, clock func() time.Time) (Manifest, error) {
	return buildWith(w, s, agentsDir, agentName, opts, clock, backupTables)
}

type backupSource struct {
	incarnation      string
	revision         uint64
	schedulerEffects int64
	pendingCalendar  bool
}

func readBackupSource(db *sql.DB, name string) (backupSource, error) {
	var source backupSource
	err := db.QueryRow(`SELECT i.incarnation, goal_config_revision,
		(SELECT count(*) FROM module_effects WHERE publisher='scheduler' AND incarnation=i.incarnation),
		NOT EXISTS (SELECT 1 FROM module_handover WHERE table_name='scheduler_handover')
			AND EXISTS (SELECT 1 FROM scheduler_handover WHERE agent=i.name AND incarnation=i.incarnation)
		FROM agents JOIN agent_identities i USING(name) WHERE name=?`, name).
		Scan(&source.incarnation, &source.revision, &source.schedulerEffects, &source.pendingCalendar)
	if err != nil {
		return source, fmt.Errorf("backup: read source %q: %w", name, err)
	}
	return source, nil
}

func buildWith(w io.Writer, s *store.Store, agentsDir, agentName string, opts Options, clock func() time.Time, specs []tableSpec) (Manifest, error) {
	if !agent.ValidName(agentName) {
		return Manifest{}, fmt.Errorf("backup: invalid agent name %q", agentName)
	}
	if clock == nil {
		clock = time.Now
	}
	sv, err := s.SchemaVersion()
	if err != nil {
		return Manifest{}, err
	}
	man := Manifest{
		FormatVersion: FormatVersion, SchemaVersion: sv, Agent: agentName,
		CreatedAt: store.FormatTime(clock()),
	}
	// Do not hold SQL connections over module calls or filesystem reads.
	before, err := readBackupSource(s.DB, agentName)
	if err != nil {
		return Manifest{}, err
	}
	tables, err := dumpTables(s.DB, agentName, opts, specs)
	if err != nil {
		return Manifest{}, err
	}
	modules, err := exportModules(opts.Modules, agentName, before.pendingCalendar)
	if err != nil {
		return Manifest{}, err
	}
	metaBytes, err := json.MarshalIndent(Meta{Manifest: man, Tables: tables, Modules: modules}, "", "  ")
	if err != nil {
		return Manifest{}, err
	}

	// Collect agent dir files (deterministic order), excluding workdir + sock.
	root := agentdir.New(agentsDir, agentName).Root
	var files []string
	if _, err := os.Stat(root); err == nil {
		err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			// Skip anything that isn't a regular file: unix sockets (a running
			// agent's <name>.sock / <name>.shim.sock, agentdir.go), fifos,
			// devices, and symlinks. os.ReadFile on a socket fails with ENXIO,
			// which used to abort the whole backup whenever the agent had an
			// in-flight iteration. Skipping by mode (not by name) covers every
			// non-regular file and matches restore's rejection of symlinks.
			if !info.Mode().IsRegular() {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			if !opts.IncludeWorkdir && (rel == "workdir" || hasPrefixDir(rel, "workdir")) {
				return nil
			}
			files = append(files, rel)
			return nil
		})
		if err != nil {
			return Manifest{}, err
		}
	}
	sort.Strings(files)

	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	mod := clock().UTC()
	writeEntry := func(name string, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: mod, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeEntry("meta.json", metaBytes); err != nil {
		return Manifest{}, err
	}
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return Manifest{}, err
		}
		if err := writeEntry("files/"+filepath.ToSlash(rel), data); err != nil {
			return Manifest{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return Manifest{}, err
	}
	if err := gz.Close(); err != nil {
		return Manifest{}, err
	}
	after, err := readBackupSource(s.DB, agentName)
	if err != nil {
		return Manifest{}, err
	}
	if before != after {
		return Manifest{}, fmt.Errorf("backup: agent %q, its Goal configuration or Scheduler state changed during backup", agentName)
	}
	return man, nil
}

// dumpTables generically dumps each backup table scoped to a single agent.
//
// Secret handling: secret VALUES live only in the secrets table and are masked
// unless opts.IncludeSecrets (see tableSpec.maskCols). The agents.env column and
// the on-disk config.json are dumped UNMASKED on purpose: in this system env is
// NON-SECRET by design — config.json and agents.env carry only plain env vars
// and the NAMES of required secrets (requires_secrets), never secret values.
// Secret values are injected at run time from the secrets table and never
// persisted into env or config. So their presence in a backup is correct, not a
// leak. If secret values could ever land in env/config, this masking model would
// be wrong and must be revisited.
func dumpTables(db *sql.DB, agent string, opts Options, specs []tableSpec) (map[string][]map[string]any, error) {
	out := map[string][]map[string]any{}
	for _, ts := range specs {
		if ts.legacy {
			continue
		}
		rows, err := db.Query(`SELECT * FROM `+ts.name+` WHERE `+ts.where+` ORDER BY `+ts.orderBy, agent)
		if err != nil {
			return nil, err
		}
		cols, err := rows.Columns()
		if err != nil {
			rows.Close()
			return nil, err
		}
		var recs []map[string]any
		for rows.Next() {
			cells := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range cells {
				ptrs[i] = &cells[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			rec := map[string]any{}
			for i, c := range cols {
				rec[c] = normalize(cells[i])
			}
			switch ts.name {
			case "agents":
				delete(rec, "schedule_rrule")
				delete(rec, "group")
			case "schedules":
				if calendarRow(rec) {
					continue
				}
			}
			if !opts.IncludeSecrets {
				for _, mc := range ts.maskCols {
					if _, ok := rec[mc]; ok {
						rec[mc] = ""
					}
				}
			}
			recs = append(recs, rec)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		out[ts.name] = recs
	}
	return out, nil
}

// exportModules asks the modules for their data of agent; an empty answer
// adds no section.
func exportModules(modules ModuleExporter, agent string, pendingCalendar bool) (map[string]json.RawMessage, error) {
	var sections map[string]json.RawMessage
	if modules != nil {
		var err error
		sections, err = modules.Export(agent)
		if err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
	}
	out := map[string]json.RawMessage{}
	for name, data := range sections {
		if len(data) > 0 && string(data) != "null" {
			out[name] = data
		}
	}
	if pendingCalendar && len(out["scheduler"]) == 0 {
		return nil, fmt.Errorf("backup: pending calendar for %q requires the scheduler module, start it and retry", agent)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalize(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	default:
		return x
	}
}

func hasPrefixDir(rel, dir string) bool {
	return len(rel) > len(dir) && rel[:len(dir)] == dir && (rel[len(dir)] == '/' || rel[len(dir)] == filepath.Separator)
}
