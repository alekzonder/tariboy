package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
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
			tk, err := buildTasks(proc, c)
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

func TestBuildTasksSeedsBareImage(t *testing.T) {
	t.Parallel()
	proc, c, _ := phaseCore(t, phaseOptions(t))
	tk, err := buildTasks(proc, c)
	if err != nil {
		t.Fatal(err)
	}
	if !tk.images.Exists(image.BareRef) {
		t.Fatal("bare image not seeded")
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
	withStore(t, paths.New(o.BaseDir).DB(), func(st *store.Store) {
		if err := st.ConfigSet(customerLoginKey, " user:shared "); err != nil {
			t.Fatal(err)
		}
	})
	proc, c, _ := phaseCore(t, o)
	tk, err := buildTasks(proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(context.Background(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	if c.customerLogin != "shared" {
		t.Errorf("boot login = %q, want shared", c.customerLogin)
	}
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
	tk, err := buildTasks(proc, c)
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
	tk, err := buildTasks(proc, c)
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
	startWorkers(context.Background(), o, proc, c, px, mg, &stack)
	<-started
	stack.run(proc.log, nil)
	if !finished {
		t.Fatal("workers step returned before the scheduler finished")
	}
}

func TestBuildTasksRejectsEmptyBase(t *testing.T) {
	// Sequential so any unintended writes land in a temporary directory.
	t.Chdir(t.TempDir())
	proc, c, _ := phaseCore(t, phaseOptions(t))
	proc.paths.Base = ""
	if _, err := buildTasks(proc, c); err == nil {
		t.Fatal("empty base selected the working directory")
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

func TestCursorUsageGroupSnapshot(t *testing.T) {
	t.Parallel()
	o := phaseOptions(t)
	proc, c, _ := phaseCore(t, o)
	px, err := buildProxy(t.Context(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.agents.Create(agent.Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	a, err := c.agents.ModuleAgent("alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := agentdir.New(proc.paths.AgentsDir(), "alice").EnsureIteration("alice-1"); err != nil {
		t.Fatal(err)
	}
	record := recordCursorUsage(t.Context(), proc, c, px)
	px.aiStore.GroupServices = testutil.GroupSnapshot(groupproto.Group{Name: "team", Members: []groupproto.Member{{Name: "alice", Incarnation: a.ModuleView().Incarnation}}})
	record("alice", "alice-1", "i", "latest", "", loop.CursorResultUsage{InputTokens: 11})
	px.aiStore.GroupServices = groupproto.Services{}
	record("alice", "alice-1", "i", "latest", "", loop.CursorResultUsage{InputTokens: 12})
	if err := px.ingester.Flush(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := c.st.DB.QueryRow(`SELECT COUNT(*) FROM ai_requests WHERE
 (input_tokens=11 AND group_id='team' AND group_name='team') OR
 (input_tokens=12 AND group_id IS NULL AND group_name IS NULL)`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("native snapshots: count=%d err=%v", count, err)
	}
}
