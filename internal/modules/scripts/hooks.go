package scripts

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// exportData is the module's data of one agent in an agent archive: the rows
// of its three tables, in the module's column set.
type exportData struct {
	Tables map[string][]map[string]any `json:"tables"`
}

// ImportResult is the answer of agent.import: the rows written per table.
type ImportResult struct {
	Scripts int `json:"scripts"`
	Runs    int `json:"script_runs"`
	Results int `json:"script_result_outbox"`
}

// SnapshotResult is the answer of data.snapshot.
type SnapshotResult struct {
	Path string `json:"path"`
}

func badHook(msg string) error {
	return modkit.Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: msg}
}

// decodeHook decodes a hook body with numbers kept exact.
func decodeHook(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return badHook("invalid hook body: " + err.Error())
	}
	return nil
}

// hookExport answers agent.export with the agent's rows of the three tables.
func (m *Module) hookExport(_ context.Context, body json.RawMessage) (any, error) {
	var req modproto.ExportRequest
	if err := decodeHook(body, &req); err != nil {
		return nil, err
	}
	if !agentNameRE.MatchString(req.Agent) {
		return nil, badHook("invalid agent name")
	}
	return m.with(func(s *state) (any, error) {
		tables, err := s.st.exportAgent(req.Agent)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(exportData{Tables: tables})
		if err != nil {
			return nil, err
		}
		return modproto.ExportResponse{Data: raw}, nil
	})
}

// hookImport answers agent.import as the daemon's backup restore wrote the
// script rows: in one transaction the target agent's rows are deleted (the
// core calls the hook only for a restore it allowed, so rows present belong
// to the agent being overwritten or to a removed agent of that name), then
// the rows of an export of this module (data) or of an old archive
// (legacy_tables, the daemon's column set) are written under the agent's
// name. The run files are renamed after the commit.
func (m *Module) hookImport(_ context.Context, body json.RawMessage) (any, error) {
	var req modproto.ImportRequest
	if err := decodeHook(body, &req); err != nil {
		return nil, err
	}
	in, err := importInput(req)
	if err != nil {
		return nil, err
	}
	return m.with(func(s *state) (any, error) {
		if s.sup != nil {
			// As a removal does: no process of the overwritten agent keeps
			// running or completes a row the import writes.
			if err := s.sup.CancelAgentRuns(in.newName, time.Time{}); err != nil {
				return nil, publicError(in.newName, err)
			}
		}
		result, renames, err := s.st.importAgent(in)
		if err != nil {
			return nil, err
		}
		renameRunFiles(m.cfg.Log, in.agentDir, renames)
		if s.sup != nil {
			s.sup.Wake()
		}
		return result, nil
	})
}

// agentImport is a checked agent.import request.
type agentImport struct {
	oldName, newName, agentDir string
	tables                     map[string][]map[string]any
}

func importInput(req modproto.ImportRequest) (agentImport, error) {
	in := agentImport{oldName: req.OldName, newName: req.Agent, agentDir: req.AgentDir}
	if in.oldName == "" {
		in.oldName = in.newName
	}
	if !agentNameRE.MatchString(in.newName) || !agentNameRE.MatchString(in.oldName) {
		return agentImport{}, badHook("invalid agent name")
	}
	if !filepath.IsAbs(in.agentDir) {
		return agentImport{}, badHook("agent_dir must be an absolute path")
	}
	in.agentDir = filepath.Clean(in.agentDir)
	in.tables = req.LegacyTables
	if len(req.Data) > 0 && string(req.Data) != "null" {
		var data exportData
		if err := decodeHook(req.Data, &data); err != nil {
			return agentImport{}, err
		}
		in.tables = data.Tables
	}
	if err := validateArchive(in.tables); err != nil {
		return agentImport{}, err
	}
	return in, nil
}

// validateArchive rejects an archive whose script id, run id, outbox key or
// outbox run id is empty or could leave a directory: a run id names its log
// file under <agent_dir>/scripts.
func validateArchive(tables map[string][]map[string]any) error {
	checks := map[string][]string{
		"scripts":              {"id"},
		"script_runs":          {"id"},
		"script_result_outbox": {"idempotency_key", "run_id"},
	}
	for _, table := range legacyTables {
		for i, row := range tables[table] {
			for _, col := range checks[table] {
				if v, _ := row[col].(string); !safeID(v) {
					return modkit.Error{Status: http.StatusBadRequest, Code: "invalid_archive",
						Msg: fmt.Sprintf("archive %s row %d has an invalid %s", table, i, col)}
				}
			}
		}
	}
	return nil
}

// safeID reports whether v is a non-empty id without a path separator, a
// parent reference or a NUL.
func safeID(v string) bool {
	return v != "" && !strings.ContainsAny(v, "/\\\x00") && !strings.Contains(v, "..")
}

// runRename is a run whose id changes with the agent name; its files under
// the agent's scripts directory follow.
type runRename struct{ from, to string }

// importPlan is the rows to write, already rewritten for the new name.
type importPlan struct {
	tables  map[string][]map[string]any
	renames []runRename
}

// planImport rewrites the rows for the new agent name the way the daemon's
// backup restore did (internal/core/backup/restore.go): the agent column, the ids
// the archive owns by ids (see buildIDMaps), the references to them, and the
// outbox key and payload. The log path of a run is never taken from the
// archive: it is recomputed under the agent directory, and the run's files
// follow its final id.
func planImport(in agentImport, ids map[string]map[string]string) importPlan {
	plan := importPlan{tables: map[string][]map[string]any{}}
	for _, table := range legacyTables {
		for _, rec := range in.tables[table] {
			row := remapRow(rec, table, in.newName, ids)
			switch table {
			case "script_runs":
				oldID, _ := rec["id"].(string)
				newID, _ := row["id"].(string)
				if logPath, _ := row["log_path"].(string); logPath != "" {
					row["log_path"] = runLogPath(in.agentDir, newID)
				}
				if oldID != "" && oldID != newID {
					plan.renames = append(plan.renames, runRename{from: oldID, to: newID})
				}
			case "script_result_outbox":
				remapResultOutbox(row, rec, in, ids)
			}
			plan.tables[table] = append(plan.tables[table], row)
		}
	}
	return plan
}

func runLogPath(agentDir, runID string) string {
	return filepath.Join(agentDir, "scripts", runID+".log")
}

// remapRow returns rec with the agent column set to newName and the
// references to rows of the archive replaced.
func remapRow(rec map[string]any, table, newName string, ids map[string]map[string]string) map[string]any {
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		out[k] = v
	}
	out["agent"] = newName
	refs := map[string][][2]string{
		"scripts":     {{"id", "scripts"}},
		"script_runs": {{"id", "script_runs"}, {"script_id", "scripts"}},
	}
	for _, ref := range refs[table] {
		if value, ok := out[ref[0]].(string); ok && value != "" {
			if mapped, owned := ids[ref[1]][value]; owned {
				out[ref[0]] = mapped
			}
		}
	}
	return out
}

// remapResultOutbox is the daemon's remapScriptResultOutbox: a result may
// outlive its script and run rows, so an id the archive does not own is
// remapped by its prefix; the key follows the run id, and the payload follows
// the ids and the log path.
func remapResultOutbox(row, original map[string]any, in agentImport, ids map[string]map[string]string) {
	if in.oldName != in.newName {
		for _, ref := range [][2]string{{"script_id", "scripts"}, {"run_id", "script_runs"}} {
			originalID, _ := original[ref[0]].(string)
			if mapped, ok := ids[ref[1]][originalID]; ok {
				row[ref[0]] = mapped
			} else if originalID != "" {
				row[ref[0]] = remapID(originalID, in.oldName, in.newName)
			}
		}
	}
	runID, _ := row["run_id"].(string)
	row["idempotency_key"] = "script-result:" + runID
	payloadText, _ := row["payload"].(string)
	if payloadText == "" {
		return
	}
	payload := map[string]any{}
	if json.Unmarshal([]byte(payloadText), &payload) != nil {
		return
	}
	payload["script_id"] = row["script_id"]
	payload["run_id"] = runID
	if logPath, _ := payload["log_path"].(string); logPath != "" {
		payload["log_path"] = runLogPath(in.agentDir, runID)
	}
	if encoded, err := json.Marshal(payload); err == nil {
		row["payload"] = string(encoded)
	}
}

// remapID is the daemon's backup remapID: scr-<old>- and srun-<old>- become
// scr-<new>- and srun-<new>-, an id starting <old>- gets <new>-, and any other
// id is prefixed with <new>-.
func remapID(s, oldName, newName string) string {
	if oldName == newName {
		return s
	}
	for _, prefix := range []string{"scr-", "srun-"} {
		if strings.HasPrefix(s, prefix+oldName+"-") {
			return prefix + newName + "-" + strings.TrimPrefix(s, prefix+oldName+"-")
		}
	}
	if strings.HasPrefix(s, oldName+"-") {
		return newName + "-" + strings.TrimPrefix(s, oldName+"-")
	}
	return newName + "-" + s
}

// errImportConflict rejects an import whose result is taken by a row of
// another agent (an orphan result remapped onto an existing one).
func errImportConflict(agent string) error {
	return modkit.Error{Status: http.StatusConflict, Code: "conflict",
		Msg: "agent " + agent + ": a script row of the archive is taken by another agent's row"}
}

// buildIDMaps is the daemon's buildIDMaps for the two script tables: under a
// new name an id the archive owns becomes remapID of it, and one already used
// by a row of the table, or earlier in the same archive, gets the suffix
// -restored-N. Under the same name ids are kept.
func buildIDMaps(tx *sql.Tx, in agentImport) (map[string]map[string]string, error) {
	result := map[string]map[string]string{"scripts": {}, "script_runs": {}}
	if in.oldName == in.newName {
		return result, nil
	}
	for _, table := range []string{"scripts", "script_runs"} {
		reserved := map[string]bool{}
		for _, row := range in.tables[table] {
			oldID, _ := row["id"].(string)
			candidate := remapID(oldID, in.oldName, in.newName)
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
			result[table][oldID] = candidate
			reserved[candidate] = true
		}
	}
	return result, nil
}

// importAgent deletes the target agent's rows and writes the archive's rows
// in one transaction, so any failure writes nothing. It returns the runs
// whose files are to be renamed.
func (s *Store) importAgent(in agentImport) (ImportResult, []runRename, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ImportResult{}, nil, err
	}
	defer tx.Rollback()
	// Children first, as the daemon's restore deleted them.
	for i := len(legacyTables) - 1; i >= 0; i-- {
		if _, err := tx.Exec(`DELETE FROM `+legacyTables[i]+` WHERE agent=?`, in.newName); err != nil {
			return ImportResult{}, nil, err
		}
	}
	ids, err := buildIDMaps(tx, in)
	if err != nil {
		return ImportResult{}, nil, err
	}
	plan := planImport(in, ids)
	for _, table := range legacyTables {
		cols, err := tableColumns(tx, table)
		if err != nil {
			return ImportResult{}, nil, err
		}
		for i, row := range plan.tables[table] {
			if err := insertRow(tx, table, cols, row, false); err != nil {
				if modkit.IsUniqueViolation(err) {
					return ImportResult{}, nil, errImportConflict(in.newName)
				}
				return ImportResult{}, nil, fmt.Errorf("import %s row %d: %w", table, i, err)
			}
		}
	}
	// A removal event of this agent older than now describes a removal that
	// happened before this restore: onEvent skips it (see restoredKey).
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		restoredKey(in.newName), modkit.FormatTime(s.clock())); err != nil {
		return ImportResult{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return ImportResult{}, nil, err
	}
	return ImportResult{Scripts: len(plan.tables["scripts"]), Runs: len(plan.tables["script_runs"]),
		Results: len(plan.tables["script_result_outbox"])}, plan.renames, nil
}

// renameRunFiles renames the files of each renamed run under
// <agentDir>/scripts: <old id>.log, <old id>.state and any other <old id>.*
// file. A missing directory or file is fine; a target that exists is left
// alone and logged.
func renameRunFiles(log *slog.Logger, agentDir string, renames []runRename) {
	if len(renames) == 0 {
		return
	}
	dir := filepath.Join(agentDir, "scripts")
	entries, err := os.ReadDir(dir)
	if err != nil {
		logCleanup(log, "read agent scripts directory", err, "dir", dir)
		return
	}
	for _, rn := range renames {
		for _, e := range entries {
			rest, ok := strings.CutPrefix(e.Name(), rn.from+".")
			if !ok || !e.Type().IsRegular() {
				continue
			}
			from, to := filepath.Join(dir, e.Name()), filepath.Join(dir, rn.to+"."+rest)
			if _, err := os.Lstat(to); err == nil {
				log.Warn("script run file not renamed: target exists", "from", from, "to", to)
				continue
			}
			logCleanup(log, "rename script run file", os.Rename(from, to), "from", from, "to", to)
		}
	}
}

// exportAgent returns the agent's rows of the three tables, ordered by key.
func (s *Store) exportAgent(agent string) (map[string][]map[string]any, error) {
	out := map[string][]map[string]any{}
	order := map[string]string{"scripts": "id", "script_runs": "id", "script_result_outbox": "idempotency_key"}
	for _, table := range legacyTables {
		rows, err := s.db.Query(`SELECT * FROM `+table+` WHERE agent=? ORDER BY `+order[table], agent)
		if err != nil {
			return nil, err
		}
		recs, err := scanRows(rows)
		if err != nil {
			return nil, err
		}
		out[table] = recs
	}
	return out, nil
}

func scanRows(rows *sql.Rows) ([]map[string]any, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		rec := make(map[string]any, len(cols))
		for i, c := range cols {
			if b, ok := values[i].([]byte); ok {
				values[i] = string(b)
			}
			rec[c] = values[i]
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// hookSnapshot answers data.snapshot: a consistent copy of the database at
// <dir>/scripts.db. dir must be absolute; it is created with mode 0700; an
// existing copy is not overwritten.
func (m *Module) hookSnapshot(ctx context.Context, body json.RawMessage) (any, error) {
	var req modproto.SnapshotRequest
	if err := decodeHook(body, &req); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(req.Dir) {
		return nil, badHook("dir must be an absolute path")
	}
	target := filepath.Join(filepath.Clean(req.Dir), dbFile)
	return m.with(func(s *state) (any, error) {
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(target); err == nil {
			return nil, modkit.Error{Status: http.StatusConflict, Code: "conflict", Msg: "snapshot " + target + " exists"}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if _, err := s.st.db.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
			return nil, err
		}
		return SnapshotResult{Path: target}, nil
	})
}

// hookStop answers module.stop once the supervisor has stopped for the
// reason: handoff leaves the runs to the next process, stop and disable
// interrupt them. An unknown reason is a stop.
func (m *Module) hookStop(_ context.Context, body json.RawMessage) (any, error) {
	var req modproto.StopRequest
	if err := decodeHook(body, &req); err != nil {
		return nil, err
	}
	reason := req.Reason
	switch reason {
	case modproto.StopReasonHandoff, modproto.StopReasonDisable, modproto.StopReasonStop:
	default:
		reason = modproto.StopReasonStop
	}
	// Once the reason is set, Start sees it whatever point it is at: before
	// the supervisor starts, when it serves, or when it shuts down.
	m.setStopReason(reason)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cur != nil && m.cur.sup != nil {
		m.cur.sup.Stop(m.reason)
	}
	return struct{}{}, nil
}
