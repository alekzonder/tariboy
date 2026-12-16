package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/client"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func supervisedOptions(t *testing.T, dir string) Options {
	t.Helper()
	base, runtime := testutil.ShortDir(t), testutil.ShortDir(t)
	t.Setenv("HOME", testutil.ShortDir(t))
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	reattachedBin(t, runtime)
	return Options{BaseDir: base, runtimeDir: runtime, exeDir: dir, Listen: "unix", LogLevel: "error", Onboarding: "off"}
}

// Pause each verified launch before exec and observe the assigned identity
// through the same private API that the child will call.
func gateTaskLaunch(ctx context.Context, o *Options) (<-chan taskLaunch, <-chan modulehost.ProcHandle, chan<- struct{}) {
	launches := make(chan taskLaunch)
	started := make(chan modulehost.ProcHandle, 1)
	proceed := make(chan struct{})
	o.moduleRunner = taskRunner{
		before: func(l taskLaunch) {
			select {
			case launches <- l:
			case <-ctx.Done():
				return
			}
			select {
			case <-proceed:
			case <-ctx.Done():
			}
		}, started: func(child modulehost.ProcHandle) {
			select {
			case started <- child:
			case <-ctx.Done():
			}
		},
	}
	return launches, started, proceed
}

func awaitTaskLaunch[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("no Tasks launch")
	}
	var zero T
	return zero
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
			initial := startTasksAtReady(t, p.Base, dir, o)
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
			ctx, cancel := context.WithCancel(t.Context())
			launches, started, proceed := gateTaskLaunch(ctx, &o)
			done := make(chan error, 1)
			o.Ready = func() {}
			defer isolateTasksDaemon(t, o.BaseDir, o.runtimeDir)()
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
			first := awaitTaskLaunch(t, launches)
			probe, stop := context.WithTimeout(ctx, 2*time.Second)
			refs, err := modkit.NewClient(first.DaemonSocket, first.Token).AgentReferences(probe)
			stop()
			if first.ID == "" || first.Login != "alice" || first.Base != p.Base || first.Workflows != p.WorkflowsDir() || err != nil || refs.Version != revision {
				t.Fatalf("unexpected Tasks launch or reference version %q, err=%v", refs.Version, err)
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
					if !errors.Is(err, modulehost.ErrNotRunning) {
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
			proceed <- struct{}{}
			child := awaitTaskLaunch(t, started)
			if network == "tcp" {
				return
			}
			waitAnswer(t, sock, "GET", "/api/modules", 200, `"state":"running"`)
			waitAnswer(t, sock, "GET", "/api/task-queues", 200, "TASK")
			t.Chdir(t.TempDir())
			if err := st.ConfigSet("customer_login", "bob"); err != nil {
				t.Fatal(err)
			}
			installed := filepath.Join(p.ModulesDir(), "tasks", version.Version, "tariboy-module-tasks")
			if err := os.Rename(installed, installed+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(installed, []byte("#!/bin/sh\ntouch wrong-child\n"), 0700); err != nil {
				t.Fatal(err)
			}
			killTaskChild(t, child)
			waitAnswer(t, sock, "GET", "/api/modules", 200, "verification")
			waitAnswer(t, sock, "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
			checkTaskLink(t, p, false)
			if _, err := os.Stat(filepath.Join(p.ModulesDir(), "tasks", "workdir", "wrong-child")); !os.IsNotExist(err) {
				t.Fatal("changed child executed")
			}
			if err := os.Rename(installed+".saved", installed); err != nil {
				t.Fatal(err)
			}
			next := awaitTaskLaunch(t, launches)
			if next.Token == first.Token || next.ID != first.ID || next.Login != first.Login || next.Base != first.Base || next.Workflows != first.Workflows {
				t.Fatal("unexpected replacement identity")
			}
			checkModuleResponse(t, next.DaemonSocket, first.Token, modproto.APIPrefix+"agents", 401)
			proceed <- struct{}{}
			if nextChild := awaitTaskLaunch(t, started); nextChild.Pid() == child.Pid() {
				t.Fatal("same process")
			}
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
			storetest.Seed(t, p.DB())
			switch mode {
			case "absent":
				o.exeDir = t.TempDir()
			case "tombstoned", "disabled", "off":
				d := startTasksDaemon(t, p.Base, o)
				switch mode {
				case "tombstoned":
					if _, err := d.cl.Call("DELETE", "/api/modules/tasks?force=true", nil); err != nil {
						t.Fatal(err)
					}
				case "disabled":
					if _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
						t.Fatal(err)
					}
				case "off":
					o.Modules = "off"
				}
				d.stop()
			}
			o.moduleRunner = taskRunner{before: func(taskLaunch) { t.Errorf("started Tasks in %s", mode) }}
			buildBasicImage(t, p.ImagesDir(), "goal")
			sp := &survivingShimSpawner{fired: make(chan struct{})}
			t.Cleanup(sp.close)
			o.Spawner = sp
			o.onPrepare = func(_ modproto.IterationPrepareRequest, _ modproto.IterationPrepareResponse, handled bool, err error) {
				if handled || err != nil {
					t.Errorf("unexpected handler %v, %v", handled, err)
				}
			}
			d := startTasksAtReady(t, p.Base, o.exeDir, o)
			checkTaskLink(t, p, false)
			if code, body := unixCall(t, p.Socket(), "GET", "/api/task-queues", ""); code != 404 {
				t.Fatalf("queue route = %d, want 404: %s", code, body)
			}
			if _, err := d.cl.Call("POST", "/api/agents", map[string]any{"name": "worker", "image": "basic:latest", "harness": "stub", "capabilities": "context,goal", "loop": true}); err != nil {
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
			startTasksAtReady(t, p.Base, o.exeDir, o)
			if sp.starts.Load() != 1 {
				t.Fatal("replaced a live iteration")
			}
			if err := sp.finish(); err != nil {
				t.Fatal(err)
			}
			tools := toolsSocket(p, "worker")
			waitAnswer(t, tools, "POST", "/tools/goal/set", 503, modproto.CodeModuleUnavailable)
			waitAnswer(t, tools, "POST", "/tools/tasks/ls", 404, "capability_disabled")
		})
	}
}

// Sequential because supervisedOptions isolates environment variables.
func TestTasksStartupInstallation(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	st := storetest.OpenAt(t, p.DB())
	dbPath := filepath.Join(p.ModulesDir(), "tasks", "workdir", "tasks.db")
	var id, revision string
	check := func() {
		t.Helper()
		var current, next string
		if !testutil.WaitFor(10*time.Second, func() bool {
			return st.Reader().QueryRow(`SELECT installation_id, r.version FROM modules p JOIN module_agent_reference_versions r ON p.name=r.module WHERE p.name='tasks'`).Scan(&current, &next) == nil && next != "0" && next != revision
		}) {
			t.Fatal("supervised Tasks did not confirm a fresh reference version")
		}
		if current == "" || (id != "" && current != id) {
			t.Fatal("installation changed")
		}
		id, revision = current, next
	}
	d := startTasksAtReady(t, p.Base, dir, o)
	check()
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
		t.Fatal(err)
	}
	d.stop()
	d = startTasksAtReady(t, p.Base, dir, o)
	waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	if _, err := d.cl.Call("POST", "/api/modules/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	check()
	d.stop()
	o.Modules = "off"
	d = startTasksAtReady(t, p.Base, dir, o)
	waitAnswer(t, p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	d.stop()
	o.Modules = ""
	d = startTasksAtReady(t, p.Base, dir, o)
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
	d := startTasksAtReady(t, o.BaseDir, dir, o)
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
	go func() { _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); disabled <- err }()
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 404, "not_found")
	waitAnswer(t, sock, "POST", "/tools/tasks/mine", 503, modproto.CodeModuleUnavailable)
	select {
	case <-disabled:
		t.Fatal("disabled before accepted tool drained")
	// Hold beyond SDK HTTP shutdown so its grace alone cannot pass this test.
	case <-time.After(3200 * time.Millisecond):
	}
	if !socketAnswers(tasksSocket(d.p)) {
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
	if _, err := d.cl.Call("POST", "/api/modules/tasks/enable", nil); err != nil {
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
	d := startTasksAtReady(t, o.BaseDir, dir, o)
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
	d = startTasksAtReady(t, o.BaseDir, dir, o)
	if time.Since(start) >= taskRegistrationsWait {
		t.Error("did not report failed attempt")
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
	(&budgetDaemon{moduleDaemon: d, proxy: px}).mustRefuse(t, task.Key, "previous")
}

func killTaskChild(t *testing.T, child modulehost.ProcHandle) {
	t.Helper()
	proc, err := os.FindProcess(child.Pid())
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
}

func checkTaskLink(t *testing.T, p paths.Paths, present bool) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(p.RuntimeDir(), "bin", "ttasks")); !os.IsNotExist(err) {
		t.Fatalf("global ttasks: %v", err)
	}
	alias := filepath.Join(p.RuntimeDir(), "agent-programs", "worker", "ttasks")
	target, err := os.Readlink(alias)
	if !present {
		if !os.IsNotExist(err) {
			t.Fatalf("unexpected alias %s -> %s (%v)", alias, target, err)
		}
		return
	}
	want := filepath.Join(p.ModulesDir(), "tasks", version.Version, "tariboy-tasks")
	if err != nil || target != want {
		t.Fatalf("ttasks -> %q (%v), want %q", target, err, want)
	}
}

// Sequential because the daemon sets the default command search path.
func TestTasksStartupAgentAlias(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	oldBin := filepath.Join(o.runtimeDir, "bin")
	t.Setenv("PATH", oldBin+":"+os.Getenv("PATH"))
	d := startTasksDaemon(t, o.BaseDir, o)
	checkTaskLink(t, d.p, true)
	path := filepath.SplitList(os.Getenv("PATH"))
	if path[0] != filepath.Join(o.runtimeDir, "core-bin") || slices.Contains(path, oldBin) {
		t.Fatalf("unexpected runtime path %v", path)
	}
	if err := os.WriteFile(d.p.HandoffMarker(), nil, 0600); err != nil {
		t.Fatal(err)
	}
	d.stop()
	checkTaskLink(t, d.p, true)
	d = startTasksDaemon(t, o.BaseDir, o)
	checkTaskLink(t, d.p, true)
	if _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
		t.Fatal(err)
	}
	checkTaskLink(t, d.p, false)
	if _, err := d.cl.Call("POST", "/api/modules/tasks/enable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	checkTaskLink(t, d.p, true)
	d.stop()
	checkTaskLink(t, d.p, false)
}

// Sequential because each daemon sets the default command search path.
func TestTasksStartupAgentAliasBeforeHealth(t *testing.T) {
	dir := tasksModuleBinaries(t)
	for _, action := range []string{"disable", "stop"} {
		t.Run(action, func(t *testing.T) {
			o := supervisedOptions(t, dir)
			d := startTasksDaemon(t, o.BaseDir, o)
			if err := os.WriteFile(d.p.HandoffMarker(), nil, 0600); err != nil {
				t.Fatal(err)
			}
			d.stop()
			checkTaskLink(t, d.p, true)

			// Hold the SDK lock so no replacement can reach its first health check.
			lock, err := os.Open(filepath.Join(d.p.ModulesDir(), "tasks", "workdir", "module.lock"))
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			d = startTasksAtReady(t, o.BaseDir, dir, o)
			checkTaskLink(t, d.p, true)
			if code, body := unixCall(t, d.p.Socket(), "GET", "/api/task-queues", ""); code != 503 {
				t.Fatalf("before health = %d %s", code, body)
			}
			if action == "disable" {
				if _, err := d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
					t.Fatal(err)
				}
			} else {
				d.stop()
			}
			checkTaskLink(t, d.p, false)
		})
	}
}

// Sequential because each installation has its own process environment.
func TestTasksStartupRequiresOriginalDatabase(t *testing.T) {
	dir := tasksModuleBinaries(t)
	other := supervisedOptions(t, dir)
	foreign := startTasksDaemon(t, other.BaseDir, other)
	foreign.stop()
	o, st, d := pooledWorker(t, dir)
	if _, err := d.cl.Call("POST", "/api/task-queues/TASK/workflow-triggers",
		map[string]any{"pattern": "user:*", "action": "create_task"}); err != nil {
		t.Fatal(err)
	}
	d.stop()
	if _, err := st.DB.Exec(`INSERT INTO ai_limits VALUES ('tasks','budget','task_id',1,'limited','one',1,'digest')`); err != nil {
		t.Fatal(err)
	}
	const held = `SELECT version FROM module_agent_references JOIN module_agent_reference_versions USING(module)
		JOIN ai_limits USING(module) WHERE agent='worker' AND module='tasks' AND id='budget'`
	var revision string
	if err := st.Reader().QueryRow(held).Scan(&revision); err != nil || revision == "0" {
		t.Fatalf("initial hold: %q, %v", revision, err)
	}
	path := filepath.Join(d.p.ModulesDir(), "tasks", "workdir", "tasks.db")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	cursor := tasksCursor(t, d.p.DB())
	for _, failure := range []string{"lost", "mismatched"} {
		t.Run(failure, func(t *testing.T) {
			otherDB := filepath.Join(foreign.p.ModulesDir(), "tasks", "workdir", "tasks.db")
			if failure == "mismatched" {
				if err := os.Rename(otherDB, path); err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan modulehost.ProcHandle, 1)
			o.moduleRunner = taskRunner{started: func(p modulehost.ProcHandle) {
				select {
				case started <- p:
				default:
				}
			}}
			refused := startTasksAtReady(t, o.BaseDir, dir, o)
			child := awaitTaskLaunch(t, started)
			awaitTaskLaunch(t, child.Done())
			waitAnswer(t, refused.p.Socket(), "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
			refused.sendToQueue(t, "TASK", failure)
			refused.stop()
			var got string
			if err := st.Reader().QueryRow(held).Scan(&got); err != nil || got != revision || tasksCursor(t, d.p.DB()) != cursor {
				t.Fatalf("lost hold, limit or cursor: %q, %v", got, err)
			}
			if failure == "lost" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("lost database was replaced: %v", err)
				}
			} else if err := os.Rename(path, otherDB); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	o.moduleRunner = nil
	startTasksDaemon(t, o.BaseDir, o)
	if !testutil.WaitFor(10*time.Second, func() bool {
		return tasksTitled(t, d.base, "TASK", "lost") == 1 && tasksTitled(t, d.base, "TASK", "mismatched") == 1
	}) {
		t.Fatal("restored service did not process both waiting letters")
	}
}
