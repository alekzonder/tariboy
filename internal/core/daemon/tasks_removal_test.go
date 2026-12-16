package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func pooledWorker(t *testing.T, dir string) (Options, *store.Store, *moduleDaemon) {
	t.Helper()
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	st := storetest.OpenAt(t, p.DB())
	buildBasicImage(t, p.ImagesDir(), "tasks")
	d := startTasksAtReady(t, p.Base, dir, o)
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
	// Prompt preview runs the read-only preparation hook, which checks both
	// Goal readiness and this worker's incarnation before export can succeed.
	waitAnswer(t, sock, "GET", "/api/agents/worker/prompt", 200, `"name":"worker"`)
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
	if _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
		t.Fatal(err)
	}
	held(owner)
	if _, err := d.cl.Call("POST", "/api/modules/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
	d.stop()
	o.Modules = "off"
	d = startTasksAtReady(t, o.BaseDir, dir, o)
	held(owner)
	d.stop()
	o.Modules = ""
	d = startTasksAtReady(t, o.BaseDir, t.TempDir(), o)
	waitAnswer(t, sock, "GET", "/api/task-queues", 503, "module_unavailable")
	if code, res := unixCall(t, sock, "DELETE", "/api/agents/worker?force=true", ""); code != 503 || !strings.Contains(res, "module_unavailable") {
		t.Fatalf("enabled but unavailable = %d %s", code, res)
	}
	d.stop()
	d = startTasksAtReady(t, o.BaseDir, dir, o)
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

// Sequential because each daemon isolates its process environment.
func TestTasksRemovalRequiresForceWithInvalidModule(t *testing.T) {
	base := testutil.ShortDir(t)
	st := storetest.OpenAt(t, paths.New(base).DB())
	d := startTasksDaemon(t, base, Options{})
	addInvalidModule(t, st)
	sock := d.p.Socket()
	code, body := unixCall(t, sock, "DELETE", "/api/modules/tasks", "")
	if code != 400 || !strings.Contains(body, `"code":"running"`) || !strings.Contains(body, "use --force") {
		t.Fatalf("remove running Tasks = %d %s", code, body)
	}
	if code, body := unixCall(t, sock, "GET", "/api/task-queues", ""); code != 200 {
		t.Fatalf("after refusal = %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(d.p.ModulesDir(), "tasks", "workdir", "tasks.db")); err != nil {
		t.Fatal(err)
	}
}

// Sequential because each daemon isolates its process environment.
func TestTasksRemovalFailedTombstone(t *testing.T) {
	base := testutil.ShortDir(t)
	st := storetest.OpenAt(t, paths.New(base).DB())
	runtime := testutil.ShortDir(t)
	reattachedBin(t, runtime)
	d := startTasksDaemon(t, base, Options{runtimeDir: runtime})
	if _, err := st.DB.Exec(`CREATE TRIGGER reject BEFORE INSERT ON module_tombstones
		WHEN NEW.name='tasks' BEGIN SELECT RAISE(FAIL,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	sock := d.p.Socket()
	code, body := unixCall(t, sock, "DELETE", "/api/modules/tasks?force=true", "")
	if code != 400 || !strings.Contains(body, "blocked") {
		t.Fatalf("expected tombstone rejection, got %d %s", code, body)
	}
	var enabled, removed bool
	if err := st.DB.QueryRow(`SELECT enabled, EXISTS(SELECT 1 FROM module_tombstones WHERE name='tasks')
		FROM modules WHERE name='tasks'`).Scan(&enabled, &removed); err != nil || !enabled || removed {
		t.Fatalf("enabled=%t removed=%t err=%v", enabled, removed, err)
	}
	if code, body := unixCall(t, sock, "GET", "/api/task-queues", ""); code != 503 || !strings.Contains(body, "module_unavailable") {
		t.Fatalf("enabled but unavailable = %d %s", code, body)
	}
	checkTaskLink(t, d.p, true)
	if _, err := st.DB.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("DELETE", "/api/modules/tasks?force=true", nil); err != nil {
		t.Fatal(err)
	}
	if code, body := unixCall(t, sock, "GET", "/api/task-queues", ""); code != 404 {
		t.Fatalf("removed = %d %s", code, body)
	}
	checkTaskLink(t, d.p, false)
	if _, err := d.cl.Call("DELETE", "/api/modules/tasks", nil); err != nil {
		t.Fatal("retry after committed removal", err)
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksRemoval(t *testing.T) {
	dir := tasksModuleBinaries(t)
	for _, failure := range []string{"files", "commit", "mail", "limits", "missing record"} {
		t.Run(failure, func(t *testing.T) {
			o, st, d := pooledWorker(t, dir)
			root := filepath.Join(d.p.ModulesDir(), "tasks")
			sql := func(q string) {
				t.Helper()
				if _, err := st.DB.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			value := func(q string) string {
				t.Helper()
				var v string
				if err := st.DB.QueryRow(q).Scan(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			const id = "SELECT coalesce((SELECT installation_id FROM modules WHERE name='tasks'),'')"
			const held = "SELECT count(*) FROM module_agent_references JOIN module_agent_reference_versions USING(module) WHERE agent='worker' AND module='tasks'"
			const addresses = "SELECT count(*) FROM mail_addresses WHERE module='tasks'"
			const limits = "SELECT count(*) FROM ai_limits WHERE module='tasks'"
			const removed = "SELECT count(*) FROM module_tombstones WHERE name='tasks'"
			prior := value(id)
			if prior == "" || value(held) != "1" {
				t.Fatal("missing initial owner")
			}
			sql(`INSERT INTO ai_limits VALUES ('tasks','budget','task_id',1,'limited','one',1,'digest');
				INSERT INTO module_agent_references VALUES ('other','worker');
				INSERT INTO module_agent_reference_versions VALUES ('other','0123456789abcdef0123456789abcdef')`)
			call := func(method, suffix string, want bool) {
				t.Helper()
				code, body := unixCall(t, d.p.Socket(), method, "/api/modules/tasks"+suffix, "")
				if (code == 200) != want || code == 0 {
					t.Fatalf("%s tasks%s = %d %s, want success %t", method, suffix, code, body, want)
				}
			}
			call("DELETE", "", false)
			switch failure {
			case "files":
				if os.Geteuid() == 0 {
					t.Skip("root bypasses directory permissions")
				}
				if err := os.Chmod(root, 0500); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(root, 0700)
			case "commit":
				sql(`CREATE TRIGGER reject BEFORE DELETE ON modules WHEN OLD.name='tasks' BEGIN SELECT RAISE(FAIL,'commit'); END`)
			case "mail":
				sql(`CREATE TRIGGER reject BEFORE DELETE ON mail_addresses WHEN OLD.module='tasks' BEGIN SELECT RAISE(FAIL,'mail'); END`)
			case "limits":
				sql(`CREATE TRIGGER reject BEFORE DELETE ON ai_limits WHEN OLD.module='tasks' BEGIN SELECT RAISE(FAIL,'limits'); END`)
			case "missing record":
				d.stop()
				sql("DELETE FROM modules WHERE name='tasks'")
				for _, mode := range []string{"off", ""} {
					o.Modules = mode
					d = startTasksAtReady(t, o.BaseDir, dir, o)
					call("DELETE", "?force=true", false)
					call("POST", "/enable", false)
					d.stop()
					if _, err := os.Stat(filepath.Join(root, "workdir", "tasks.db")); err != nil || value(id) != "" || value(removed) != "0" || value(held) != "1" || value(addresses) != "1" || value(limits) != "1" {
						t.Fatalf("unowned data lost or reclaimed: %v", err)
					}
				}
				return
			}
			call("DELETE", "?force=true", false)
			if value(removed) != "1" {
				t.Fatal("no tombstone")
			}
			d.stop()
			if failure == "files" {
				if err := os.Chmod(root, 0700); err != nil {
					t.Fatal(err)
				}
			} else if _, err := os.Lstat(root); !os.IsNotExist(err) {
				t.Fatalf("directory should already be gone: %v", err)
			}
			d = startTasksAtReady(t, o.BaseDir, dir, o)
			call("POST", "/enable", false)
			if failure == "files" || failure == "commit" {
				call("POST", "/disable", false)
				call("POST", "/restart", false)
				if value(id) != prior || value("SELECT enabled FROM modules WHERE name='tasks'") != "0" || value(held) != "1" || value(addresses) != "1" || value(limits) != "1" {
					t.Fatal("pending removal lost ownership")
				}
				if _, err := os.Lstat(root); os.IsNotExist(err) != (failure == "commit") {
					t.Fatalf("unexpected directory state: %v", err)
				}
			} else {
				if value(id) != "" || value(held) != "0" || failure == "mail" && value(addresses) != "1" || failure == "limits" && value(limits) != "1" {
					t.Fatal("unexpected postcommit state")
				}
			}
			sql("DROP TRIGGER IF EXISTS reject")
			switch failure {
			case "mail":
				// Explicit enable itself must be able to retry the cleanup.
				call("POST", "/enable", true)
				waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
				if value(id) == "" || value(id) == prior || value(removed) != "0" {
					t.Fatal("expected new installation after cleanup retry")
				}
				return
			case "limits":
				// A later startup can clean up after the removal has committed.
				d.stop()
				o.Modules = "off"
				d = startTasksAtReady(t, o.BaseDir, dir, o)
				if value(limits) != "0" || value(removed) != "1" {
					t.Fatal("postcommit cleanup not retried on startup")
				}
				d.stop()
				o.Modules = ""
				d = startTasksAtReady(t, o.BaseDir, dir, o)
			default:
				call("DELETE", "?force=true", true)
			}
			if value(removed) != "1" || value(id) != "" || value(held) != "0" || value(addresses) != "0" || value(limits) != "0" {
				t.Fatal("incomplete cleanup")
			}
			if value("SELECT count(*) FROM module_agent_references JOIN module_agent_reference_versions USING(module) WHERE module='other'") != "1" {
				t.Fatal("other owner removed")
			}
			refs, err := store.NewAgentReferences(st).Page(t.Context(), "tasks", 0, 1, "")
			if err != nil || refs.Version != "0" || refs.Total != 0 {
				t.Fatalf("retired references: %+v %v", refs, err)
			}
			call("POST", "/enable", true)
			waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
			if value(id) == "" || value(id) == prior || value(removed) != "0" {
				t.Fatal("expected new installation")
			}
		})
	}
}

// Sequential because startTasksDaemon isolates the agent environment.
func TestTasksGoalRemoval(t *testing.T) {
	base := newModuleBase(t)
	d := startTasksDaemon(t, base, Options{})
	private := openTasksDB(t, base)
	core, err := store.Open(d.p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	for _, mode := range []string{"remove", "purge", "keep"} {
		t.Run(mode, func(t *testing.T) {
			name := "worker-" + mode
			route := "/api/agents/" + name
			d.createAgent(t, name, "context")
			waitGoalOwner(t, d.p.Socket(), name)
			// Disable Goal to give this owner a durable, explicitly cleared row.
			if _, err := d.cl.Call("POST", route+"/goal-enabled", map[string]any{"enabled": false}); err != nil {
				t.Fatal(err)
			}
			hasGoal := func() bool {
				var present bool
				if err := private.QueryRow("SELECT EXISTS(SELECT 1 FROM task_agent_goals WHERE agent=?)", name).Scan(&present); err != nil {
					t.Fatal(err)
				}
				return present
			}
			if !testutil.WaitFor(10*time.Second, hasGoal) {
				t.Fatal("missing Goal row before removal")
			}
			if mode != "remove" {
				route += "?" + mode + "=true"
			}
			code, body := unixCall(t, d.p.Socket(), "DELETE", route, "")
			var response struct {
				Result struct{ Deleted, Kept []string }
			}
			const goal = "task_agent_goals"
			keep := mode == "keep"
			if err := json.Unmarshal([]byte(body), &response); err != nil || code != 200 || strings.Count(body, goal) != 1 ||
				slices.Contains(response.Result.Kept, goal) != keep || slices.Contains(response.Result.Deleted, goal) == keep {
				t.Fatalf("removal report: %d %s, %v", code, body, err)
			}
			var seq int64
			if err := core.Reader().QueryRow("SELECT seq FROM module_events WHERE type='agent.removed' AND agent=?", name).Scan(&seq); err != nil {
				t.Fatal(err)
			}
			if !testutil.WaitFor(10*time.Second, func() bool {
				var cursor int64
				if err := private.QueryRow("SELECT seq FROM task_event_cursor WHERE name='iteration'").Scan(&cursor); err != nil {
					t.Fatal(err)
				}
				return cursor >= seq
			}) {
				t.Fatalf("Tasks did not consume agent.removed at %d", seq)
			}
			if hasGoal() != keep {
				t.Fatalf("expected Goal retained = %t after %s", keep, mode)
			}
		})
	}
}
