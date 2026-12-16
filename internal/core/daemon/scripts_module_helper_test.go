package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// moduleBinaries holds the real binaries the scripts module tests put beside
// a test daemon. They are built once per test binary run and removed by
// TestMain.
var moduleBinaries struct {
	once sync.Once
	dir  string
	err  error
}

// scriptsModuleBinaries builds tariboy-module-scripts, its agent program
// tariboy-scripts and tariboy-shim into one directory and returns it. A daemon
// started with that directory as its executable directory discovers the
// scripts module there as a bundled module.
func scriptsModuleBinaries(t *testing.T) string {
	t.Helper()
	moduleBinaries.once.Do(func() {
		dir, err := os.MkdirTemp("", "tariboy-module-bins-")
		if err != nil {
			moduleBinaries.err = err
			return
		}
		moduleBinaries.dir = dir
		build := exec.Command("go", "build", "-o", dir+string(os.PathSeparator),
			"github.com/alekzonder/tariboy/cmd/tariboy-module-scripts",
			"github.com/alekzonder/tariboy/cmd/tariboy-scripts",
			"github.com/alekzonder/tariboy/cmd/tariboy-shim")
		// IsolateEnv moved HOME; the Go build and module caches live in the
		// real one.
		build.Env = append(os.Environ(), "HOME="+testutil.RealHome())
		if out, err := build.CombinedOutput(); err != nil {
			moduleBinaries.err = fmt.Errorf("build module binaries: %v\n%s", err, out)
		}
	})
	if moduleBinaries.err != nil {
		t.Fatal(moduleBinaries.err)
	}
	return moduleBinaries.dir
}

// removeModuleBinaries removes the directory scriptsModuleBinaries built.
func removeModuleBinaries() {
	if moduleBinaries.dir != "" {
		_ = os.RemoveAll(moduleBinaries.dir)
	}
}

// moduleDaemon is an isolated daemon whose executable directory holds real
// module binaries.
type moduleDaemon struct {
	base string
	p    paths.Paths
	cl   *client.Client
	stop func()
}

// startModuleDaemon runs the daemon on base with no HTTP listener and with
// exeDir as its executable directory; opts adds the spawner or modules
// setting of a test.
func startModuleDaemon(t *testing.T, base, exeDir string, opts Options) *moduleDaemon {
	t.Helper()
	opts.BaseDir, opts.Listen, opts.LogLevel, opts.HTTPAddr, opts.exeDir = base, "unix", "error", "", exeDir
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, daemonTestOptions(opts)) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("daemon shutdown: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Error("daemon did not shut down")
			}
		})
	}
	t.Cleanup(stop)
	waitDaemonReady(t, base)
	p := paths.New(base)
	if opts.runtimeDir != "" {
		p.Runtime = opts.runtimeDir
	}
	return &moduleDaemon{base: base, p: p, cl: client.New(p.Socket()), stop: stop}
}

// createAgent creates and starts an agent of the basic image with the stub
// harness and the given capabilities.
func (d *moduleDaemon) createAgent(t *testing.T, name, capabilities string) {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": name, "image": "basic:latest", "harness": "stub", "capabilities": capabilities,
	}); err != nil {
		t.Fatalf("create agent %s: %v", name, err)
	}
}

// waitScriptsServed waits until the scripts module serves the operator
// commands for agent.
func (d *moduleDaemon) waitScriptsServed(t *testing.T, agent string) {
	t.Helper()
	waitAnswer(t, d.p.Socket(), "GET", "/api/agents/"+agent+"/scripts", 200, `"scripts"`)
}

// runScript starts a one-shot script through the operator route and returns
// its run id.
func (d *moduleDaemon) runScript(t *testing.T, agent, command string) string {
	t.Helper()
	raw, err := d.cl.Call("POST", "/api/agents/"+agent+"/scripts/run", map[string]any{
		"script_name": "wait", "description": "module test", "command": command,
	})
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		Run struct {
			ID string `json:"id"`
		} `json:"run"`
	}
	if err := json.Unmarshal(raw, &started); err != nil || started.Run.ID == "" {
		t.Fatalf("script run response %s: %v", raw, err)
	}
	return started.Run.ID
}

// scriptLog is the log file of a run of agent.
func (d *moduleDaemon) scriptLog(agent, runID string) string {
	return filepath.Join(d.p.AgentsDir(), agent, "scripts", runID+".log")
}

// waitLog waits until the log of a run contains want.
func (d *moduleDaemon) waitLog(t *testing.T, agent, runID, want string) {
	t.Helper()
	if !testutil.WaitFor(15*time.Second, func() bool {
		out, _ := os.ReadFile(d.scriptLog(agent, runID))
		return strings.Contains(string(out), want)
	}) {
		out, _ := os.ReadFile(d.scriptLog(agent, runID))
		t.Fatalf("script log of %s never held %q: %q", runID, want, out)
	}
}

// waitResultLetter waits for the script.result letter of runID and returns
// its data.
func waitResultLetter(t *testing.T, p paths.Paths, agent, runID string) map[string]any {
	t.Helper()
	var letters []scriptLetter
	if !testutil.WaitFor(20*time.Second, func() bool {
		letters = scriptResultLetters(t, p, agent, runID)
		return len(letters) > 0
	}) {
		t.Fatalf("no script.result letter for run %s", runID)
	}
	return letters[0].data
}

// scriptLetter is one script.result letter as the mail table stores it.
type scriptLetter struct {
	sender, key string
	data        map[string]any
}

// scriptResultLetters returns the script.result letters to agent about runID.
func scriptResultLetters(t *testing.T, p paths.Paths, agent, runID string) []scriptLetter {
	t.Helper()
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT sender, COALESCE(idempotency_key, ''), data FROM mail
		WHERE kind='script.result' AND recipient=?`, "agent:"+agent)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []scriptLetter
	for rows.Next() {
		var l scriptLetter
		var raw string
		if err := rows.Scan(&l.sender, &l.key, &raw); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal([]byte(raw), &l.data) == nil && l.data["run_id"] == runID {
			out = append(out, l)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkOneResult checks that exactly one script.result letter of runID
// exists, sent as the scripts module with the run's idempotency key, and that
// it reports status and exit code.
func checkOneResult(t *testing.T, p paths.Paths, agent, runID, status string, code int) {
	t.Helper()
	letters := scriptResultLetters(t, p, agent, runID)
	if len(letters) != 1 {
		t.Fatalf("script.result letters for %s = %d, want exactly 1", runID, len(letters))
	}
	l := letters[0]
	if l.sender != "system:scripts" || l.key != "script-result:"+runID {
		t.Fatalf("letter sender=%q key=%q, want system:scripts and script-result:%s", l.sender, l.key, runID)
	}
	if l.data["status"] != status || l.data["exit_code"] != float64(code) {
		t.Fatalf("script.result data = %#v, want %s with exit code %d", l.data, status, code)
	}
}

// coreScriptRows counts the rows of the core's legacy script tables.
func coreScriptRows(t *testing.T, p paths.Paths) int {
	t.Helper()
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	total := 0
	for _, table := range []string{"scripts", "script_runs", "script_result_outbox"} {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		total += n
	}
	return total
}
