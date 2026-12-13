package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func pooledWorker(t *testing.T, dir string) (Options, *store.Store, *moduleDaemon) {
	t.Helper()
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	st := storetest.OpenAt(t, p.DB())
	buildBasicImage(t, p.ImagesDir(), "tasks")
	d := startModuleDaemon(t, p.Base, dir, o)
	waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	d.createAgent(t, "worker", "context,tasks")
	setWorkerPool(t, d, "writers", true)
	return o, st, d
}

func setWorkerPool(t *testing.T, d *moduleDaemon, pool string, bind bool) {
	t.Helper()
	agents, revision := []string{"worker"}, 0
	if !bind {
		agents, revision = []string{}, 1
	}
	if _, err := d.cl.Call("PATCH", "/api/task-queues/TASK/pools/"+pool, map[string]any{"revision": revision, "agents": agents, "idempotency_key": fmt.Sprintf("%s-%d", pool, revision)}); err != nil {
		t.Fatal(err)
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksPoolRestore(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o, st, d := pooledWorker(t, dir)
	setWorkerPool(t, d, "readers", true)
	sock := d.p.Socket()
	archive := filepath.Join(o.BaseDir, "backup.tar.gz")
	if _, err := d.cl.Call("POST", "/api/backup", map[string]any{"target": "worker", "output": archive}); err != nil {
		t.Fatal(err)
	}
	const owner = "agent worker is referenced by module tasks"
	reject := func(method, path, body, reason string) {
		t.Helper()
		code, res := unixCall(t, sock, method, path, body)
		if code != 400 || !strings.Contains(res, reason) {
			t.Fatalf("%s = %d %s, want 400 with %q", path, code, res, reason)
		}
	}
	held := func(reason string) {
		t.Helper()
		reject("DELETE", "/api/agents/worker?force=true", "", reason)
		reject("DELETE", "/api/agents/worker?force=true&purge=true", "", reason)
		reject("POST", "/api/restore", fmt.Sprintf(`{"file":%q,"force":true}`, archive), owner)
		if _, err := os.Stat(filepath.Join(d.p.AgentsDir(), "worker", "workdir")); err != nil {
			t.Fatal(err)
		}
	}
	held("agent pool readers in queue TASK, agent pool writers in queue TASK")
	setWorkerPool(t, d, "readers", false)
	held("agent pool writers in queue TASK")
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/disable", nil); err != nil {
		t.Fatal(err)
	}
	held(owner)
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
	d.stop()
	o.Modules = "off"
	d = startModuleDaemon(t, o.BaseDir, dir, o)
	held(owner)
	d.stop()
	o.Modules = ""
	d = startModuleDaemon(t, o.BaseDir, t.TempDir(), o)
	waitAnswer(t, sock, "GET", "/api/task-queues", 503, "module_unavailable")
	if code, res := unixCall(t, sock, "DELETE", "/api/agents/worker?force=true", ""); code != 503 || !strings.Contains(res, "module_unavailable") {
		t.Fatalf("enabled but unavailable = %d %s", code, res)
	}
	d.stop()
	d = startModuleDaemon(t, o.BaseDir, dir, o)
	waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
	setWorkerPool(t, d, "writers", false)
	var holds int
	if err := st.DB.QueryRow("SELECT count(*) FROM module_agent_references WHERE module='tasks'").Scan(&holds); err != nil || holds != 0 {
		t.Fatal("last release", holds, err)
	}
	if _, err := d.cl.Call("POST", "/api/restore", map[string]any{"file": archive, "force": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("DELETE", "/api/agents/worker?force=true", nil); err != nil {
		t.Fatal(err)
	}
}
