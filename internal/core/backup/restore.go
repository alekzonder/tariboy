package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	maxEntryBytes = 256 << 20 // 256 MiB per-entry cap (zip-bomb guard)
	maxTotalBytes = 1 << 30   // 1 GiB total decompressed cap
)

type RestoreOptions struct {
	NewName string
	Force   bool
	// Modules imports the archive's module data; nil means no modules, and
	// every module section of the archive is skipped.
	Modules ModuleImporter
	// References serializes replacement with removal and other restores.
	// Context bounds the wait for the destination marker when supplied.
	References *store.AgentReferences
	Context    context.Context
	// BeginRestore coordinates a forced overwrite with the daemon's workers.
	// Store-only callers have no manager.
	BeginRestore func(context.Context, string) (RestoreGuard, error)
}

// RestoreGuard reserves the destination through file unpack and module import.
// Busy is decided before opening the transaction. Committed retires the old
// runtime only after the row replacement succeeds.
type RestoreGuard struct {
	Busy      error
	Committed func()
	Release   func()
}

// ModuleImporter imports a module's data of a restored agent (the
// agent.import hook). The daemon implements it over its module host.
type ModuleImporter interface {
	// Available reports whether module is installed, enabled and running.
	Available(module string) bool
	// Import calls agent.import of module.
	Import(module string, req modproto.ImportRequest) error
}

// Restored is the outcome of a restore: the archive's manifest and the
// modules whose data was skipped because they are not available.
type Restored struct {
	Manifest
	// Skipped names the unavailable modules, sorted.
	Skipped []string
}

// Restore recreates an agent from an archive on any host (spec §12). It is
// path-traversal-safe (rejects escaping/symlink entries), refuses archives whose
// schema is newer than the daemon, refuses an existing target unless Force, and —
// under NewName — remaps the agent identity + id prefixes across DB rows AND the
// unpacked file paths. All DB inserts run in one transaction. Then the module
// data (the modules section, and the rows of Legacy tables of an old archive)
// goes to each available module through opts.Modules.
func Restore(r io.Reader, s *store.Store, agentsDir string, opts RestoreOptions) (Restored, error) {
	return restoreWith(r, s, agentsDir, opts, backupTables)
}

// restoreWith is Restore over the table list specs (tests mark tables Legacy).
func restoreWith(r io.Reader, s *store.Store, agentsDir string, opts RestoreOptions, specs []tableSpec) (Restored, error) {
	meta, files, err := readArchive(r)
	if err != nil {
		return Restored{}, err
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.References != nil {
		finish, err := opts.References.BeginRemoval(ctx, opts.destination(meta.Manifest))
		if err != nil {
			return Restored{}, err
		}
		defer finish()
	}
	target, exists, err := restoreTargetOf(s, agentsDir, meta.Manifest, opts)
	if err != nil {
		return Restored{}, err
	}
	if rows := meta.Tables["agents"]; len(rows) != 1 || rows[0]["name"] != target.oldName {
		return Restored{}, errors.New("restore: expected one agent matching the archive manifest")
	}
	delete(meta.Tables["agents"][0], "group") // Only the Groups section can restore membership.
	legacy := legacyRows(specs, meta.Tables)
	if err := splitCalendar(s.DB, meta, legacy); err != nil {
		return Restored{}, err
	}
	if exists && opts.References != nil {
		if err := opts.References.CheckRemoval(ctx, target.newName); err != nil {
			return Restored{}, err
		}
	}
	var guard RestoreGuard
	if exists && opts.BeginRestore != nil {
		guard, err = opts.BeginRestore(ctx, target.newName)
		if err != nil {
			return Restored{}, err
		}
		if guard.Release != nil {
			defer guard.Release()
		}
	}
	incarnation, err := restoreRows(s, specs, meta.Tables, target, exists, guard.Busy, opts.References)
	if err != nil {
		return Restored{}, err
	}
	if guard.Committed != nil {
		guard.Committed()
	}
	// Files follow the commit, so a failed transaction unpacks nothing.
	if err := unpackFiles(files, target); err != nil {
		return Restored{}, err
	}
	skipped, err := importModules(opts.Modules, meta, legacy, target, incarnation)
	if err != nil {
		return Restored{}, err
	}
	return Restored{Manifest: meta.Manifest, Skipped: skipped}, nil
}

func (opts RestoreOptions) destination(man Manifest) string {
	if opts.NewName != "" {
		return opts.NewName
	}
	return man.Agent
}

// restoreTargetOf checks the archive against the daemon and names the agent
// it is restored into, and whether that agent exists.
func restoreTargetOf(s *store.Store, agentsDir string, man Manifest, opts RestoreOptions) (restoreTarget, bool, error) {
	sv, err := s.SchemaVersion()
	if err != nil {
		return restoreTarget{}, false, err
	}
	if man.SchemaVersion > sv {
		return restoreTarget{}, false, fmt.Errorf("archive schema version %d is newer than daemon %d (data newer than binary)",
			man.SchemaVersion, sv)
	}
	// The (possibly renamed) agent name must be valid so it can never lexically
	// escape agentsDir when joined into a path, and to reject a traversing --name.
	newName := opts.destination(man)
	if !agent.ValidName(newName) {
		return restoreTarget{}, false, fmt.Errorf("restore: invalid agent name %q", newName)
	}

	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM agents WHERE name=?`, newName).Scan(&n); err != nil {
		return restoreTarget{}, false, err
	}
	exists := n > 0
	if exists && !opts.Force {
		return restoreTarget{}, false, fmt.Errorf("agent %q already exists (use --force to overwrite)", newName)
	}
	return restoreTarget{agentsDir: agentsDir, oldName: man.Agent, newName: newName}, exists, nil
}

// legacyModule returns the module that owns a legacy table
// (store.LegacyModuleTables), or "".
func legacyModule(table string) string {
	for module, tables := range store.LegacyModuleTables {
		if slices.Contains(tables, table) {
			return module
		}
	}
	return ""
}

// legacyRows groups the archive's rows of Legacy tables by the module that
// owns them; the core does not restore these rows.
func legacyRows(specs []tableSpec, tables map[string][]map[string]any) map[string]map[string][]map[string]any {
	out := map[string]map[string][]map[string]any{}
	for _, ts := range specs {
		module := legacyModule(ts.name)
		if !ts.legacy || len(tables[ts.name]) == 0 || module == "" {
			continue
		}
		if out[module] == nil {
			out[module] = map[string][]map[string]any{}
		}
		out[module][ts.name] = tables[ts.name]
	}
	return out
}

// importModules hands each module its section of the archive and its legacy
// rows. An unavailable module is skipped and returned, sorted. The core rows
// are committed by now, so a failed import is reported as the agent restored
// without that module's data; the other modules are still imported.
func importModules(imp ModuleImporter, meta Meta, legacy map[string]map[string][]map[string]any, target restoreTarget, incarnation string) ([]string, error) {
	var names []string
	for name := range meta.Modules {
		names = append(names, name)
	}
	for name := range legacy {
		if _, ok := meta.Modules[name]; !ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	sort.Strings(names)
	agentDir, err := filepath.Abs(agentdir.New(target.agentsDir, target.newName).Root)
	if err != nil {
		return nil, err
	}
	var skipped, failed []string
	var errs []error
	for _, name := range names {
		if imp == nil || !imp.Available(name) {
			skipped = append(skipped, name)
			continue
		}
		req := modproto.ImportRequest{Agent: target.newName, OldName: target.oldName, AgentDir: agentDir,
			Data: meta.Modules[name], LegacyTables: legacy[name], Incarnation: incarnation}
		if err := imp.Import(name, req); err != nil {
			failed = append(failed, name)
			errs = append(errs, fmt.Errorf("module %s: %w", name, err))
		}
	}
	if len(errs) > 0 {
		return skipped, fmt.Errorf("agent %q was restored, but the data of module %s was not: %w; restore again with --force once the module works",
			target.newName, strings.Join(failed, ", "), errors.Join(errs...))
	}
	return skipped, nil
}

// restoreTarget names the agent an archive is restored into.
type restoreTarget struct {
	agentsDir string
	oldName   string
	newName   string
}

// restoreRows writes the archive's rows in one transaction: any failure before
// the commit rolls back everything, including the deletes of an overwrite.
func restoreRows(s *store.Store, specs []tableSpec, tables map[string][]map[string]any, target restoreTarget, exists bool, busy error, refs *store.AgentReferences) (string, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := writeRestoreRows(tx, specs, tables, target, exists); err != nil {
		return "", err
	}
	// A pool or module reference must still report its foreign-key failure.
	if busy != nil {
		return "", busy
	}
	// Bind before commit so even the first reader of the new row sees the
	// original revision, regardless of later Goal configuration changes.
	var incarnation string
	var revision uint64
	err = tx.QueryRow(`SELECT i.incarnation, a.goal_config_revision FROM agents a
		JOIN agent_identities i ON i.name=a.name WHERE a.name=?
		AND typeof(i.incarnation)='text' AND typeof(a.goal_config_revision)='integer'`, target.newName).Scan(&incarnation, &revision)
	if err != nil {
		return "", err
	}
	if refs != nil {
		if err := refs.BindRestore(target.newName, incarnation, revision); err != nil {
			return "", err
		}
	}
	return incarnation, tx.Commit()
}

func writeRestoreRows(tx *sql.Tx, specs []tableSpec, tables map[string][]map[string]any, target restoreTarget, exists bool) error {
	if exists {
		// Delete children-first (reverse table order) so an indirectly scoped
		// table is cleared while its parent rows still exist. Generic +
		// transactional so restore is idempotent. A legacy table's rows of
		// the overwritten agent go too, as they do with a removed agent.
		for i := len(specs) - 1; i >= 0; i-- {
			ts := specs[i]
			if _, err := tx.Exec(`DELETE FROM `+ts.name+` WHERE `+ts.deleteWhere, target.newName); err != nil {
				return err
			}
		}
	}
	idMaps, err := buildIDMaps(tx, tables, target.oldName, target.newName)
	if err != nil {
		return err
	}
	for _, ts := range specs {
		if ts.legacy {
			continue // the owning module imports these rows
		}
		if err := restoreTable(tx, ts, tables[ts.name], target, idMaps); err != nil {
			return err
		}
	}
	return nil
}

func restoreTable(tx *sql.Tx, ts tableSpec, recs []map[string]any, target restoreTarget, idMaps map[string]map[string]string) error {
	if len(recs) == 0 {
		return nil
	}
	live, err := liveColumns(tx, ts.name)
	if err != nil {
		return err
	}
	for _, rec := range recs {
		row := remapRow(rec, ts, target.oldName, target.newName, idMaps)
		if ts.name == "mail" {
			// The live table numbers its rows; a letter the agent sent
			// survives its removal and is not inserted twice.
			delete(row, "seq")
			var present int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM mail WHERE id = ?`, row["id"]).Scan(&present); err != nil {
				return err
			}
			if present > 0 {
				continue
			}
		}
		for c := range row {
			if !live[c] {
				return fmt.Errorf("restore: archive column %q is not in table %s", c, ts.name)
			}
		}
		if err := insertRow(tx, ts.name, row); err != nil {
			return err
		}
	}
	return nil
}

// unpackFiles writes the archive's files under the (possibly renamed) agent root.
func unpackFiles(files map[string][]byte, target restoreTarget) error {
	root := agentdir.New(target.agentsDir, target.newName).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, rel := range names {
		outRel := remapPath(rel, target.oldName, target.newName)
		dest := filepath.Join(root, outRel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dest, files[rel], 0o600); err != nil {
			return err
		}
	}
	return nil
}

// readArchive parses the tar.gz, returning the meta and the files/ payloads
// keyed by their (validated, traversal-safe) relative path. Only regular files
// are accepted — symlink/hardlink/device/dir entries are rejected.
func readArchive(r io.Reader) (Meta, map[string][]byte, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return Meta{}, nil, err
	}
	tr := tar.NewReader(gz)
	var meta Meta
	haveMeta := false
	files := map[string][]byte{}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Meta{}, nil, err
		}
		if h.Typeflag != tar.TypeReg {
			return Meta{}, nil, fmt.Errorf("archive entry %q is not a regular file", h.Name)
		}
		if h.Size > maxEntryBytes {
			return Meta{}, nil, fmt.Errorf("archive entry %q exceeds size cap", h.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxEntryBytes+1))
		if err != nil {
			return Meta{}, nil, err
		}
		if int64(len(data)) > maxEntryBytes {
			return Meta{}, nil, fmt.Errorf("archive entry %q exceeds size cap", h.Name)
		}
		total += int64(len(data))
		if total > maxTotalBytes {
			return Meta{}, nil, fmt.Errorf("archive exceeds total size cap")
		}
		switch {
		case h.Name == "meta.json":
			if err := decodeArchiveMeta(data, &meta); err != nil {
				return Meta{}, nil, err
			}
			haveMeta = true
		case strings.HasPrefix(h.Name, "files/"):
			rel := strings.TrimPrefix(h.Name, "files/")
			if !safeRel(rel) {
				return Meta{}, nil, fmt.Errorf("unsafe archive path %q", h.Name)
			}
			files[rel] = data
		default:
			return Meta{}, nil, fmt.Errorf("unexpected archive entry %q", h.Name)
		}
	}
	if !haveMeta {
		return Meta{}, nil, fmt.Errorf("archive missing meta.json")
	}
	return meta, files, nil
}

// Decode Goal revisions directly into SQLite integers. Other numeric cells,
// including rows sent to Scripts, retain the original float64 conversion.
func decodeArchiveMeta(data []byte, meta *Meta) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(meta); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("restore: trailing data in meta.json")
	}
	for table, rows := range meta.Tables {
		for _, row := range rows {
			for column, value := range row {
				number, ok := value.(json.Number)
				if table == "agents" && column == "goal_config_revision" {
					revision, err := number.Int64()
					if !ok || err != nil || revision < 0 {
						return errors.New("restore: invalid goal_config_revision")
					}
					row[column] = revision
				} else if ok {
					f, err := number.Float64()
					if err != nil {
						return err
					}
					row[column] = f
				}
			}
		}
	}
	return nil
}

// safeRel confirms a cleaned relative path stays within the destination: no
// absolute path and no ".." segment that could escape the agent root.
func safeRel(rel string) bool {
	if rel == "" || filepath.IsAbs(rel) {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || strings.Contains(clean, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// remapRow returns rec with the agent-scoping column set to newName and only
// references to rows actually owned by this archive replaced from idMaps.
func remapRow(rec map[string]any, ts tableSpec, oldName, newName string, ids map[string]map[string]string) map[string]any {
	if oldName == newName {
		return rec
	}
	out := map[string]any{}
	for k, v := range rec {
		out[k] = v
	}
	if ts.agentCol != "" {
		if _, ok := out[ts.agentCol]; ok {
			out[ts.agentCol] = newName
		}
	}
	if ts.name == "mail" || ts.name == "schedules" {
		for _, col := range []string{"sender", "recipient"} {
			if out[col] == "agent:"+oldName {
				out[col] = "agent:" + newName
			}
		}
	}
	for _, ref := range remapRefs[ts.name] {
		if value, ok := out[ref.column].(string); ok && value != "" {
			if mapped, owned := ids[ref.owner][value]; owned {
				out[ref.column] = mapped
			}
		}
	}
	if ts.name == "schedules" {
		remapDeadlineTemplate(out, rec, oldName, newName)
	}
	return out
}

type remapRef struct {
	column string
	owner  string
}

// remapRefs identifies ownership rather than merely columns that look like IDs.
// A letter may answer a letter outside this archive, and optional iteration
// references may be empty; neither is owned by this archive and both must
// survive a rename byte-for-byte.
var remapRefs = map[string][]remapRef{
	"iterations":  {{"id", "iterations"}},
	"ai_requests": {{"id", "ai_requests"}, {"iteration", "iterations"}},
	"schedules":   {{"id", "schedules"}, {"correlation_id", "mail"}},
	"mail":        {{"id", "mail"}, {"in_reply_to", "mail"}, {"answer_id", "mail"}, {"produced_in_iteration", "iterations"}},
}

func buildIDMaps(tx *sql.Tx, tables map[string][]map[string]any, oldName, newName string) (map[string]map[string]string, error) {
	result := map[string]map[string]string{}
	if oldName == newName {
		return result, nil
	}
	// The rows of a Legacy table go to their module, which maps its own ids.
	for _, table := range []string{"iterations", "ai_requests", "schedules", "mail"} {
		mapped := map[string]string{}
		reserved := map[string]bool{}
		for _, row := range tables[table] {
			oldID, ok := row["id"].(string)
			if !ok || oldID == "" {
				continue
			}
			candidate := remapID(oldID, oldName, newName)
			base := candidate
			for suffix := 2; ; suffix++ {
				var count int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE id=?`, candidate).Scan(&count); err != nil {
					return nil, err
				}
				if count == 0 && !reserved[candidate] {
					break
				}
				candidate = fmt.Sprintf("%s-restored-%d", base, suffix)
			}
			mapped[oldID] = candidate
			reserved[candidate] = true
		}
		result[table] = mapped
	}
	return result, nil
}

// remapPath re-prefixes each path segment beginning <old>- to <new>- (the
// iterations/<old>-…/ and archive/<old>-….tar.gz dir names).
func remapPath(rel, oldName, newName string) string {
	if oldName == newName {
		return rel
	}
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = reprefix(s, oldName, newName)
	}
	return strings.Join(segs, "/")
}

func reprefix(s, oldName, newName string) string {
	if strings.HasPrefix(s, oldName+"-") {
		return newName + "-" + strings.TrimPrefix(s, oldName+"-")
	}
	return s
}

func remapID(s, oldName, newName string) string {
	for _, prefix := range []string{"scr-", "srun-"} {
		if strings.HasPrefix(s, prefix+oldName+"-") {
			return prefix + newName + "-" + strings.TrimPrefix(s, prefix+oldName+"-")
		}
	}
	if remapped := reprefix(s, oldName, newName); remapped != s {
		return remapped
	}
	// Letter ids are opaque and do not start with the agent name. A rename
	// restored into the source database must still allocate a distinct key.
	// Prefixing the entire opaque value is deterministic and the same
	// transformation is applied to the letters' references to each other.
	return newName + "-" + s
}

// liveColumns returns the column names of table in the live schema. Archive
// column names are untrusted, so restore only inserts columns listed here.
func liveColumns(tx interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// insertRow builds a parameterized INSERT from the row's column map (column
// names captured from the dump and checked against the live schema by the
// caller, so it survives added columns — they take their SQL defaults).
// Columns are sorted for deterministic statements and quoted so a reserved
// word is never emitted bare. A registered time column is
// written in store.TimeLayout, so an older backup restores canonical values; a
// value that is not a time is kept as it is.
func insertRow(tx *sql.Tx, table string, row map[string]any) error {
	cols := make([]string, 0, len(row))
	for c := range row {
		cols = append(cols, c)
	}
	sort.Strings(cols)
	quoted := make([]string, len(cols))
	ph := make([]string, len(cols))
	args := make([]any, len(cols))
	for i, c := range cols {
		quoted[i] = `"` + c + `"`
		ph[i] = "?"
		args[i] = row[c]
		if v, ok := row[c].(string); ok && store.IsTimeColumn(table, c) {
			args[i], _ = store.NormalizeTimeValue(v)
		}
	}
	q := "INSERT INTO " + table + " (" + strings.Join(quoted, ",") + ") VALUES (" + strings.Join(ph, ",") + ")"
	_, err := tx.Exec(q, args...)
	return err
}
