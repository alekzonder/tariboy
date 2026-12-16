package scripts

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// importLegacy posts agent.import of tables for agent (from oldName) and
// returns the status and envelope.
func importLegacy(t *testing.T, h http.Handler, agent, oldName, agentDir string, tables map[string][]map[string]any) (int, envelope) {
	t.Helper()
	return callHook(t, h, modproto.HookAgentImport,
		modproto.ImportRequest{Agent: agent, OldName: oldName, AgentDir: agentDir, LegacyTables: tables})
}

func idsOf(t *testing.T, st *Store, table, agent string) []string {
	t.Helper()
	rows, err := st.db.Query(`SELECT id FROM `+table+` WHERE agent=? ORDER BY id`, agent)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

// TestImportOverwritesTheTargetAgent ports the --force part of the daemon's
// TestRestoreUnderNewName, and the same-name restore: the rows the target
// agent had are replaced by the archive's, so restoring twice is idempotent
// and rows created in between are gone.
func TestImportOverwritesTheTargetAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ agent, oldName, scriptID string }{
		{"clone", "bot", "clone-scr-1"},
		{"bot", "", "bot-scr-1"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			st := newStore(t)
			h := storeModule(t, st)
			agentDir := t.TempDir()
			if status, env := importLegacy(t, h, tc.agent, tc.oldName, agentDir, legacyArchiveTables(t)); status != 200 {
				t.Fatalf("first import = %d %+v", status, env.Error)
			}
			finishedScript(t, st, tc.agent, "made-after-the-backup")
			finishedScript(t, st, "other", "kept")
			if status, env := importLegacy(t, h, tc.agent, tc.oldName, agentDir, legacyArchiveTables(t)); status != 200 {
				t.Fatalf("force import = %d %+v", status, env.Error)
			}
			if got := agentRowCounts(t, st, tc.agent); got != [3]int{1, 1, 1} {
				t.Fatalf("rows after the overwrite = %v", got)
			}
			if ids := idsOf(t, st, "scripts", tc.agent); len(ids) != 1 || ids[0] != tc.scriptID {
				t.Fatalf("script ids = %v, want [%s] (no -restored suffix for the agent's own rows)", ids, tc.scriptID)
			}
			if got := agentRowCounts(t, st, "other"); got != [3]int{1, 1, 1} {
				t.Fatalf("rows of another agent = %v", got)
			}
		})
	}
}

// TestImportUnderANewNameSuffixesTakenIDs ports the collision case of the
// daemon's buildIDMaps (TestRestoreRenameMapsOwnedIDs...): a remapped id
// already used by another agent's row gets -restored-2, and the references,
// the outbox key and payload, the log path and the log file follow it.
func TestImportUnderANewNameSuffixesTakenIDs(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO scripts(id,agent,name,description,command,mode,state,created_at) VALUES('clone-scr-1','other','n','d','c','once','completed','2026-01-01T00:00:00Z')`)
	exec(`INSERT INTO script_runs(id,script_id,agent,status,created_at) VALUES('clone-run-1','clone-scr-1','other','succeeded','2026-01-01T00:00:00Z')`)
	agentDir := filepath.Join(t.TempDir(), "agents", "clone")
	if err := os.MkdirAll(filepath.Join(agentDir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "scripts", "bot-run-1.log"), []byte("script output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, env := importLegacy(t, storeModule(t, st), "clone", "bot", agentDir, legacyArchiveTables(t)); status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	const scriptID, runID = "clone-scr-1-restored-2", "clone-run-1-restored-2"
	run, err := st.GetRun("clone", runID)
	if err != nil || run.ScriptID != scriptID {
		t.Fatalf("run = %#v %v", run, err)
	}
	wantLog := filepath.Join(agentDir, "scripts", runID+".log")
	if run.LogPath != wantLog {
		t.Fatalf("log path = %q, want %q", run.LogPath, wantLog)
	}
	if data, err := os.ReadFile(wantLog); err != nil || string(data) != "script output\n" {
		t.Fatalf("log file under the final id: %q %v", data, err)
	}
	var key, outboxScript, outboxRun, payload string
	if err := st.db.QueryRow(`SELECT idempotency_key,script_id,run_id,payload FROM script_result_outbox WHERE agent='clone'`).
		Scan(&key, &outboxScript, &outboxRun, &payload); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	_ = json.Unmarshal([]byte(payload), &decoded)
	if key != "script-result:"+runID || outboxScript != scriptID || outboxRun != runID ||
		decoded["run_id"] != runID || decoded["script_id"] != scriptID || decoded["log_path"] != wantLog {
		t.Fatalf("outbox key=%q script=%q run=%q payload=%s", key, outboxScript, outboxRun, payload)
	}
	if got := agentRowCounts(t, st, "other"); got != [3]int{1, 1, 0} {
		t.Fatalf("rows of the other agent = %v", got)
	}
}

// TestImportSuffixesIDsTakenEarlierInTheArchive: two ids of one archive that
// remap to the same id (bot-scr-1 and scr-1 both become clone-scr-1) are kept
// apart with -restored-2, each run keeping its own script and log file.
func TestImportSuffixesIDsTakenEarlierInTheArchive(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	tables := legacyArchiveTables(t)
	script2 := map[string]any{}
	for k, v := range tables["scripts"][0] {
		script2[k] = v
	}
	script2["id"] = "scr-1"
	run2 := map[string]any{}
	for k, v := range tables["script_runs"][0] {
		run2[k] = v
	}
	run2["id"], run2["script_id"] = "run-1", "scr-1"
	tables["scripts"] = append(tables["scripts"], script2)
	tables["script_runs"] = append(tables["script_runs"], run2)
	delete(tables, "script_result_outbox")
	agentDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(agentDir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bot-run-1", "run-1"} {
		if err := os.WriteFile(filepath.Join(agentDir, "scripts", name+".log"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if status, env := importLegacy(t, storeModule(t, st), "clone", "bot", agentDir, tables); status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	for _, want := range []struct{ runID, scriptID, from string }{
		{"clone-run-1", "clone-scr-1", "bot-run-1"},
		{"clone-run-1-restored-2", "clone-scr-1-restored-2", "run-1"},
	} {
		run, err := st.GetRun("clone", want.runID)
		if err != nil || run.ScriptID != want.scriptID {
			t.Fatalf("run %s = %#v %v", want.runID, run, err)
		}
		if data, err := os.ReadFile(filepath.Join(agentDir, "scripts", want.runID+".log")); err != nil || string(data) != want.from {
			t.Fatalf("log of %s = %q %v, want the file of %s", want.runID, data, err, want.from)
		}
	}
}

// TestImportFailureWritesNothing: a failure inside the transaction, here an
// orphan result whose remapped key belongs to another agent, keeps the target
// agent's rows as they were: the deletes are rolled back too.
func TestImportFailureWritesNothing(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	h := storeModule(t, st)
	if status, env := importLegacy(t, h, "clone", "bot", t.TempDir(), legacyArchiveTables(t)); status != 200 {
		t.Fatalf("first import = %d %+v", status, env.Error)
	}
	if _, err := st.db.Exec(`INSERT INTO script_result_outbox(idempotency_key,script_id,run_id,agent,payload,next_attempt_at)
		VALUES('script-result:clone-run-9','clone-scr-9','clone-run-9','other','{}','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	tables := legacyArchiveTables(t)
	tables["script_result_outbox"] = append(tables["script_result_outbox"], map[string]any{
		"idempotency_key": "script-result:bot-run-9", "script_id": "bot-scr-9", "run_id": "bot-run-9", "agent": "bot",
		"payload": "{}", "attempts": 0, "next_attempt_at": "2026-01-01T00:00:02Z", "published_at": "", "message_id": "", "last_error": ""})
	status, env := importLegacy(t, h, "clone", "bot", t.TempDir(), tables)
	if status != http.StatusConflict || env.Error.Code != "conflict" {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	if got := agentRowCounts(t, st, "clone"); got != [3]int{1, 1, 1} {
		t.Fatalf("rows of the target after a failed import = %v", got)
	}
}

// TestImportRejectsUnsafeArchiveIDs: an id or outbox key that is empty or
// holds a path separator, .. or a NUL is a 400 invalid_archive and nothing
// is written or deleted.
func TestImportRejectsUnsafeArchiveIDs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		table, col string
		value      any
	}{
		{"scripts", "id", ""},
		{"scripts", "id", nil},
		{"scripts", "id", "a/b"},
		{"scripts", "id", `a\b`},
		{"scripts", "id", ".."},
		{"script_runs", "id", "../escape"},
		{"script_runs", "id", "run\x00x"},
		{"script_runs", "id", ""},
		{"script_result_outbox", "idempotency_key", "script-result:../x"},
		{"script_result_outbox", "idempotency_key", ""},
		{"script_result_outbox", "run_id", "a/b"},
	}
	for _, tc := range cases {
		st := newStore(t)
		h := storeModule(t, st)
		agentDir := t.TempDir()
		if status, env := importLegacy(t, h, "clone", "bot", agentDir, legacyArchiveTables(t)); status != 200 {
			t.Fatalf("first import = %d %+v", status, env.Error)
		}
		tables := legacyArchiveTables(t)
		tables[tc.table][0][tc.col] = tc.value
		status, env := importLegacy(t, h, "clone", "bot", agentDir, tables)
		if status != http.StatusBadRequest || env.Error.Code != "invalid_archive" {
			t.Errorf("%s.%s=%q: import = %d %+v", tc.table, tc.col, tc.value, status, env.Error)
		}
		if ids := idsOf(t, st, "script_runs", "clone"); len(ids) != 1 || ids[0] != "clone-run-1" {
			t.Errorf("%s.%s=%q: runs after a rejected import = %v", tc.table, tc.col, tc.value, ids)
		}
	}
}

// TestImportEndsTheTargetAgentsRuns: before the overwrite the running script
// of the target agent is ended and forgotten as a removal does, so its process
// stops and never completes a row of the archive.
func TestImportEndsTheTargetAgentsRuns(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.grace = scriptCancelGrace / 10
	m, sup := harnessModule(t, hs)
	run := hs.runUntilLogged(t, sup, "echo started; sleep 30", "started")
	if status, env := importLegacy(t, m.Handler(), "worker", "bot", hs.agentDir, legacyArchiveTables(t)); status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	if !testutil.WaitFor(5*time.Second, func() bool { return !groupAlive(*run.PID) }) {
		t.Fatal("the script of the overwritten agent still runs")
	}
	if _, err := hs.st.GetRun("worker", run.ID); err == nil {
		t.Fatal("the run of the overwritten agent is still there")
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{1, 1, 1} {
		t.Fatalf("rows after the import = %v", got)
	}
	// The supervisor still serves the agent.
	if _, _, err := sup.RunOnce("worker", CreateOnce{Name: "n", Description: "d", Command: "true"}); err != nil {
		t.Fatal(err)
	}
}
