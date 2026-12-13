package daemon

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/schedule"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// phaseOptions are daemon options for a phase test rooted in a seeded base.
func phaseOptions(t *testing.T) Options {
	t.Helper()
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	return daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error"})
}

// phaseCore runs setupProcess and openStore, and unwinds them when the test ends.
func phaseCore(t *testing.T, o Options) (*process, *coreParts, *shutdownStack) {
	t.Helper()
	stack := &shutdownStack{}
	t.Cleanup(func() { stack.run(nil, nil) })
	proc, err := setupProcess(context.Background(), o, stack)
	if err != nil {
		t.Fatal(err)
	}
	c, err := openStore(context.Background(), proc, stack)
	if err != nil {
		t.Fatal(err)
	}
	return proc, c, stack
}

func TestSetupProcessWritesAndRemovesPidfile(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	var stack shutdownStack
	proc, err := setupProcess(context.Background(), o, &stack)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proc.paths.PidFile()); err != nil {
		t.Fatalf("pidfile missing after setup: %v", err)
	}
	stack.run(proc.log, nil)
	if _, err := os.Stat(proc.paths.PidFile()); !os.IsNotExist(err) {
		t.Fatalf("pidfile left after shutdown: %v", err)
	}
}

// The guard is the one phase test with a socket: a live socket is what it
// detects.
func TestSetupProcessRefusesLiveSocket(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	sock := paths.New(o.BaseDir).Socket()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var stack shutdownStack
	if _, err := setupProcess(context.Background(), o, &stack); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("setupProcess = %v, want already running", err)
	}
}

func TestSetupProcessRejectsNonLoopbackHTTPAddr(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	o.HTTPAddr = "0.0.0.0:0"
	var stack shutdownStack
	defer stack.run(nil, nil)
	if _, err := setupProcess(context.Background(), o, &stack); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("setupProcess = %v, want loopback refusal", err)
	}
}

func TestOpenStoreRecordsAgentlessEventsUntilShutdown(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	var stack shutdownStack
	proc, err := setupProcess(context.Background(), o, &stack)
	if err != nil {
		t.Fatal(err)
	}
	c, err := openStore(context.Background(), proc, &stack)
	if err != nil {
		t.Fatal(err)
	}
	c.rec.Record("", "phase_test", "{}")
	var n int
	if err := c.st.DB.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = 'phase_test'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recorded events = %d, err = %v", n, err)
	}
	stack.run(proc.log, nil)
	if err := c.st.DB.Ping(); err == nil {
		t.Fatal("store still open after shutdown")
	}
}

func defaultQueueCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_queues WHERE prefix = 'TASK'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWaitTaskRegistrationsTimeout(t *testing.T) {
	t.Parallel()
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if err := waitTaskRegistrations(t.Context(), make(chan struct{}), nil, time.Millisecond, log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "task queue addresses and budget limits not registered yet") {
		t.Fatalf("missing registration timeout warning in %q", logs.String())
	}
}

// Tasks can finish registering before the operator API starts serving.
func TestServeWaitsForPrimaryAPIWithRegistrationsDone(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"failure", "cancel"} {
		t.Run(outcome, func(t *testing.T) {
			o := phaseOptions(t)
			proc, c, stack := phaseCore(t, o)
			tk, err := buildTasks(t.Context(), proc, c)
			if err != nil {
				t.Fatal(err)
			}
			px, err := buildProxy(t.Context(), o, proc, c)
			if err != nil {
				t.Fatal(err)
			}
			stack.push("ai-limit-events", px.limitEvents.Close)
			pl := buildPlugins(proc, c)
			mg := buildManager(t.Context(), o, proc, c, tk, px, pl)
			stack.push("manager", mg.manager.Shutdown)
			stack.push("operations", mg.cctx.Operations.Shutdown)

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				synced := make(chan struct{})
				close(synced)
				fail := make(chan struct{})
				broken := errors.New("primary listener failed")
				o.Ready = func() { t.Error("reported ready before the API served") }
				o.serveHook = func(name string, serve func() error) func() error {
					if name == "api" {
						return func() error {
							select {
							case <-fail:
								return broken
							case <-ctx.Done():
								return nil
							}
						}
					}
					t.Errorf("started %s before the API served", name)
					return func() error { return nil }
				}
				var servers shutdownStack
				defer servers.run(proc.log, nil)
				done := make(chan error, 1)
				go func() { done <- serve(ctx, o, proc, c, px, pl, mg, synced, make(chan error, 3), &servers) }()
				synctest.Wait()
				var want error
				if outcome == "cancel" {
					cancel()
				} else {
					close(fail)
					want = broken
				}
				select {
				case err := <-done:
					if !errors.Is(err, want) {
						t.Errorf("serve = %v, want %v", err, want)
					}
				case <-time.After(time.Second):
					cancel()
					t.Fatal("serve did not return promptly")
				}
			})
		})
	}
}

func checkTasksBeforeRegistration(t *testing.T, tk *taskParts) {
	t.Helper()
	if tk.runtime == nil || tk.module == nil {
		t.Fatal("task runtime or module missing")
	}
	synced := tk.runtime.QueueAddressesSynced()
	if synced == nil {
		t.Fatal("missing registration channel")
	}
	select {
	case <-synced:
		t.Fatal("task registration signaled during buildTasks")
	default:
	}
}

func TestBuildTasksSeedsDefaultQueueAndBareImage(t *testing.T) {
	t.Parallel()
	proc, c, _ := phaseCore(t, phaseOptions(t))
	tk, err := buildTasks(context.Background(), proc, c)
	if err != nil {
		t.Fatal(err)
	}
	checkTasksBeforeRegistration(t, tk)
	if n := defaultQueueCount(t, c.st.DB); n != 1 {
		t.Fatalf("default queues = %d, want 1", n)
	}
	if !tk.images.Exists(image.BareRef) {
		t.Fatal("bare image not seeded")
	}
}

func seedStartupWaits(t *testing.T, c *coreParts, principals []string) {
	t.Helper()
	ctx := t.Context()
	svc := tasks.NewService(c.st.DB, c.customerLogin, time.Now)
	svc.SetAgentSource(storetest.AgentSource(c.st.Reader()))
	customer := tasks.CustomerActor(c.customerLogin)
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "ORP", Name: "Orphans"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "ORP", Title: "orphans"})
	if err != nil {
		t.Fatal(err)
	}
	comment, err := svc.AddComment(ctx, customer, task.Key, tasks.AddCommentInput{Body: "question"})
	if err != nil {
		t.Fatal(err)
	}

	for _, principal := range principals {
		if _, err := c.st.DB.Exec(`INSERT INTO task_waiting_for(task_id, expected_principal, requesting_principal,
			requesting_comment_id, requested_at) VALUES (?, ?, 'agent:asker', ?, '2026-11-03T09:00:00Z')`,
			task.ID, principal, comment.Comment.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// No wait can close before the authenticated snapshot and pending rename
// checks. The module must finish cleanup before workers or agents start.
func TestTasksStartupOrphanCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		closed []string
	}{
		{"registered", []string{"agent:ghost", "agent:worker-.", "user:previous"}},
		{"empty", []string{"agent:worker", "agent:ghost", "agent:worker-.", "user:previous"}},
		{"agents unavailable", nil},
		{"incomplete groups", nil},
		{"pending rename", nil},
		{"canceled", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := phaseOptions(t)
			o.runtimeDir = testutil.ShortDir(t)
			proc, c, stack := phaseCore(t, o)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			waits := []string{"agent:worker", "agent:ghost", "agent:worker-.", "user:customer", "user:previous"}
			seedStartupWaits(t, c, waits)
			if tc.name == "pending rename" {
				if _, err := c.st.DB.Exec(`INSERT INTO module_events(type, agent, ts, data) VALUES
					('customer.renamed', '', '2026-12-01T00:00:00Z', '{"previous":"user:previous","current":"user:customer"}')`); err != nil {
					t.Fatal(err)
				}
			}
			tk, err := buildTasks(ctx, proc, c)
			if err != nil {
				t.Fatal(err)
			}
			checkTasksBeforeRegistration(t, tk)
			var open int
			if err := c.st.DB.QueryRow(`SELECT COUNT(*) FROM task_waiting_for WHERE resolved_at = ''`).Scan(&open); err != nil || open != len(waits) {
				t.Errorf("before binding: %d open waits, %v; want all %d", open, err, len(waits))
			}
			// Only the core's projection can see this disabled agent. The
			// database used for task state has no agents.
			c.agents = agent.NewStore(storetest.Open(t))
			if tc.name != "empty" {
				if err := c.agents.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest"}); err != nil {
					t.Fatal(err)
				}
			}
			px, err := buildProxy(ctx, o, proc, c)
			if err != nil {
				t.Fatal(err)
			}
			stack.push("ai-limit-events", px.limitEvents.Close)
			pl := buildPlugins(proc, c)
			mg := buildManager(ctx, o, proc, c, tk, px, pl)
			stack.push("manager", mg.manager.Shutdown)
			stack.push("operations", mg.cctx.Operations.Shutdown)
			handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case tc.name == "agents unavailable" && req.URL.Path == modproto.APIPrefix+"agents":
					w.WriteHeader(http.StatusServiceUnavailable)
				case tc.name == "incomplete groups" && req.URL.Path == modproto.APIPrefix+"groups":
					_, _ = w.Write([]byte(`{"ok":true,"result":null}`))
				default:
					pl.modules.api.ServeHTTP(w, req)
				}
			})
			private, err := startPrivateAPI(o.runtimeDir, handler, make(chan error, 1))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := private.stop(); err != nil {
					t.Error(err)
				}
			}()
			activated := false
			proc.onTasksModule = func(plugins.EmbeddedEnv) {
				activated = true
				for _, principal := range waits {
					var closed bool
					if err := c.st.DB.QueryRow(`SELECT resolved_at <> '' FROM task_waiting_for WHERE expected_principal = ?`, principal).Scan(&closed); err != nil {
						t.Error(err)
						continue
					}
					want := slices.Contains(tc.closed, principal)
					if closed != want {
						t.Errorf("wait on %s closed = %v, want %v", principal, closed, want)
					}
				}
			}
			if tc.name == "canceled" {
				cancel()
			}
			stop, err := startTasksModule(ctx, proc, tk, pl, private.listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			if !activated {
				t.Error("Tasks did not activate")
			}
		})
	}
}

// Startup seeding runs on the daemon context: a canceled start does no work.
func TestBuildTasksHonorsCanceledContext(t *testing.T) {
	t.Parallel()
	proc, c, _ := phaseCore(t, phaseOptions(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := buildTasks(ctx, proc, c); err != nil {
		t.Fatal(err)
	}
	if n := defaultQueueCount(t, c.st.DB); n != 0 {
		t.Fatalf("default queues = %d after canceled start, want 0", n)
	}
}

func TestBuildProxyDoesNotListen(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	proc, c, _ := phaseCore(t, o)
	px, err := buildProxy(context.Background(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	if px.proxy == nil || px.ingester == nil || px.catalog == nil {
		t.Fatal("proxy parts missing")
	}
	if addr := px.proxy.Addr(); addr != "" {
		t.Fatalf("buildProxy bound %s, want no listener", addr)
	}
}

func TestBuildManagerWiresRegistryContext(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	proc, c, _ := phaseCore(t, o)
	tk, err := buildTasks(context.Background(), proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(context.Background(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	c.customerLogin = " user:shared "
	mg := buildManager(context.Background(), o, proc, c, tk, px, buildPlugins(proc, c))
	if mg.manager == nil || mg.reg == nil {
		t.Fatal("manager parts missing")
	}
	if mg.cctx.Operator != "shared" {
		t.Fatalf("registry operator = %q, want shared", mg.cctx.Operator)
	}
	if mg.cctx.Control != mg.manager || mg.cctx.TaskServices.Call == nil || mg.cctx.Store != c.st {
		t.Fatal("registry context not wired to the built parts")
	}
}

// buildManager wires request deadlines: a request with a deadline arms a
// one-shot schedule keyed on the letter, and the reply cancels it.
func TestBuildManagerWiresMailDeadlines(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	proc, c, _ := phaseCore(t, o)
	tk, err := buildTasks(context.Background(), proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(context.Background(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	mg := buildManager(context.Background(), o, proc, c, tk, px, buildPlugins(proc, c))
	for _, name := range []string{"asker", "helper"} {
		if err := c.agents.Create(agent.Agent{Name: name, ImageRef: "basic:latest"}); err != nil {
			t.Fatal(err)
		}
	}
	sent, err := c.mail.Send(mail.Letter{From: "agent:asker", To: "agent:helper", Body: "?", NeedsReply: true, Deadline: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := mg.schedules.List("asker")
	if err != nil || len(list) != 1 || list[0].Kind != "oneshot" || !strings.Contains(list[0].MessageTemplate, sent[0].ID) {
		t.Fatalf("schedules = %+v, err = %v", list, err)
	}
	if _, _, err := c.mail.Reply(mail.ReplyRequest{As: "agent:helper", ID: sent[0].ID, Text: "done"}); err != nil {
		t.Fatal(err)
	}
	if list, _ := mg.schedules.List("asker"); len(list) != 0 {
		t.Fatalf("schedules after the reply = %+v", list)
	}
}

// The workers step cancels every worker and returns only after they finished.
func TestStartWorkersShutdownWaitsForWorkers(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	proc, c, _ := phaseCore(t, o)
	tk, err := buildTasks(context.Background(), proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(context.Background(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	mg := buildManager(context.Background(), o, proc, c, tk, px, buildPlugins(proc, c))
	started := make(chan struct{})
	finished := false
	o.schedulerRun = func(ctx context.Context, _ *schedule.Scheduler) {
		close(started)
		<-ctx.Done()
		finished = true
	}
	var stack shutdownStack
	startWorkers(context.Background(), o, proc, c, tk, px, mg, &stack)
	<-started
	stack.run(proc.log, nil)
	if !finished {
		t.Fatal("workers step returned before the scheduler finished")
	}
}

func phaseWorkflowSource(t *testing.T, version string) *workflowfile.File {
	t.Helper()
	dir := t.TempDir()
	body := `schema_version: 1
name: demo
workflow_version: ` + version + `
initial_status: work
statuses:
  - id: work
    owner: customer
    transitions: [{ on: done, to: finished }]
  - { id: finished, terminal: true }
`
	if err := os.WriteFile(filepath.Join(dir, workflowfile.DefaultFilename), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := workflowfile.Parse(dir)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestBuildTasksRejectsEmptyBase(t *testing.T) {
	// Sequential so any unintended writes land in a temporary directory.
	t.Chdir(t.TempDir())
	proc, c, _ := phaseCore(t, phaseOptions(t))
	proc.paths.Base = ""
	if _, err := buildTasks(t.Context(), proc, c); err == nil {
		t.Fatal("empty base selected the working directory")
	}
}

func TestBuildTasksRecoversWorkflowImages(t *testing.T) {
	// Sequential to model the module working in a different directory.
	host, workdir := t.TempDir(), t.TempDir()
	t.Chdir(host)
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	ctx := t.Context()
	proc, c, _ := phaseCore(t, phaseOptions(t))
	if err := os.Symlink(proc.paths.Base, "selected"); err != nil {
		t.Fatal(err)
	}
	proc.paths.Base = "selected"
	svc := tasks.NewService(c.st.DB, c.customerLogin, time.Now)
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	disk := &workflowimage.Store{Dir: filepath.Join(host, proc.paths.WorkflowsDir())}
	images := svc.OpenWorkflowImages(ctx, disk.Dir)
	first, _, err := images.PublishChecked(ctx, phaseWorkflowSource(t, "1.0.0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(disk.ContentDir(first.Name, first.Digest), 0700) })
	customer := tasks.CustomerActor(c.customerLogin)
	if _, err := svc.SetQueueWorkflow(ctx, customer, "TASK", "demo", 0); err != nil {
		t.Fatal(err)
	}
	next := phaseWorkflowSource(t, "1.1.0")
	next.RequiresSecrets = []string{"REMOTE"}
	second, _, err := disk.Publish(next, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(disk.ContentDir(second.Name, second.Digest), 0700) })
	tk, err := buildTasks(ctx, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	reg := workflowimage.Registry{Store: disk, DB: c.st.DB}
	if got, err := reg.Get(second.Digest); err != nil || got.Digest != second.Digest {
		t.Fatalf("recovered row = %s, %v", got.Digest, err)
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Digest != first.Digest || got.Revision != 1 {
		t.Fatalf("followed tag before client binding: %+v, %v", got, err)
	}
	var blocked int
	if err := c.st.DB.QueryRow("SELECT COUNT(*) FROM task_events WHERE kind='queue.workflow_follow_blocked'").Scan(&blocked); err != nil || blocked != 0 {
		t.Fatalf("checked secrets before binding: %d blocked events, %v", blocked, err)
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	var calls atomic.Int32
	core := moduleapitest.NewClient(t, moduleapi.Config{Environment: func(ctx context.Context, agent string) (string, []string, error) {
		probe, release := context.WithTimeout(ctx, time.Second)
		defer release()
		if err := c.st.DB.PingContext(probe); err != nil {
			t.Errorf("startup tag lookup held writer: %v", err)
		}
		if calls.Add(1) == 1 {
			defer close(stopped)
			cancel()
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				t.Error("startup cancellation did not reach core")
			}
			return "", nil, ctx.Err()
		}
		return "", []string{"REMOTE=present"}, nil
	}}, moduleapitest.TasksIdentity())
	t.Chdir(workdir)
	tk.runtime.Bind(startup, ctx, core)
	tk.module.StopWorkflowImages()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("startup did not consult authenticated environment")
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Revision != 1 {
		t.Fatalf("canceled binding = %+v, %v", got, err)
	}

	t.Chdir(host)
	tk, err = buildTasks(ctx, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(workdir)
	tk.runtime.Bind(ctx, ctx, core)
	defer tk.module.StopWorkflowImages()
	if calls.Load() != 2 {
		t.Error("restart did not retry authenticated lookup")
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Digest != second.Digest || got.Revision != 2 {
		t.Fatalf("recovered binding = %+v, %v", got, err)
	}
}

func TestOperatorLogin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, login, principal string }{
		{" shared ", "shared", "user:shared"},
		{" user:shared ", "shared", "user:shared"},
		{"user:user:shared", "user:shared", "user:user:shared"},
		{"", "", "user:"},
	} {
		login, principal := operatorLogin(tc.input)
		if login != tc.login || principal != tc.principal {
			t.Errorf("operatorLogin(%q) = %q, %q, want %q, %q", tc.input, login, principal, tc.login, tc.principal)
		}
	}
}
