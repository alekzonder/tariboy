package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agentdir"
	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/client"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
)

func tasksModuleBinaries(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("go", "build", "-o", filepath.Join(dir, "tariboy-module-tasks"), "./testdata/tasks-module")
	cmd.Env = append(os.Environ(), "HOME="+testutil.RealHome())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build tasks sibling: %v\n%s", err, out)
	}
	return dir
}

func supervisedOptions(t *testing.T, dir string) Options {
	t.Helper()
	base, runtime := testutil.ShortDir(t), testutil.ShortDir(t)
	t.Setenv("HOME", testutil.ShortDir(t))
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	return Options{supervisedTasks: true, BaseDir: base, runtimeDir: runtime, exeDir: dir, Listen: "unix", LogLevel: "error", Onboarding: "off"}
}

type tasksProbe struct {
	PID                                    int
	ID, Login, Base, Workflows, References string
}

func holdTasks(t *testing.T, l *net.UnixListener) (tasksProbe, func()) {
	t.Helper()
	_ = l.SetDeadline(time.Now().Add(10 * time.Second))
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	var p tasksProbe
	if err := json.NewDecoder(c).Decode(&p); err != nil {
		t.Fatal(err)
	}
	return p, func() {
		if _, err := c.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	}
}

// Sequential because each daemon and its child use isolated environment variables.
func TestTasksStartupProvider(t *testing.T) {
	dir := tasksModuleBinaries(t)
	for _, network := range []string{"custom", "tcp"} {
		t.Run(network, func(t *testing.T) {
			o := supervisedOptions(t, dir)
			p := paths.New(o.BaseDir)
			// Create the installation before adding registrations and a probe.
			// Unowned data must never be treated as an empty first install.
			st := storetest.OpenAt(t, p.DB())
			initial := startModuleDaemon(t, p.Base, dir, o)
			waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 200, "TASK")
			initial.stop()
			var revision string
			if err := st.DB.QueryRow("SELECT version FROM module_agent_reference_versions WHERE module='tasks'").Scan(&revision); err != nil {
				t.Fatal(err)
			}
			sock := filepath.Join(o.runtimeDir, "custom.sock")
			o.Listen = "unix:" + sock
			if network == "tcp" {
				o.Listen = "tcp:127.0.0.1:0"
				o.AuthTokenFile = filepath.Join(o.runtimeDir, "token")
				if err := os.WriteFile(o.AuthTokenFile, []byte("test-only"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				// Launch through relative symlinks, then replace the child from another directory.
				root := testutil.ShortDir(t)
				p.Base = filepath.Join(root, "selected")
				if err := os.Symlink(o.BaseDir, p.Base); err != nil {
					t.Fatal(err)
				}
				runtime := filepath.Join(root, "runtime")
				if err := os.Symlink(o.runtimeDir, runtime); err != nil {
					t.Fatal(err)
				}
				t.Chdir(root)
				o.BaseDir, o.runtimeDir = "selected", "runtime"
				o.onPrivateAPI = func(api *privateAPI) {
					if socket := api.listener.Addr().String(); !strings.HasPrefix(socket, runtime+string(filepath.Separator)) {
						t.Errorf("private socket lost selected runtime root: %s", socket)
					}
				}
			}
			if _, err := st.DB.Exec(`INSERT INTO mail_addresses VALUES ('queue:OLD','tasks','now');
 UPDATE mail_address_cursors SET delivered_seq=42 WHERE module='tasks';
 INSERT INTO ai_limits VALUES ('tasks','budget','task_id',1,'limited','one',1,'digest')`); err != nil {
				t.Fatal(err)
			}
			if err := st.ConfigSet("customer_login", " user:alice "); err != nil {
				t.Fatal(err)
			}
			buildBasicImage(t, p.ImagesDir(), "tasks", "goal")
			l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(p.PluginsDir(), "tasks", "probe"), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			prepared := make(chan error, 1)
			o.onPrepare = func(_ modproto.IterationPrepareRequest, _ modproto.IterationPrepareResponse, handled bool, err error) {
				if !handled {
					err = errors.New("skipped required hook")
				}
				select {
				case prepared <- err:
				default:
				}
			}
			o.onTasksModule = func(plugins.EmbeddedEnv) { t.Error("embedded Tasks started beside the sibling") }
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			o.Ready = func() {}
			go func() { done <- Run(ctx, daemonTestOptions(o)) }()
			defer func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(15 * time.Second):
					t.Error("daemon did not stop")
				}
			}()
			first, release := holdTasks(t, l)
			if first.ID == "" || first.Login != "alice" || first.Base != p.Base || first.Workflows != p.WorkflowsDir() || first.References != revision {
				t.Fatalf("bad launch: %+v", first)
			}
			var kept int
			if err := st.DB.QueryRow(`SELECT count(*) FROM mail_addresses a JOIN mail_address_cursors c USING(module) JOIN ai_limits l USING(module) WHERE a.address='queue:OLD' AND c.delivered_seq=42 AND l.id='budget'`).Scan(&kept); err != nil || kept != 1 {
				t.Fatalf("owned data lost: %d %v", kept, err)
			}
			if network == "custom" {
				waitAnswer(t, sock, "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
				d := moduleDaemon{cl: client.New(sock)}
				d.createAgent(t, "worker", "context,tasks,goal")
				if _, err := d.cl.Call("POST", "/api/agents/worker/start", nil); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-prepared:
					if !errors.Is(err, plugins.ErrNotRunning) {
						t.Fatalf("required hook: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("no preparation")
				}
				waitAnswer(t, toolsSocket(p, "worker"), "POST", "/tools/goal/set", 503, modproto.CodeModuleUnavailable)
				layout := agentdir.New(p.AgentsDir(), "worker")
				if prompts, err := filepath.Glob(layout.PromptPath("*")); err != nil || len(prompts) != 0 {
					t.Fatal("prompt after failed preparation", prompts, err)
				}
				if leases, err := aiproxy.OpenTokenRegistry(p.ProxyHandoffFile(), nil); err != nil || leases.Count() != 0 {
					t.Fatal("unexpected proxy lease", err)
				}
			}
			release()
			if network == "tcp" {
				return
			}
			waitAnswer(t, sock, "GET", "/api/plugins", 200, `"state":"running"`)
			waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
			t.Chdir(t.TempDir())
			if err := st.ConfigSet("customer_login", "bob"); err != nil {
				t.Fatal(err)
			}
			installed := filepath.Join(p.PluginsDir(), "tasks", version.Version, "tariboy-module-tasks")
			if err := os.Rename(installed, installed+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(installed, []byte("#!/bin/sh\ntouch wrong-child\n"), 0700); err != nil {
				t.Fatal(err)
			}
			child, err := os.FindProcess(first.PID)
			if err != nil {
				t.Fatal(err)
			}
			if err := child.Kill(); err != nil {
				t.Fatal(err)
			}
			waitAnswer(t, sock, "GET", "/api/plugins", 200, "verification")
			waitAnswer(t, sock, "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
			if _, err := os.Stat(filepath.Join(p.PluginsDir(), "tasks", "workdir", "wrong-child")); !os.IsNotExist(err) {
				t.Fatal("changed child executed")
			}
			if err := os.Rename(installed+".saved", installed); err != nil {
				t.Fatal(err)
			}
			next, release := holdTasks(t, l)
			if next.PID == first.PID || next.ID != first.ID || next.Login != first.Login || next.Base != first.Base || next.Workflows != first.Workflows {
				t.Fatalf("unexpected replacement: %+v", next)
			}
			release()
			waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
		})
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksStartupAbsent(t *testing.T) {
	dir := tasksModuleBinaries(t)
	for _, mode := range []string{"absent", "tombstoned", "disabled", "off"} {
		t.Run(mode, func(t *testing.T) {
			o := supervisedOptions(t, dir)
			p := paths.New(o.BaseDir)
			st := storetest.OpenAt(t, p.DB())
			records := plugins.NewStore(st, time.Now)
			switch mode {
			case "absent":
				o.exeDir = t.TempDir()
			case "tombstoned":
				if err := records.AddTombstone("tasks"); err != nil {
					t.Fatal(err)
				}
			case "disabled", "off":
				if err := records.Upsert(plugins.Record{Name: "tasks", ProtocolVersion: 2, Exec: "tariboy-module-tasks", Version: version.Version, Enabled: mode == "off", Bundled: true}); err != nil {
					t.Fatal(err)
				}
				if mode == "off" {
					o.Modules = "off"
				}
			}
			buildBasicImage(t, p.ImagesDir(), "goal")
			sp := &survivingShimSpawner{fired: make(chan struct{})}
			t.Cleanup(sp.close)
			o.Spawner = sp
			o.onPrepare = func(_ modproto.IterationPrepareRequest, _ modproto.IterationPrepareResponse, handled bool, err error) {
				if handled || err != nil {
					t.Errorf("unexpected handler %v, %v", handled, err)
				}
			}
			d := startModuleDaemon(t, p.Base, o.exeDir, o)
			if code, body := unixCall(t, p.Socket(), "GET", "/api/task-queues", ""); code != 404 {
				t.Fatalf("queue route = %d, want 404: %s", code, body)
			}
			if _, err := d.cl.Call("POST", "/api/agents", map[string]any{"name": "worker", "image": "basic:latest", "harness": "stub", "plugins": "context,goal", "loop": true}); err != nil {
				t.Fatal(err)
			}
			if _, err := d.cl.Call("POST", "/api/agents/worker/start", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := d.cl.Call("POST", "/api/mail", map[string]any{"to": "agent:worker", "text": "work"}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-sp.fired:
			case <-time.After(5 * time.Second):
				t.Fatal("ordinary iteration blocked")
			}
			d.stop()
			startModuleDaemon(t, p.Base, o.exeDir, o)
			if sp.starts.Load() != 1 {
				t.Fatal("replaced a live iteration")
			}
			if err := sp.finish(); err != nil {
				t.Fatal(err)
			}
			tools := toolsSocket(p, "worker")
			waitAnswer(t, tools, "POST", "/tools/goal/set", 503, modproto.CodeModuleUnavailable)
			waitAnswer(t, tools, "POST", "/tools/tasks/ls", 404, "plugin_disabled")
		})
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksStartupInstallation(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	st := storetest.OpenAt(t, p.DB())
	dbPath := filepath.Join(p.PluginsDir(), "tasks", "workdir", "tasks.db")
	var id, revision string
	check := func() {
		t.Helper()
		var current, next string
		if !testutil.WaitFor(10*time.Second, func() bool {
			return st.Reader().QueryRow(`SELECT installation_id, r.version FROM plugins p JOIN module_agent_reference_versions r ON p.name=r.module WHERE p.name='tasks'`).Scan(&current, &next) == nil && next != "0" && next != revision
		}) {
			t.Fatal("supervised Tasks did not confirm a fresh reference version")
		}
		if current == "" || (id != "" && current != id) {
			t.Fatal("installation changed")
		}
		id, revision = current, next
	}
	d := startModuleDaemon(t, p.Base, dir, o)
	check()
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/disable", nil); err != nil {
		t.Fatal(err)
	}
	d.stop()
	d = startModuleDaemon(t, p.Base, dir, o)
	waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	check()
	d.stop()
	o.Modules = "off"
	d = startModuleDaemon(t, p.Base, dir, o)
	waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	d.stop()
	o.Modules = ""
	d = startModuleDaemon(t, p.Base, dir, o)
	check()
	d.stop()
	if reopened, err := os.Stat(dbPath); err != nil || !os.SameFile(info, reopened) {
		t.Fatalf("private database replaced: %v", err)
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksStartupRegistrationReady(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	storetest.Seed(t, p.DB())
	buildBasicImage(t, p.ImagesDir(), "tasks")
	o.Spawner = &endSpawner{}
	start := time.Now()
	d := startModuleDaemon(t, o.BaseDir, dir, o)
	if time.Since(start) >= taskRegistrationsWait {
		t.Fatal("proxy readiness waited for timeout despite registration")
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	d.createAgent(t, "worker", "context,tasks")
	if _, err := d.cl.Call("POST", "/api/agents/worker/start", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "TASK", "title": "late body", "assignee": "worker"}); err != nil {
		t.Fatal(err)
	}
	sock := toolsSocket(d.p, "worker")
	waitAnswer(t, sock, "POST", "/tools/tasks/mine", 200, "late body")
	release := make(chan struct{})
	late, err := holdUntil(sock, func() bool {
		select {
		case <-release:
			return true
		default:
			return false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled := make(chan error, 1)
	go func() { _, err := d.cl.Call("POST", "/api/plugins/tasks/disable", nil); disabled <- err }()
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	waitAnswer(t, sock, "POST", "/tools/tasks/mine", 503, modproto.CodeModuleUnavailable)
	select {
	case <-disabled:
		t.Fatal("disabled before accepted tool drained")
	// Hold beyond SDK HTTP shutdown so its grace alone cannot pass this test.
	case <-time.After(3200 * time.Millisecond):
	}
	if !socketAnswers(filepath.Join(d.p.PluginsDir(), "tasks", "plugin.sock")) {
		t.Error("module.stop ran before accepted tool drained")
	}
	close(release)
	if h := <-late; h.err != nil || h.code != 200 || !strings.Contains(h.body, "late body") {
		t.Fatalf("late body on disable = %+v", h)
	}
	select {
	case err := <-disabled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("disable did not finish")
	}
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "POST", "/tools/tasks/mine", 200, "late body")
	held, err := holdCall(sock)
	if err != nil {
		t.Fatal(err)
	}
	d.stop()
	if h := <-held; h.err != nil || h.code != 200 || !strings.Contains(h.body, "late body") {
		t.Fatalf("late body = %+v", h)
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksStartupRegistrationLastBudget(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	db := paths.New(o.BaseDir).DB()
	st := storetest.OpenAt(t, db)
	if err := st.ConfigSet("proxy", `{"upstreams":{"anthropic":{"BaseURL":"http://127.0.0.1:1"}}}`); err != nil {
		t.Fatal(err)
	}
	var px *aiproxy.Proxy
	o.onProxy = func(p *aiproxy.Proxy) { px = p }
	d := startModuleDaemon(t, o.BaseDir, dir, o)
	first := &budgetDaemon{moduleDaemon: d, proxy: px}
	task := first.budgetTask(t, "TASK", 1)
	d.stop()
	spendOn(t, db, task.Key, 1)
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_limits BEFORE DELETE ON ai_limits BEGIN SELECT RAISE(FAIL,'refused'); END;
	UPDATE ai_limits SET digest='different',message='budget exceeded: task previous';
	CREATE TRIGGER reject_update BEFORE UPDATE ON ai_limits BEGIN SELECT RAISE(FAIL,'refused'); END;`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	d = startModuleDaemon(t, o.BaseDir, dir, o)
	if time.Since(start) >= taskRegistrationsWait {
		t.Error("did not report failed attempt")
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
	(&budgetDaemon{moduleDaemon: d, proxy: px}).mustRefuse(t, task.Key, "previous")
}
