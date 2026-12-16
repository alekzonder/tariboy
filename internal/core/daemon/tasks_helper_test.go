package daemon

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Capture the package directory before tests that change the daemon's cwd.
var tasksBuildDir, tasksBuildDirErr = os.Getwd()

var tasksBinaries struct {
	once sync.Once
	dir  string
	err  error
}

// All launches use the shipped executable. Tests needing to change a binary
// must make their own copy of this immutable pair.
func tasksModuleBinaries(t *testing.T) string {
	t.Helper()
	if tasksBuildDirErr != nil {
		t.Fatal(tasksBuildDirErr)
	}
	tasksBinaries.once.Do(func() {
		dir, err := os.MkdirTemp("", "tariboy-tasks-bins-")
		if err != nil {
			tasksBinaries.err = err
			return
		}
		tasksBinaries.dir = dir
		tasksBinaries.err = testutil.BuildTasksBinaries(tasksBuildDir, dir)
	})
	if tasksBinaries.err != nil {
		t.Fatal(tasksBinaries.err)
	}
	return tasksBinaries.dir
}

// Run adjusts PATH for all agents in the process. Tasks daemon tests run
// sequentially so each launch can use its own environment. t.Setenv restores
// all variables on early exits, and stop restores PATH before the next start.
func isolateTasksDaemon(t *testing.T, base, runtime string) func() {
	t.Helper()
	if runtime == "" {
		runtime = testutil.ShortDir(t)
	}
	t.Setenv("HOME", testutil.ShortDir(t))
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("TARIBOY_ONBOARDING", "off")
	path := os.Getenv("PATH")
	t.Setenv("PATH", path)
	return func() {
		if err := os.Setenv("PATH", path); err != nil {
			t.Error(err)
		}
	}
}

// Return at Options.Ready, before any Tasks API probe.
func startTasksAtReady(t *testing.T, base, dir string, opts Options) *moduleDaemon {
	t.Helper()
	restore := isolateTasksDaemon(t, base, opts.runtimeDir)
	d := startModuleDaemon(t, base, dir, opts)
	stop := d.stop
	d.stop = sync.OnceFunc(func() {
		stop()
		restore()
	})
	return d
}

// Agent setup and API tests need service readiness. Tests observing the
// registration attempt itself must use startTasksAtReady instead.
func startTasksDaemon(t *testing.T, base string, opts Options) *moduleDaemon {
	t.Helper()
	d := startTasksAtReady(t, base, tasksModuleBinaries(t), opts)
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
	return d
}

func openTasksDB(t *testing.T, base string) *sql.DB {
	t.Helper()
	return existingTasksDB(t, moduleDBPath(base, "tasks"))
}

func moduleDBPath(base, name string) string {
	return filepath.Join(paths.New(base).PluginsDir(), name, "workdir", name+".db")
}

func existingTasksDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	file := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", file.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	return db
}

// Observe the verified launch in memory. Keep credentials out of test logs.
type taskLaunch struct {
	Socket, DaemonSocket, Token, ID, Login, Base, Workflows string
}

type taskRunner struct {
	before  func(taskLaunch)
	started func(plugins.ProcHandle)
}

func (r taskRunner) Start(spec plugins.SpawnSpec, w io.Writer) (plugins.ProcHandle, error) {
	if spec.Name == "tasks" && r.before != nil {
		env := make(map[string]string)
		for _, kv := range spec.Env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		r.before(taskLaunch{Socket: spec.Socket, DaemonSocket: env["TARIBOY_DAEMON_SOCKET"], Token: env["TARIBOY_PLUGIN_TOKEN"], ID: env["TARIBOY_TASKS_INSTALLATION_ID"], Login: env["TARIBOY_TASKS_CUSTOMER_LOGIN"], Base: env["TARIBOY_TASKS_BASE_DIR"], Workflows: env["TARIBOY_TASKS_WORKFLOWS_DIR"]})
	}
	child, err := plugins.NewExecRunner().Start(spec, w)
	if err == nil && spec.Name == "tasks" && r.started != nil {
		r.started(child)
	}
	return child, err
}

// An in-process daemon changes PATH for its agents. Neither a fresh start
// nor a restart should inherit the previous daemon's client or home.
func TestTasksDaemonEnvironment(t *testing.T) {
	home, path := os.Getenv("HOME"), os.Getenv("PATH")
	var previousHome string
	for range 2 {
		base := newModuleBase(t)
		d := startTasksDaemon(t, base, Options{})
		current := os.Getenv("HOME")
		if current == "" || current == home || current == previousHome {
			t.Error("daemon did not get a fresh home")
		}
		if os.Getenv("TARIBOY_BASE_DIR") != base || os.Getenv("TARIBOY_RUNTIME_DIR") != d.p.RuntimeDir() {
			t.Error("daemon environment and paths disagree")
		}
		if client, err := exec.LookPath("ttasks"); err != nil || client != filepath.Join(d.p.RuntimeDir(), "bin", "ttasks") {
			t.Errorf("ttasks = %s, %v", client, err)
		}
		d.stop()
		if os.Getenv("PATH") != path {
			t.Error("daemon left its own runtime bin in PATH")
		}
		previousHome = current
	}
}
