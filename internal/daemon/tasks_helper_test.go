package daemon

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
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

// Agent setup and API tests need service readiness. Tests observing the
// registration attempt itself must use startModuleDaemon instead.
func startTasksDaemon(t *testing.T, base string, opts Options) *moduleDaemon {
	t.Helper()
	d := startModuleDaemon(t, base, tasksModuleBinaries(t), opts)
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
	return d
}

func openTasksDB(t *testing.T, base string) *sql.DB {
	t.Helper()
	return existingTasksDB(t, filepath.Join(paths.New(base).PluginsDir(), "tasks", "workdir", "tasks.db"))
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
