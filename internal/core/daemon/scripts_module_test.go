package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// newModuleBase returns a short base directory with a seeded database and the
// basic image.
func newModuleBase(t *testing.T) string {
	t.Helper()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "scripts", "schedule")
	return base
}

// toolsSocket is the tools socket of a started agent.
func toolsSocket(p paths.Paths, agent string) string {
	return agentdir.New(p.AgentsDir(), agent).WithRuntime(p.RuntimeDir()).Sock()
}

// TestDaemonRunsScriptThroughModule runs a one-shot script through the
// operator route of a daemon whose scripts are served by the bundled module,
// and checks the result letter, the log download, the agent route and the
// tscripts link.
func TestDaemonRunsScriptThroughModule(t *testing.T) {
	t.Parallel()
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	d := startModuleDaemon(t, base, bins, Options{})
	d.createAgent(t, "scripter", "context,scripts")
	if _, err := d.cl.Call("POST", "/api/agents/scripter/start", nil); err != nil {
		t.Fatal(err)
	}
	d.waitScriptsServed(t, "scripter")

	runID := d.runScript(t, "scripter", "command -v tscripts; echo from-module; exit 3")
	waitResultLetter(t, d.p, "scripter", runID)
	checkOneResult(t, d.p, "scripter", runID, "failed", 3)

	code, body := unixCall(t, d.p.Socket(), "GET", "/api/agents/scripter/script-runs/"+runID+"/download", "")
	if code != 200 || !strings.Contains(body, "from-module") || !strings.Contains(body, filepath.Join(d.p.RuntimeDir(), "agent-programs", "scripter", "tscripts")) {
		t.Fatalf("log download = %d %q", code, body)
	}
	sock := toolsSocket(d.p, "scripter")
	waitAnswer(t, sock, "GET", "/tools/script/ls", 200, runID)
	if n := coreScriptRows(t, d.p); n != 0 {
		t.Fatalf("core script rows = %d, want 0: the module keeps its own", n)
	}
	if _, err := os.Lstat(filepath.Join(d.p.RuntimeDir(), "bin", "tscripts")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(d.p.RuntimeDir(), "agent-programs", "scripter", "tscripts"))
	if err != nil || !strings.HasPrefix(target, d.p.ModulesDir()+string(os.PathSeparator)) {
		t.Fatalf("tscripts link = %q, %v; want the module's program", target, err)
	}
}

func TestScriptsDisableAndReenable(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	d := startModuleDaemon(t, newModuleBase(t), scriptsModuleBinaries(t), Options{})
	d.createAgent(t, "scripter", "context,scripts")
	if _, err := d.cl.Call("POST", "/api/agents/scripter/start", nil); err != nil {
		t.Fatal(err)
	}
	d.waitScriptsServed(t, "scripter")
	runID := d.runScript(t, "scripter", "echo started; sleep 60")
	d.waitLog(t, "scripter", runID, "started")
	sock := d.p.Socket()
	tools := toolsSocket(d.p, "scripter")
	waitAnswer(t, tools, "GET", "/tools/script/ls", 200, runID)

	moduleAction(t, sock, "scripts", "disable")
	waitAnswer(t, sock, "GET", "/api/agents/scripter/scripts", 404, "not_found")
	waitAnswer(t, tools, "GET", "/tools/script/ls", 503, "module_unavailable")

	moduleAction(t, sock, "scripts", "enable")
	waitAnswer(t, sock, "GET", "/api/agents/scripter/script-runs/"+runID, 200, "interrupted")
	waitAnswer(t, tools, "GET", "/tools/script/ls", 200, runID)
	if data := waitResultLetter(t, d.p, "scripter", runID); data["status"] != "interrupted" {
		t.Fatalf("script.result = %v, want interrupted", data)
	}
	if letters := scriptResultLetters(t, d.p, "scripter", runID); len(letters) != 1 {
		t.Fatalf("got %d script.result letters, want one", len(letters))
	}
}

// TestModuleRestartKeepsRun restarts the scripts module while a script runs:
// the next module life adopts the run, which ends with its own exit code and
// exactly one result letter.
func TestModuleRestartKeepsRun(t *testing.T) {
	t.Parallel()
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	release := filepath.Join(t.TempDir(), "release")
	d := startModuleDaemon(t, base, bins, Options{})
	d.createAgent(t, "scripter", "context")
	d.waitScriptsServed(t, "scripter")

	runID := d.runScript(t, "scripter", `echo before; while [ ! -e "`+release+`" ]; do sleep 0.05; done; echo after; exit 5`)
	d.waitLog(t, "scripter", runID, "before")
	if _, err := d.cl.Call("POST", "/api/modules/scripts/restart", nil); err != nil {
		t.Fatal(err)
	}
	d.waitScriptsServed(t, "scripter")
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitResultLetter(t, d.p, "scripter", runID)
	checkOneResult(t, d.p, "scripter", runID, "failed", 5)
	d.waitLog(t, "scripter", runID, "after")
}

// TestDaemonHandoffPreservesScriptRunExitCode restarts an isolated daemon
// through the handoff marker while a script runs, and checks that the agent
// gets the script's own exit code once the module of the second daemon
// adopted the run.
func TestDaemonHandoffPreservesScriptRunExitCode(t *testing.T) {
	t.Parallel()
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	release := filepath.Join(t.TempDir(), "release")
	first := startModuleDaemon(t, base, bins, Options{})
	first.createAgent(t, "scripter", "context")
	first.waitScriptsServed(t, "scripter")
	runID := first.runScript(t, "scripter", `echo before; while [ ! -e "`+release+`" ]; do sleep 0.05; done; echo after; exit 3`)
	first.waitLog(t, "scripter", runID, "before")

	if err := os.WriteFile(first.p.HandoffMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first.stop()

	second := startModuleDaemon(t, base, bins, Options{})
	second.waitScriptsServed(t, "scripter")
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitResultLetter(t, second.p, "scripter", runID)
	checkOneResult(t, second.p, "scripter", runID, "failed", 3)
	second.waitLog(t, "scripter", runID, "after")
}

// legacyRun is a script run the previous daemon started: rows in the core
// tables and a live tariboy-shim __script-run process.
type legacyRun struct {
	scriptID, runID string
	cmd             *exec.Cmd
}

// startLegacyRun starts command as the previous daemon did, through
// tariboy-shim __script-run with a locked state file, and records it in the
// core tables as a running run.
func startLegacyRun(t *testing.T, p paths.Paths, bins, agent, command string) legacyRun {
	t.Helper()
	r := legacyRun{scriptID: "scr-" + agent + "-legacy", runID: "srun-" + agent + "-legacy"}
	logPath := filepath.Join(p.AgentsDir(), agent, "scripts", r.runID+".log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	state, err := scriptproto.CreateState(scriptproto.StatePath(logPath))
	if err != nil {
		t.Fatal(err)
	}
	r.cmd = exec.Command(filepath.Join(bins, "tariboy-shim"), scriptproto.ScriptRunMode, "--", "sh", "-c", command)
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	r.cmd.Stdout, r.cmd.Stderr = logFile, logFile
	r.cmd.ExtraFiles = []*os.File{state}
	err = r.cmd.Start()
	state.Close()
	if err != nil {
		t.Fatal(err)
	}
	pid := r.cmd.Process.Pid
	go func() { _ = r.cmd.Wait() }()
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })

	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := store.FormatTime(time.Now())
	if _, err := st.DB.Exec(`INSERT INTO scripts(id, agent, name, description, command, mode, state, created_at)
		VALUES (?, ?, 'legacy', 'started before the upgrade', ?, 'once', 'active', ?)`, r.scriptID, agent, command, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO script_runs(id, script_id, agent, status, pid, created_at, started_at, log_path)
		VALUES (?, ?, ?, 'running', ?, ?, ?, ?)`, r.runID, r.scriptID, agent, pid, now, now, logPath); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestModuleFirstLifeServesOnDaemonRestart restarts an isolated daemon over
// the same base: the daemon starts its modules before its socket listens,
// and the scripts module waits for the core instead of failing its start, so
// no life of the second daemon's module exits with an error and none is
// crash-restarted. The bundled module is unchanged, so the second daemon
// starts it exactly once.
func TestModuleFirstLifeServesOnDaemonRestart(t *testing.T) {
	t.Parallel()
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	first := startModuleDaemon(t, base, bins, Options{})
	first.createAgent(t, "scripter", "context")
	first.waitScriptsServed(t, "scripter")
	first.stop()
	logPath := filepath.Join(first.p.ModulesDir(), "scripts", "logs", "module.log")
	before, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}

	second := startModuleDaemon(t, base, bins, Options{})
	second.waitScriptsServed(t, "scripter")
	// startModuleDaemon returns after the bundled install; a handover it
	// started would show as a second life within this pause.
	time.Sleep(500 * time.Millisecond)
	all, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	tail := string(all[len(before):])
	if strings.Contains(tail, "core unreachable") || strings.Contains(tail, "module: ") {
		t.Fatalf("a module life of the second daemon failed:\n%s", tail)
	}
	if lives := strings.Count(tail, `"protocol_version":2`); lives != 1 {
		t.Fatalf("module lives of the second daemon = %d, want exactly one: the module is unchanged:\n%s", lives, tail)
	}
}

// TestUpgradeHandsScriptsOver starts the new daemon on the data of an older
// one: legacy rows in the core tables, a script run still going under the old
// tariboy-shim wrapper, and the old daemon's tscripts link. The bundled module
// takes the rows over, adopts the run, publishes exactly one result letter,
// and the core no longer reads its tables.
func TestUpgradeHandsScriptsOver(t *testing.T) {
	t.Parallel()
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	p := paths.New(base)
	// The agent is created by a daemon without modules, as before the upgrade.
	old := startModuleDaemon(t, base, t.TempDir(), Options{Modules: "off"})
	old.createAgent(t, "scripter", "context")
	old.stop()

	release := filepath.Join(t.TempDir(), "release")
	legacy := startLegacyRun(t, p, bins, "scripter",
		`echo before; while [ ! -e "`+release+`" ]; do sleep 0.05; done; echo after; exit 4`)
	// The previous daemon linked tscripts to its own payload.
	if err := os.MkdirAll(filepath.Join(p.RuntimeDir(), "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(bins, "tariboy-scripts"), filepath.Join(p.RuntimeDir(), "bin", "tscripts")); err != nil {
		t.Fatal(err)
	}

	d := startModuleDaemon(t, base, bins, Options{})
	waitAnswer(t, p.Socket(), "GET", "/api/agents/scripter/scripts", 200, legacy.scriptID)
	body := waitAnswer(t, p.Socket(), "GET", "/api/agents/scripter/script-runs/"+legacy.runID, 200, `"running"`)
	if !strings.Contains(body, legacy.runID) {
		t.Fatalf("adopted run = %s", body)
	}
	// After the handover the core no longer reads its rows: one written now
	// never reaches the module.
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO scripts(id, agent, name, description, command, mode, state, created_at)
		VALUES ('scr-scripter-late', 'scripter', 'late', 'written after the handover', 'true', 'once', 'completed', ?)`,
		store.FormatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	st.Close()

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitResultLetter(t, p, "scripter", legacy.runID)
	checkOneResult(t, p, "scripter", legacy.runID, "failed", 4)
	d.waitLog(t, "scripter", legacy.runID, "after")

	code, list := unixCall(t, p.Socket(), "GET", "/api/agents/scripter/scripts", "")
	if code != 200 || strings.Contains(list, "scr-scripter-late") {
		t.Fatalf("script list after the handover = %d %s", code, list)
	}
	target, err := os.Readlink(filepath.Join(p.RuntimeDir(), "bin", "tscripts"))
	if err != nil || target != filepath.Join(bins, "tariboy-scripts") {
		t.Fatalf("preexisting link changed: %q, %v", target, err)
	}
	d.stop()
	checkOneResult(t, p, "scripter", legacy.runID, "failed", 4)
}

// TestCoreOnlyDaemon runs the core without modules: an iteration runs, a
// letter is sent, a request deadline fires and calendar operations are unavailable.
// The scripts routes answer as for a module that is not there.
func TestCoreOnlyDaemon(t *testing.T) {
	// Sequential: t.Setenv for the stub harness.
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	bins := scriptsModuleBinaries(t)
	base := newModuleBase(t)
	spawner := &captureSpawner{fired: make(chan struct{})}
	d := startModuleDaemon(t, base, bins, Options{Modules: "off", Spawner: spawner})
	st, err := store.Open(d.p.DB())
	if err != nil {
		t.Fatal(err)
	}
	var count int
	err = st.Reader().QueryRow(`SELECT
		(SELECT count(*) FROM sqlite_schema WHERE tbl_name='tasks' OR tbl_name GLOB 'task_*') +
		(SELECT count(*) FROM mail_addresses WHERE address LIKE 'queue:%' OR module='tasks') +
		(SELECT count(*) FROM mail_address_cursors WHERE module='tasks')`).Scan(&count)
	st.Close()
	if err != nil || count != 0 {
		t.Fatalf("core-only Tasks schema or registrations: %d, %v", count, err)
	}

	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": "solo", "image": "basic:latest", "harness": "stub", "capabilities": "context,scripts,schedule", "loop": true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/agents/solo/start", nil); err != nil {
		t.Fatal(err)
	}

	// A letter wakes the agent, and an iteration runs.
	if _, err := d.cl.Call("POST", "/api/mail", map[string]any{"to": "agent:solo", "text": "go"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-spawner.fired:
	case <-time.After(15 * time.Second):
		t.Fatal("iteration never spawned after the letter")
	}

	// A request of the agent with a deadline gets the deadline letter.
	if _, err := d.cl.Call("POST", "/api/mail", map[string]any{
		"as": "agent:solo", "to": "user:customer", "subject": "question", "text": "answer soon", "deadline": "1s",
	}); err != nil {
		t.Fatal(err)
	}
	waitLetter(t, d.p, "agent:solo", "system:schedule", "deadline")

	// Calendar operations require the provider.
	sock := toolsSocket(d.p, "solo")
	spec := time.Now().Add(time.Second).UTC().Format(time.RFC3339)
	add, err := json.Marshal(map[string]any{"kind": "oneshot", "spec": spec,
		"message": map[string]any{"subject": "scheduled", "text": "ping", "kind": "reminder"}})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := unixCall(t, sock, "POST", "/tools/schedule/add", string(add)); code != 503 || !strings.Contains(body, "module_unavailable") {
		t.Fatalf("schedule add = %d %s", code, body)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/agents/solo/schedules", 503, "module_unavailable")

	if code, body := unixCall(t, sock, "GET", "/tools/script/ls", ""); code != 503 || !strings.Contains(body, "module_unavailable") {
		t.Fatalf("/tools/script/ls = %d %s, want 503 module_unavailable", code, body)
	}
	// With modules off the gateway never activates the scripts module: its
	// command and raw routes are the server's plain unknown-route 404.
	for _, path := range []string{"/api/agents/solo/scripts", "/api/agents/solo/script-runs/srun-solo-x/download"} {
		code, body := unixCall(t, d.p.Socket(), "GET", path, "")
		if code != 404 || !strings.Contains(body, `"code":"not_found"`) || !strings.Contains(body, "unknown route GET "+path) {
			t.Fatalf("GET %s = %d %s, want 404 not_found unknown route", path, code, body)
		}
	}
}

// waitLetter waits for a letter to recipient from sender of kind.
func waitLetter(t *testing.T, p paths.Paths, recipient, sender, kind string) {
	t.Helper()
	count := func() int {
		st, err := store.Open(p.DB())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM mail WHERE recipient=? AND sender=? AND kind=?`,
			recipient, sender, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if !testutil.WaitFor(20*time.Second, func() bool { return count() > 0 }) {
		t.Fatalf("no %s letter from %s to %s", kind, sender, recipient)
	}
}
