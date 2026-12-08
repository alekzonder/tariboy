package scripts

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

// callHook posts a hook as the daemon does and returns the status and envelope.
func callHook(t *testing.T, h http.Handler, name string, body any) (int, envelope) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/hooks/"+name, bytes.NewReader(raw)))
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s body %q: %v", name, w.Body.String(), err)
	}
	return w.Code, env
}

// storeModule serves a module on st with no supervisor: enough for the data
// hooks.
func storeModule(t *testing.T, st *Store) http.Handler {
	t.Helper()
	m := New(Config{Version: "0.116.0", Log: discardLog()})
	m.serve(&state{core: newFakeCore(), st: st})
	return m.Handler()
}

func newStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "scripts.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func countAgentRows(t *testing.T, st *Store, table, agent string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE agent=?`, agent).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestExportThenImportUnderANewName runs a script for worker, exports it,
// copies the agent directory as an archive restore unpacks it, and imports it
// as clone into another module database: the rows, the log path, the
// outbox key and payload, and the renamed log and state files agree.
func TestExportThenImportUnderANewName(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	sup := hs.start(t)
	_, run, err := sup.RunOnce("worker", CreateOnce{Name: "hello", Description: "d", Command: "echo exported; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	run = hs.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunFailed })
	src := New(Config{Version: "0.116.0", Log: discardLog()})
	src.serve(&state{core: hs.core, ctl: sup, st: hs.st, sup: sup})
	status, env := callHook(t, src.Handler(), modproto.HookAgentExport, modproto.ExportRequest{Agent: "worker"})
	if status != 200 {
		t.Fatalf("export = %d %+v", status, env.Error)
	}
	var exported modproto.ExportResponse
	if err := json.Unmarshal(env.Result, &exported); err != nil {
		t.Fatal(err)
	}
	var data exportData
	if err := json.Unmarshal(exported.Data, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Tables["scripts"]) != 1 || len(data.Tables["script_runs"]) != 1 || len(data.Tables["script_result_outbox"]) != 1 {
		t.Fatalf("export = %s", exported.Data)
	}

	// The restore unpacks the agent directory under the new name with the
	// file names unchanged.
	cloneDir := filepath.Join(t.TempDir(), "agents", "clone")
	copyDir(t, filepath.Join(hs.agentDir, "scripts"), filepath.Join(cloneDir, "scripts"))
	dst := newStore(t)
	status, env = callHook(t, storeModule(t, dst), modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "worker", AgentDir: cloneDir, Data: exported.Data})
	if status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	var result ImportResult
	if err := json.Unmarshal(env.Result, &result); err != nil || result != (ImportResult{Scripts: 1, Runs: 1, Results: 1}) {
		t.Fatalf("import result = %s %v", env.Result, err)
	}
	newRunID := strings.Replace(run.ID, "srun-worker-", "srun-clone-", 1)
	got, err := dst.GetRun("clone", newRunID)
	if err != nil {
		t.Fatalf("imported run %s: %v", newRunID, err)
	}
	wantLog := filepath.Join(cloneDir, "scripts", newRunID+".log")
	if got.LogPath != wantLog || got.Status != RunFailed || got.ExitCode == nil || *got.ExitCode != 3 {
		t.Fatalf("imported run = %#v", got)
	}
	if !strings.HasPrefix(got.ScriptID, "scr-clone-") {
		t.Fatalf("script id = %q", got.ScriptID)
	}
	if out, err := os.ReadFile(wantLog); err != nil || !strings.Contains(string(out), "exported") {
		t.Fatalf("renamed log = %q %v", out, err)
	}
	if _, err := os.Stat(scriptproto.StatePath(wantLog)); err != nil {
		t.Fatalf("renamed state file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "scripts", run.ID+".log")); !os.IsNotExist(err) {
		t.Fatalf("old log name still there: %v", err)
	}
	var key, payload, published string
	if err := dst.db.QueryRow(`SELECT idempotency_key,payload,published_at FROM script_result_outbox WHERE agent='clone'`).Scan(&key, &payload, &published); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	_ = json.Unmarshal([]byte(payload), &decoded)
	if key != "script-result:"+newRunID || decoded["run_id"] != newRunID || decoded["script_id"] != got.ScriptID || decoded["log_path"] != wantLog || decoded["exit_code"] != float64(3) {
		t.Fatalf("outbox key=%q payload=%s", key, payload)
	}
	// The log reads through the supervisor's checked open under the new name.
	dsup := NewSupervisor(SupervisorConfig{Store: dst, Core: hs.core, Log: discardLog()})
	if text, err := dsup.LogScriptRun("clone", newRunID); err != nil || !strings.Contains(text, "exported") {
		t.Fatalf("log of the imported run = %q %v", text, err)
	}
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(to, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// legacyArchiveTables are the script rows of an old archive of the agent bot,
// with the daemon's column set (quiet_exit included) as the core reads them
// from meta.json: the rows of internal/backup's seedBus.
func legacyArchiveTables(t *testing.T) map[string][]map[string]any {
	t.Helper()
	tables := map[string][]map[string]any{
		"scripts": {{"id": "bot-scr-1", "agent": "bot", "name": "deploy", "description": "", "command": "echo hi", "mode": "once",
			"interval_seconds": nil, "quiet_exit": nil, "state": "completed", "created_at": "2026-01-01T00:00:00Z", "next_run_at": nil}},
		"script_runs": {{"id": "bot-run-1", "script_id": "bot-scr-1", "agent": "bot", "status": "succeeded", "cancel_requested": 0,
			"pid": nil, "exit_code": 0, "created_at": "2026-01-01T00:00:00Z", "started_at": "2026-01-01T00:00:01Z",
			"finished_at": "2026-01-01T00:00:02Z", "log_path": "/old/agents/bot/scripts/bot-run-1.log"}},
		"script_result_outbox": {{"idempotency_key": "script-result:bot-run-1", "script_id": "bot-scr-1", "run_id": "bot-run-1", "agent": "bot",
			"payload":  `{"script_id":"bot-scr-1","run_id":"bot-run-1","log_path":"/old/agents/bot/scripts/bot-run-1.log"}`,
			"attempts": 0, "next_attempt_at": "2026-01-01T00:00:02Z", "published_at": "", "message_id": "", "last_error": ""}},
	}
	// Through JSON, as the core decodes the archive.
	raw, err := json.Marshal(tables)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string][]map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// TestImportLegacyRowsUnderANewName ports assertRemappedBus of
// internal/backup (TestRestore... under a new name): the ids, the references,
// the log path, the outbox key and payload follow the new name.
func TestImportLegacyRowsUnderANewName(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	agentDir := filepath.Join(t.TempDir(), "agents", "clone")
	if err := os.MkdirAll(filepath.Join(agentDir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "scripts", "bot-run-1.log"), []byte("script output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, env := callHook(t, storeModule(t, st), modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: agentDir, LegacyTables: legacyArchiveTables(t)})
	if status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	assertRemappedScripts(t, st, "clone", agentDir)
	if data, err := os.ReadFile(filepath.Join(agentDir, "scripts", "clone-run-1.log")); err != nil || string(data) != "script output\n" {
		t.Fatalf("renamed script run log: data=%q err=%v", data, err)
	}
}

// assertRemappedScripts is the script part of internal/backup's
// assertRemappedBus.
func assertRemappedScripts(t *testing.T, st *Store, newName, agentDir string) {
	t.Helper()
	var scriptID string
	if err := st.db.QueryRow(`SELECT id FROM scripts WHERE agent=?`, newName).Scan(&scriptID); err != nil || scriptID != newName+"-scr-1" {
		t.Fatalf("script id not remapped: %q %v", scriptID, err)
	}
	var runID, runScriptID, logPath string
	if err := st.db.QueryRow(`SELECT id,script_id,log_path FROM script_runs WHERE agent=?`, newName).Scan(&runID, &runScriptID, &logPath); err != nil {
		t.Fatalf("query script run: %v", err)
	}
	if runID != newName+"-run-1" || runScriptID != scriptID {
		t.Fatalf("script run not remapped: id=%q script_id=%q", runID, runScriptID)
	}
	if logPath != filepath.Join(agentDir, "scripts", runID+".log") {
		t.Fatalf("script run log path not remapped: %q", logPath)
	}
	var key, outboxScriptID, outboxRunID, payload string
	if err := st.db.QueryRow(`SELECT idempotency_key,script_id,run_id,payload FROM script_result_outbox WHERE agent=?`, newName).Scan(&key, &outboxScriptID, &outboxRunID, &payload); err != nil {
		t.Fatalf("query script result outbox: %v", err)
	}
	if key != "script-result:"+runID || outboxScriptID != scriptID || outboxRunID != runID {
		t.Fatalf("script result outbox not remapped: key=%q script_id=%q run_id=%q", key, outboxScriptID, outboxRunID)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("decode script result payload: %v", err)
	}
	if decoded["script_id"] != scriptID || decoded["run_id"] != runID || decoded["log_path"] != logPath {
		t.Fatalf("script result payload not remapped: %+v", decoded)
	}
}

// TestImportLegacyRowsUnderTheSameName ports TestRestoreRoundTrip: the ids
// stay, the log path is recomputed under the new host's agent directory.
func TestImportLegacyRowsUnderTheSameName(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	agentDir := filepath.Join(t.TempDir(), "agents", "bot")
	status, env := callHook(t, storeModule(t, st), modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "bot", AgentDir: agentDir, LegacyTables: legacyArchiveTables(t)})
	if status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	run, err := st.GetRun("bot", "bot-run-1")
	if err != nil || run.LogPath != filepath.Join(agentDir, "scripts", "bot-run-1.log") || run.ExitCode == nil || *run.ExitCode != 0 {
		t.Fatalf("run = %#v %v", run, err)
	}
	if _, err := st.GetDefinition("bot", "bot-scr-1"); err != nil {
		t.Fatal(err)
	}
}

// TestImportRemapsOutboxThatOutlivedRemovedScript ports the backup test of
// the same name: an outbox row without its script and run rows still follows
// the new name.
func TestImportRemapsOutboxThatOutlivedRemovedScript(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	tables := legacyArchiveTables(t)
	delete(tables, "scripts")
	delete(tables, "script_runs")
	status, env := callHook(t, storeModule(t, st), modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: t.TempDir(), LegacyTables: tables})
	if status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	var agentName, runID, key, payload string
	if err := st.db.QueryRow(`SELECT agent,run_id,idempotency_key,payload FROM script_result_outbox`).Scan(&agentName, &runID, &key, &payload); err != nil {
		t.Fatal(err)
	}
	if agentName != "clone" || runID == "bot-run-1" || key != "script-result:"+runID || !strings.Contains(payload, `"run_id":"`+runID+`"`) {
		t.Fatalf("restored orphan outbox agent=%q run=%q key=%q payload=%q", agentName, runID, key, payload)
	}
}

// TestImportKeepsActiveStatuses: a run that was running or pending in the
// archive keeps its status, as the daemon's restore kept it.
func TestImportKeepsActiveStatuses(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	tables := legacyArchiveTables(t)
	tables["script_runs"][0]["status"] = "running"
	tables["script_runs"][0]["pid"] = float64(4242)
	delete(tables, "script_result_outbox")
	status, env := callHook(t, storeModule(t, st), modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: t.TempDir(), LegacyTables: tables})
	if status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	run, err := st.GetRun("clone", "clone-run-1")
	if err != nil || run.Status != RunRunning || run.PID == nil || *run.PID != 4242 {
		t.Fatalf("run = %#v %v", run, err)
	}
}

// TestImportConflictWritesNothing: an import into an agent that already has
// rows with the same ids is rejected, and nothing of it is written.
func TestImportConflictWritesNothing(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	h := storeModule(t, st)
	tables := legacyArchiveTables(t)
	only := map[string][]map[string]any{"script_runs": nil, "scripts": tables["scripts"]}
	if status, env := callHook(t, h, modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: t.TempDir(), LegacyTables: only}); status != 200 {
		t.Fatalf("first import = %d %+v", status, env.Error)
	}
	status, env := callHook(t, h, modproto.HookAgentImport,
		modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: t.TempDir(), LegacyTables: tables})
	if status != http.StatusConflict || env.Error.Code != "conflict" {
		t.Fatalf("second import = %d %+v", status, env.Error)
	}
	if countAgentRows(t, st, "scripts", "clone") != 1 || countAgentRows(t, st, "script_runs", "clone") != 0 || countAgentRows(t, st, "script_result_outbox", "clone") != 0 {
		t.Fatal("a rejected import wrote rows")
	}
}

func TestImportRejectsBadRequests(t *testing.T) {
	t.Parallel()
	h := storeModule(t, newStore(t))
	for _, req := range []modproto.ImportRequest{
		{Agent: "clone", AgentDir: "relative/dir"},
		{Agent: "../x", AgentDir: "/abs"},
		{Agent: "clone", OldName: "Bad Name", AgentDir: "/abs"},
	} {
		if status, env := callHook(t, h, modproto.HookAgentImport, req); status != 400 || env.Error.Code != "bad_request" {
			t.Errorf("%+v = %d %+v", req, status, env.Error)
		}
	}
}

func TestSnapshotWritesAConsistentCopy(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	if _, _, err := st.CreateOnce("worker", CreateOnce{Name: "n", Description: "d", Command: "c"}); err != nil {
		t.Fatal(err)
	}
	h := storeModule(t, st)
	dir := filepath.Join(t.TempDir(), "nightly", "modules")
	status, env := callHook(t, h, modproto.HookDataSnapshot, modproto.SnapshotRequest{Dir: dir})
	if status != 200 {
		t.Fatalf("snapshot = %d %+v", status, env.Error)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("snapshot dir = %v %v", fi, err)
	}
	copyStore, err := OpenStore(filepath.Join(dir, "scripts.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer copyStore.Close()
	if defs, err := copyStore.ListDefinitions("worker"); err != nil || len(defs) != 1 {
		t.Fatalf("snapshot rows = %v %v", defs, err)
	}
	if status, env := callHook(t, h, modproto.HookDataSnapshot, modproto.SnapshotRequest{Dir: dir}); status != http.StatusConflict {
		t.Fatalf("second snapshot = %d %+v", status, env.Error)
	}
	if status, _ := callHook(t, h, modproto.HookDataSnapshot, modproto.SnapshotRequest{Dir: "relative"}); status != 400 {
		t.Fatalf("relative dir = %d", status)
	}
}

// TestStopHookInterruptsRunsForAnUnknownReason: module.stop answers after the
// supervisor stopped; an unknown reason is a plain stop.
func TestStopHookInterruptsRunsForAnUnknownReason(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.grace = scriptCancelGrace / 10
	m, sup := harnessModule(t, hs)
	run := hs.runUntilLogged(t, sup, "echo started; sleep 30", "started")
	status, env := callHook(t, m.Handler(), modproto.HookModuleStop, modproto.StopRequest{Reason: "reboot"})
	if status != 200 {
		t.Fatalf("stop = %d %+v", status, env.Error)
	}
	got, err := hs.st.GetRun("worker", run.ID)
	if err != nil || got.Status != RunInterrupted {
		t.Fatalf("run after the hook answered = %#v %v", got, err)
	}
	if m.stopReason() != modproto.StopReasonStop {
		t.Fatalf("reason = %q", m.stopReason())
	}
}

func TestStopHookHandoffKeepsRuns(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m, sup := harnessModule(t, hs)
	run := hs.runUntilLogged(t, sup, "echo started; sleep 30", "started")
	if status, env := callHook(t, m.Handler(), modproto.HookModuleStop, modproto.StopRequest{Reason: modproto.StopReasonHandoff}); status != 200 {
		t.Fatalf("stop = %d %+v", status, env.Error)
	}
	if got, err := hs.st.GetRun("worker", run.ID); err != nil || got.Status != RunRunning || !groupAlive(*run.PID) {
		t.Fatalf("run after handoff = %#v %v", got, err)
	}
	if _, _, err := sup.RunOnce("worker", CreateOnce{Name: "n", Description: "d", Command: "true"}); err == nil {
		t.Fatal("supervisor still accepts runs after the stop hook")
	}
}
