package tasksmodule

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	coregroups "github.com/alekzonder/tariboy/internal/groups"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/mail/storedir"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func runtimeTestConfig(t *testing.T, st *store.Store) RuntimeConfig {
	t.Helper()
	return RuntimeConfig{
		DB: st.DB, Read: st.Reader(),
		BaseDir: t.TempDir(), WorkflowsDir: t.TempDir(),
		Version: "test", CustomerLogin: tasks.DefaultCustomerLogin, LegacyPrincipal: "user:legacy",
		Log:               slog.New(slog.DiscardHandler),
		PendingPrincipals: func(int64) (map[string]bool, error) { return nil, nil },
	}
}

func openTestRuntime(t *testing.T, cfg RuntimeConfig) *Runtime {
	t.Helper()
	r, err := NewRuntime(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	m := r.OpenModule(t.Context())
	t.Cleanup(m.StopWorkflowImages)
	return r
}

func unreachableRuntimeClient(t *testing.T) *modkit.Client {
	return modkit.NewClient(filepath.Join(testutil.ShortDir(t), "core.sock"), "token")
}

// Sequential because a relative path must not write under the working directory.
func TestRuntimeRejectsInvalidRootsBeforeMigration(t *testing.T) {
	workdir, ambient := t.TempDir(), t.TempDir()
	t.Chdir(workdir)
	t.Setenv("TARIBOY_BASE_DIR", ambient)
	cfg := runtimeTestConfig(t, storetest.Open(t))
	changes := func() int {
		var n int
		if err := cfg.DB.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tc := range []struct{ base, workflows string }{
		{"", cfg.WorkflowsDir}, {"relative", cfg.WorkflowsDir},
		{cfg.BaseDir, ""}, {cfg.BaseDir, "relative"},
	} {
		bad := cfg
		bad.BaseDir, bad.WorkflowsDir = tc.base, tc.workflows
		before := changes()
		if r, err := NewRuntime(t.Context(), bad); err == nil || r != nil {
			t.Errorf("accepted invalid roots %+v", tc)
		}
		if n := changes() - before; n != 0 {
			t.Errorf("invalid roots %+v caused %d database writes", tc, n)
		}
	}
	for _, root := range []string{workdir, ambient, cfg.BaseDir, cfg.WorkflowsDir} {
		if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
			t.Errorf("unexpected files under %q: %v, %v", root, files, err)
		}
	}
}

// Sequential because neither the module's cwd nor its environment selects data.
func TestRuntimeDataRoots(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	cfg := runtimeTestConfig(t, st)
	base, images := cfg.BaseDir, cfg.WorkflowsDir
	cfg.BaseDir = filepath.Join(t.TempDir(), "selected")
	cfg.WorkflowsDir = filepath.Join(t.TempDir(), "published")
	if err := os.Symlink(base, cfg.BaseDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(images, cfg.WorkflowsDir); err != nil {
		t.Fatal(err)
	}
	workdir, ambient := t.TempDir(), t.TempDir()
	t.Chdir(workdir)
	t.Setenv("TARIBOY_BASE_DIR", ambient)
	r := openTestRuntime(t, cfg)
	r.Bind(ctx, ctx, unreachableRuntimeClient(t))
	dir := t.TempDir()
	writeFlow(t, dir, flowSource)
	src, err := parseWorkflowSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := r.module.cfg.WorkflowImages
	m, _, err := registry.PublishChecked(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := registry.ContentDir(m.Name, m.Digest)
	t.Cleanup(func() { os.Chmod(path, 0700) })
	if path != filepath.Join(cfg.WorkflowsDir, m.Name, "refs", m.Digest) {
		t.Fatalf("unexpected workflow path %q", path)
	}
	handler := r.module.Handler()
	archive := workflowExport(handler, "latest")
	if archive.Code != 200 {
		t.Fatal(archive.Code, archive.Body)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest("POST", "/api/workflow-image-imports", archive.Body))
	if res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	if entries, err := os.ReadDir(filepath.Join(base, "workflow-image-imports")); err != nil || len(entries) != 0 {
		t.Fatal("import staging", entries, err)
	}
	seedTask(t, r.goalStore, "T-1", "", "P1", "done", store.FormatTime(goalNow))
	execGoalSQL(t, r.goalStore, "UPDATE tasks SET completed_at=created_at WHERE task_key='T-1'")
	taskDir := filepath.Join(base, "tasks", "T-1")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		t.Fatal(err)
	}
	if removed, err := r.service.CleanupExpired(ctx, goalNow.Add(time.Hour)); err != nil || removed["tasks"] != 1 {
		t.Fatal(removed, err)
	}
	if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
		t.Fatalf("task directory after cleanup: %v", err)
	}
	// With the image still available, losing the data root must prevent export.
	if err := os.Remove(cfg.BaseDir); err != nil {
		t.Fatal(err)
	}
	if out := workflowExport(handler, "latest"); out.Code != 500 || !strings.Contains(out.Body.String(), "cannot stage export") {
		t.Fatal("export did not stage under the selected base")
	}
	for _, root := range []string{workdir, ambient} {
		if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
			t.Errorf("unexpected files under %q: %v, %v", root, files, err)
		}
	}
}

func TestRuntimeGlobalEnvUsesAdminRequest(t *testing.T) {
	t.Parallel()
	r := openTestRuntime(t, runtimeTestConfig(t, storetest.Open(t)))
	request, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	core := moduleapitest.NewClient(t, moduleapi.Config{Environment: func(ctx context.Context, agent string) (string, []string, error) {
		defer close(stopped)
		if agent != "" {
			t.Error("queue admin asked for an agent environment")
		}
		if err := r.cfg.DB.PingContext(ctx); err != nil {
			t.Errorf("admin lookup held writer: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Error("shell lookup ignored request cancellation")
		}
		return "", nil, ctx.Err()
	}}, moduleapitest.TasksIdentity())
	r.Bind(t.Context(), t.Context(), core)
	err := r.service.RemoveQueueSecret(request, tasks.CustomerActor(r.cfg.CustomerLogin), "TASK", "TOKEN")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("remove secret = %v, want cancellation", err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reach core")
	}
}

func TestRuntimeEnvironmentRequiresPermission(t *testing.T) {
	t.Parallel()
	r := openTestRuntime(t, runtimeTestConfig(t, storetest.Open(t)))
	id := moduleapitest.TasksIdentity()
	id.Permissions = slices.DeleteFunc(id.Permissions, func(p string) bool { return p == modproto.PermRuntimeEnvironment })
	core := moduleapitest.NewClient(t, moduleapi.Config{Environment: func(context.Context, string) (string, []string, error) {
		t.Error("denied token reached environment provider")
		return "", nil, nil
	}}, id)
	ctx := t.Context()
	r.Bind(ctx, ctx, core)
	actor := tasks.CustomerActor(r.cfg.CustomerLogin)
	if err := r.service.SetQueueSecret(ctx, actor, "TASK", "TOKEN", "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := r.service.RemoveQueueSecret(ctx, actor, "TASK", "TOKEN"); err == nil {
		t.Error("removed secret without permission to check the global environment")
	}
	if keys, err := r.service.ListQueueSecretKeys(ctx, actor, "TASK"); err != nil || !slices.Equal(keys, []string{"TOKEN"}) {
		t.Errorf("secret changed after denied request: %v", err)
	}
}

func TestRuntimeBuildAndBind(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	cfg := runtimeTestConfig(t, st)
	checked := false
	cfg.PendingPrincipals = func(cursor int64) (map[string]bool, error) {
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		conn, err := st.DB.Conn(bounded)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		checked = true
		return nil, nil
	}
	drains := 0
	cfg.Hooks.BeforeDrain = func(context.Context) error { drains++; return modkit.ErrCoreNotReady }
	r, err := NewRuntime(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if checked {
		t.Fatal("checked waits before binding the core")
	}
	if _, err := r.service.GetQueue(ctx, tasks.CustomerActor(cfg.CustomerLogin), "TASK"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.mailroom.get(); !errors.Is(err, modkit.ErrCoreNotReady) || r.module != nil {
		t.Fatalf("before OpenModule: module %p, core error %v", r.module, err)
	}
	m := r.OpenModule(ctx)
	t.Cleanup(m.StopWorkflowImages)
	p, g := m.cfg.Prepare, m.cfg.GoalSet
	if m != r.module || m.cfg.Control != r.service || p.Tasks != r.service || g.Tasks != r.service {
		t.Fatal("module and hooks must share the runtime's service")
	}
	if r.hub == nil || m.cfg.Events != r.hub {
		t.Fatal("module and workers must share the runtime's event hub")
	}
	if p.Goals != r.goalStore || g.Goals != r.goalStore || r.goal.store != r.goalStore || r.goalProjection.Store != r.goalStore {
		t.Fatal("Goal handlers and workers must share the runtime's store")
	}
	if m.cfg.WorkflowImages == nil || p.Workflow != m.cfg.WorkflowImages {
		t.Fatal("preparer and module must share workflow images")
	}
	if adopted := r.customerEvents.Adopted(); r.publisher.adopted != adopted || r.goal.adopted != adopted {
		t.Fatal("publisher and Goal must share the customer adoption barrier")
	}
	if r.customerEvents.Core != nil || r.iterationEvents.Core != nil || m.workflowCore != nil || g.Agents != nil || g.Focus != nil {
		t.Fatal("client already bound")
	}
	mailSvc := mail.New(st, time.Now, storedir.New(st, cfg.CustomerLogin))
	core := moduleapitest.NewCore(t, st, mailSvc, moduleapitest.TasksIdentity()).(*modkit.Client)
	r.Bind(ctx, ctx, core)
	if !checked {
		t.Fatal("pending principals were not checked at binding")
	}
	if got, err := r.mailroom.get(); err != nil || got != core ||
		r.customerEvents.Core != core || r.iterationEvents.Core != core ||
		g.Agents != core || g.Focus == nil || m.workflowCore != core {
		t.Fatal("core client was not shared")
	}
	if err := p.Drain(ctx); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Fatalf("preparation drain: %v", err)
	}
	if err := r.goalProjection.SyncAll(ctx); !errors.Is(err, modkit.ErrCoreNotReady) || drains != 2 {
		t.Fatalf("projection sync: %v, drains: %d", err, drains)
	}
}

func TestRuntimeAuthenticatedRegistry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	local := storetest.Open(t)
	if err := agent.NewStore(local).Create(agent.Agent{Name: "local", Group: "team"}); err != nil {
		t.Fatal(err)
	}
	r := openTestRuntime(t, runtimeTestConfig(t, local))
	remote := storetest.Open(t)
	agents := agent.NewStore(remote)
	if err := agents.Create(agent.Agent{Name: "worker", Group: "team"}); err != nil {
		t.Fatal(err)
	}
	gs := coregroups.NewStore(remote, time.Now)
	if err := gs.Upsert(coregroups.Group{Name: "vacant"}); err != nil {
		t.Fatal(err)
	}
	tokens := plugins.NewTokenRegistry(nil)
	token, err := tokens.Mint(moduleapitest.TasksIdentity())
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(moduleapi.Config{Tokens: tokens, Agents: moduleapi.NewStoreReader(agents, gs)})
	defer api.StopOperations()
	core := moduleapitest.Serve(t, api, token)
	r.Bind(ctx, ctx, core)
	customer := tasks.CustomerActor(tasks.DefaultCustomerLogin)
	info, err := r.service.Principals(ctx, customer)
	if err != nil || !slices.Equal(info.Agents, []string{"worker"}) || !slices.Equal(info.Groups, []string{"team", "vacant"}) {
		t.Errorf("principals = %+v, %v; want only the authenticated registry", info, err)
	}
	task, err := r.service.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "TASK", Title: "group task", Group: "team"})
	if err != nil {
		t.Fatal(err)
	}
	worker := tasks.AgentActor("worker")
	if detail, err := r.service.GetTask(ctx, worker, task.Key); err != nil || detail.Task.Access != "write" {
		t.Errorf("group member access = %q, %v; want write", detail.Task.Access, err)
	}
	if _, err := r.service.GetTask(ctx, tasks.AgentActor("local"), task.Key); tasks.ErrorCode(err) != "not_found" {
		t.Errorf("local-only member access = %v; want not_found", err)
	}
	tokens.Revoke(token)
	if _, err := r.service.Principals(ctx, customer); err == nil {
		t.Error("registry still available after token revocation")
	}
}

type unboundReaderLog chan struct{}

func (l unboundReaderLog) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("iteration events not followed: the tasks module did not start")) {
		l <- struct{}{}
	}
	return len(b), nil
}

func cancelRuntimeWorkers(t *testing.T, r *Runtime, ready <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	r.StartWorkers(ctx, wg.Go)
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Error("workers did not reach the expected startup point")
	}
	cancel()
	waitRuntimeWorkers(t, r, &wg)
}

func waitRuntimeWorkers(t *testing.T, r *Runtime, wg *sync.WaitGroup) {
	t.Helper()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("workers did not stop after cancellation")
		// Release a stuck Goal completion before tearing down the store.
		r.customerEvents.closeAdopted()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("workers still running after releasing adoption")
		}
	}
}

func TestRuntimeWorkersUnbound(t *testing.T) {
	t.Parallel()
	cfg := runtimeTestConfig(t, storetest.Open(t))
	diagnostic := make(unboundReaderLog, 1)
	cfg.Log = slog.New(slog.NewTextHandler(diagnostic, nil))
	cancelRuntimeWorkers(t, openTestRuntime(t, cfg), diagnostic)
}

func TestRuntimeWorkersCancelDuringAdoption(t *testing.T) {
	t.Parallel()
	cfg := runtimeTestConfig(t, storetest.Open(t))
	var stops atomic.Int32
	cfg.StopReason = func() string {
		stops.Add(1)
		return modproto.StopReasonHandoff
	}
	held := make(chan struct{})
	started := make(chan string, 2)
	cfg.Hooks.BeforeCustomerEvents = func(ctx context.Context) { close(held); <-ctx.Done() }
	cfg.Hooks.BeforeTaskWorker = func(name string) { started <- name }
	r := openTestRuntime(t, cfg)
	r.Bind(t.Context(), t.Context(), unreachableRuntimeClient(t))
	cancelRuntimeWorkers(t, r, held)
	if stops.Load() != 1 {
		t.Fatalf("stop reason read %d times", stops.Load())
	}
	if r.QueueAddressesSynced() != r.publisher.QueueAddressesSynced() {
		t.Fatal("lost the publisher's registration channel")
	}
	select {
	case name := <-started:
		t.Fatalf("%s started before adoption", name)
	case <-r.QueueAddressesSynced():
		t.Fatal("registered before adoption")
	default:
	}
}

func TestRuntimeWorkflowShutdown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason string
		want   workflowStop
	}{
		{"", workflowShutdown},
		{"unknown", workflowShutdown},
		{modproto.StopReasonStop, workflowShutdown},
		{modproto.StopReasonDisable, workflowShutdown},
		{modproto.StopReasonHandoff, workflowHandoff},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			cfg := RuntimeConfig{}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.reason != "" {
				cfg.StopReason = func() string {
					if parent.Err() == nil {
						t.Error("stop reason read before shutdown")
					}
					return tc.reason
				}
			}
			ctx := cfg.workflowContext(parent)
			child, release := context.WithCancel(ctx)
			defer release()
			cancel()
			select {
			case <-child.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("launch did not see shutdown")
			}
			// A supervisor started after shutdown must already be cancelled.
			for _, c := range []context.Context{ctx, child, cfg.workflowContext(parent)} {
				if got := context.Cause(c); got != tc.want {
					t.Fatalf("cause = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func boundWorkerRuntime(t *testing.T, st *store.Store, cfg RuntimeConfig) *Runtime {
	t.Helper()
	if err := agent.NewStore(st).Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	r := openTestRuntime(t, cfg)
	mailSvc := mail.New(st, time.Now, storedir.New(st, cfg.CustomerLogin))
	r.Bind(t.Context(), t.Context(), moduleapitest.NewCore(t, st, mailSvc, moduleapitest.TasksIdentity()).(*modkit.Client))
	return r
}

func disableWorkerGoal(t *testing.T, st *store.Store, r *Runtime) <-chan struct{} {
	t.Helper()
	agents := agent.NewStore(st)
	a, err := agents.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	a.GoalEnabled = false
	if err := agents.Update(a); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	prepare := r.iterationEvents.Prepare
	r.iterationEvents.Prepare = func(ctx context.Context, e modproto.Event, generation uint64) (func() error, error) {
		complete, err := prepare(ctx, e, generation)
		if err != nil || e.Type != modproto.EventAgentConfigChanged {
			return complete, err
		}
		return func() error {
			close(entered)
			return complete()
		}, nil
	}
	return entered
}

func TestRuntimePreparationDrainBeforeWorkers(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	r := boundWorkerRuntime(t, st, runtimeTestConfig(t, st))
	entered := disableWorkerGoal(t, st, r)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	drain := r.module.cfg.Prepare.Drain
	done := make(chan error, 1)
	go func() { done <- drain(ctx) }()
	failDrain := func(reason string) {
		t.Helper()
		r.customerEvents.closeAdopted()
		select {
		case err := <-done:
			t.Fatalf("%s: %v", reason, err)
		case <-time.After(3 * time.Second):
			t.Fatalf("%s and did not stop after adoption", reason)
		}
	}
	select {
	case <-entered:
		failDrain("early drain entered the application lock and waited for adoption")
	case <-time.After(5 * time.Second):
		failDrain("early drain timed out")
	case err := <-done:
		if !errors.Is(err, modkit.ErrCoreNotReady) {
			r.customerEvents.closeAdopted()
			t.Fatalf("early drain = %v, want core not ready", err)
		}
	}
	if cursor, err := r.service.EventCursor(iterationCursor); err != nil || cursor != 0 {
		t.Fatalf("early cursor = %d, %v", cursor, err)
	}

	var wg sync.WaitGroup
	r.StartWorkers(ctx, wg.Go)
	defer func() {
		cancel()
		waitRuntimeWorkers(t, r, &wg)
	}()
	if err := drain(ctx); err != nil {
		t.Fatal(err)
	}
	if cursor, err := r.service.EventCursor(iterationCursor); err != nil || cursor == 0 {
		t.Fatalf("cursor after adoption = %d, %v", cursor, err)
	}
}

func TestRuntimeWorkersCancelProjectionDrainBeforeIterationRun(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	cfg := runtimeTestConfig(t, st)
	cfg.Hooks.BeforeIterationEvents = func(ctx context.Context) { <-ctx.Done() }
	cfg.Hooks.BeforeCustomerEvents = cfg.Hooks.BeforeIterationEvents
	r := boundWorkerRuntime(t, st, cfg)
	// Only the projection drain can reach this completion before cancellation.
	waiting := disableWorkerGoal(t, st, r)
	cancelRuntimeWorkers(t, r, waiting)
	if cursor, err := r.service.EventCursor(iterationCursor); err != nil || cursor != 0 {
		t.Fatalf("iteration cursor = %d, %v; want pending config event", cursor, err)
	}
}

func TestPreparedIterationWakesWorkflowDispatcherAfterGoal(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	r := boundWorkerRuntime(t, st, runtimeTestConfig(t, st))
	r.customerEvents.closeAdopted()
	// Ignore a wake from seeding the default queue.
	select {
	case <-r.dispatch.C():
	default:
	}
	commits := &goalProjectionLog{}
	r.goalStore.SetProjectionSink(commits)
	observed := false
	r.cfg.Hooks.BeforeIterationCompleted = func(agent, iteration string) {
		observed = true
		if agent != "worker" || iteration != "it-1" || !slices.Equal(commits.agents, []string{"worker"}) {
			t.Fatalf("completion for %s/%s after Goal commits %v", agent, iteration, commits.agents)
		}
		select {
		case <-r.dispatch.C():
			t.Fatal("dispatcher already woken before completion")
		default:
		}
	}
	event := modproto.Event{Type: modproto.EventIterationFinished, Agent: "worker", Data: map[string]any{"iteration": "it-1"}}
	complete, err := r.iterationEvents.Prepare(t.Context(), event, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := complete(); err != nil {
		t.Fatal(err)
	}
	if !observed {
		t.Fatal("missing iteration completion")
	}
	select {
	case <-r.dispatch.C():
	default:
		t.Fatal("completion did not wake dispatcher")
	}
}

// When a drain cannot reach the core, preparation continues and logs the
// failure at Debug. The reader runs over the real task service.
func TestAPreparationWhoseDrainCannotReachTheCoreGoesOn(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if _, err := st.DB.Exec(`INSERT INTO agents(name, image_ref, image_digest, enabled, goal_enabled) VALUES ('worker', 'basic:latest', 'sha', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := runtimeTestConfig(t, st)
	cfg.Log = log
	r := openTestRuntime(t, cfg)
	r.Bind(t.Context(), t.Context(), unreachableRuntimeClient(t))
	r.iterationEvents.setLifetime(t.Context())
	p := r.module.cfg.Prepare
	resp, err := p.Prepare(context.Background(), modproto.IterationPrepareRequest{Agent: "worker", Iteration: "worker-1",
		At: time.Now().UTC(), LettersKnown: true,
		AgentConfig: modproto.AgentView{Name: "worker", Enabled: true, Image: "basic:latest", GoalEnabled: true}})
	if err != nil || resp.Focus.Mode == "" {
		t.Fatalf("prepare = %+v, %v; want an answer", resp, err)
	}
	if !strings.Contains(logs.String(), `level=DEBUG msg="drain iteration events"`) || strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("logs = %s; want the failed drain at Debug", logs.String())
	}
}

// Step 5 proof, without a daemon process: A is selected and its projection
// write fails; Goal is disabled (revision rises, core key clears) and the
// stale revision-0 write is rejected; B becomes the best task and Goal is
// re-enabled. The held projection retry captures the new revision before
// its drain, the drain applies disable (clear A, no send) before enable
// (reset, select B from current tasks, send B), and the worker then
// projects B with its delivery timestamp. No old key is resurrected.
func TestGoalConfigDisableFailureReenableProjectsNewGoal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	agents := agent.NewStore(st)
	if err := agents.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Seed the numeric fixture keys after startup migrates legacy keys.
	r := openTestRuntime(t, runtimeTestConfig(t, st))
	ts := store.FormatTime(now)
	for _, q := range []string{
		`INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('T','Tasks','` + ts + `','` + ts + `')`,
		`INSERT INTO tasks(task_key,queue_prefix,priority,title,status,author,customer,assignee,created_at,updated_at)
			VALUES ('T-1','T','P1','a','open','user:customer','user:customer','agent:worker','2026-12-01T00:00:00Z','` + ts + `')`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mailSvc := mail.New(st, clock, storedir.New(st, "customer"))
	core := moduleapitest.NewCore(t, st, mailSvc, moduleapitest.TasksIdentity())
	r.Bind(ctx, ctx, core.(*modkit.Client))
	r.iterationEvents.setLifetime(ctx)
	r.customerEvents.closeAdopted()
	rec := r.goal
	rec.clock = clock
	worker := r.goalProjection
	var failNext atomic.Bool
	failNext.Store(true)
	var projMu sync.Mutex
	var projReqs []modproto.AgentFieldProjectionRequest
	worker.Project = func(ctx context.Context, name, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
		projMu.Lock()
		projReqs = append(projReqs, req)
		projMu.Unlock()
		if failNext.Swap(false) {
			return modproto.AgentView{}, errors.New("injected projection failure")
		}
		return core.ProjectAgentField(ctx, name, field, req)
	}
	// A selected and delivered; its projection write fails.
	if err := rec.Reconcile(ctx, "worker", ""); err != nil {
		t.Fatal(err)
	}
	if err := worker.Sync(ctx, "worker"); err == nil {
		t.Fatal("the first projection Sync succeeded; want the injected failure")
	}
	if got, _ := agents.Get("worker"); got.CurrentGoalTaskKey != "" || got.GoalConfigRevision != 0 {
		t.Fatalf("core projection after the failed write = %+v; want empty at revision 0", got)
	}
	// The iteration end closes A's Goal letter, as it does in the loop, and
	// time passes the delivery cooldown, so B can be delivered after the
	// re-enable.
	if n, err := core.CloseMail(ctx, modproto.MailCloseRequest{Kinds: []string{KindGoal},
		To: "agent:worker", CreatedBefore: now.Format(time.RFC3339Nano), Note: "test-iteration-end"}); err != nil || n != 1 {
		t.Fatalf("closed A letter = %d, %v; want 1", n, err)
	}
	now = now.Add(2 * time.Minute)

	// Disable: revision 1, event written, core key already clear. The stale
	// revision-0 write is rejected.
	a, err := agents.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	a.GoalEnabled = false
	if err := agents.Update(a); err != nil {
		t.Fatal(err)
	}
	if _, err := core.ProjectAgentField(ctx, "worker", modproto.AgentFieldCurrentGoalTaskKey, modproto.AgentFieldProjectionRequest{
		Value: "T-1", LastDeliveryAt: store.FormatTime(now), GoalConfigRevision: 0}); err == nil ||
		!strings.Contains(err.Error(), "projection_conflict") {
		t.Fatalf("stale write after disable = %v; want projection_conflict", err)
	}
	if got, _ := agents.Get("worker"); got.CurrentGoalTaskKey != "" {
		t.Fatalf("core key after the stale write = %q; want empty", got.CurrentGoalTaskKey)
	}

	// B becomes the best task; re-enable (revision 2). The held retry runs
	// only now: its drain applies disable before enable.
	if _, err := st.DB.Exec(`INSERT INTO tasks(task_key,queue_prefix,priority,title,status,author,customer,assignee,created_at,updated_at)
		VALUES ('T-2','T','P0','b','open','user:customer','user:customer','agent:worker','2026-12-02T00:00:00Z','` + ts + `')`); err != nil {
		t.Fatal(err)
	}
	a, _ = agents.Get("worker")
	a.GoalEnabled = true
	if err := agents.Update(a); err != nil {
		t.Fatal(err)
	}
	if err := worker.Sync(ctx, "worker"); err != nil {
		t.Fatalf("retry Sync after re-enable = %v", err)
	}

	got, err := agents.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentGoalTaskKey != "T-2" || got.LastGoalDeliveryAt != store.FormatTime(now) || got.GoalConfigRevision != 2 {
		t.Fatalf("projected agent = %+v; want T-2 delivered at %s revision 2", got, store.FormatTime(now))
	}
	var ownedKey, ownedDelivery string
	if err := st.DB.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent='worker'`).
		Scan(&ownedKey, &ownedDelivery); err != nil {
		t.Fatal(err)
	}
	if ownedKey != "T-2" || ownedDelivery != store.FormatTime(now) {
		t.Fatalf("owned Goal = (%q,%q); want T-2 with its delivery", ownedKey, ownedDelivery)
	}
	projMu.Lock()
	reqs := slices.Clone(projReqs)
	projMu.Unlock()
	if len(reqs) != 2 || reqs[0].Value != "T-1" || reqs[0].GoalConfigRevision != 0 ||
		reqs[1].Value != "T-2" || reqs[1].GoalConfigRevision != 2 || reqs[1].LastDeliveryAt != store.FormatTime(now) {
		t.Fatalf("projection requests = %+v; want the failed T-1@0 then T-2@2 with delivery", reqs)
	}
	// Letters newest first: B was sent by the enable completion, A before
	// the disable -- nothing for A after it, no resurrection.
	letters, _, err := mailSvc.List(mail.BoxAll, "agent:worker", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(letters) != 2 || letters[0].Data["task_key"] != "T-2" || letters[1].Data["task_key"] != "T-1" {
		t.Fatalf("Goal letters = %+v; want [T-2 T-1]", letters)
	}
	var last int64
	var seqs string
	if err := st.DB.QueryRow(`SELECT max(seq), group_concat(replace(data, ' ', '')) FROM module_events
		WHERE type = ? AND agent = 'worker' ORDER BY seq`, modproto.EventAgentConfigChanged).Scan(&last, &seqs); err != nil {
		t.Fatal(err)
	}
	if cursor, err := r.service.EventCursor(iterationCursor); err != nil || cursor != last {
		t.Fatalf("iteration cursor = %d, %v; want %d after re-enable", cursor, err, last)
	}
	if !strings.Contains(seqs, `"enabled":false`) || !strings.Contains(seqs, `"goal_config_revision":1`) ||
		!strings.Contains(seqs, `"enabled":true`) || !strings.Contains(seqs, `"goal_config_revision":2`) ||
		strings.Contains(seqs, "task_key") {
		t.Fatalf("config events = %s; want disable@1 then enable@2, no task key", seqs)
	}
}

// Both modes must use the authenticated profile, even when the Tasks host
// has different files. The script signals success only through its exit code.
func TestRuntimeAuthenticatedWorkflowScripts(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	r := openTestRuntime(t, runtimeTestConfig(t, st))
	agents := agent.NewStore(st)
	if err := agents.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.cfg.BaseDir, "global-agent-shell.sh"), []byte("exit 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	core := moduleapitest.NewClient(t, moduleapi.Config{
		Agents: moduleapi.NewStoreReader(agents, coregroups.NewStore(st, time.Now)),
		Events: modevents.New(st),
		Environment: func(ctx context.Context, name string) (string, []string, error) {
			probe, release := context.WithTimeout(ctx, time.Second)
			defer release()
			if err := st.DB.PingContext(probe); err != nil {
				t.Errorf("script lookup held writer: %v", err)
			}
			if name == "" {
				return "", []string{"PROFILE=global", "SHARED=baseline"}, nil
			}
			if name != "worker" {
				t.Error("wrong agent requested")
			}
			return workdir, []string{"PROFILE=holder", "SHARED=agent", "EXPECTED=" + workdir}, nil
		},
	}, moduleapitest.TasksIdentity())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.Bind(ctx, ctx, core)
	dir := t.TempDir()
	writeFlow(t, dir, `schema_version: 1
name: checks
workflow_version: 1.0.0
requires_secrets: [PROFILE]
env: {SHARED: image}
initial_status: work
statuses:
  - id: work
    owner: {pool: writers}
    transitions:
      - on: done
        to: finished
        checks:
          - {script: ./holder, run_as: agent}
          - {script: ./global, run_as: queue}
  - {id: finished, terminal: true}
`)
	script := `#!/bin/sh
set -eu
[ -z "${TARIBOY_TOOLS_SOCKET+x}${TARIBOY_DAEMON_SOCKET+x}${TARIBOY_PLUGIN_SOCKET+x}${TARIBOY_PLUGIN_TOKEN+x}" ]
[ "$SHARED" = queue ]
[ "${0##*/}" = "$PROFILE" ]
case "$PROFILE" in
  holder) [ . -ef "$EXPECTED" ] ;;
  global) [ . -ef "$TARIBOY_TASK_DIR" ] ;;
  *) exit 1 ;;
esac
`
	for _, name := range []string{"holder", "global"} {
		if err := testutil.WriteExecutable(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	src, err := parseWorkflowSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	images := r.module.cfg.WorkflowImages
	m, _, err := images.PublishChecked(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(images.ContentDir(m.Name, m.Digest), 0700) })
	user := tasks.CustomerActor(r.cfg.CustomerLogin)
	svc := r.service
	if _, err := svc.RebindAgentPool(ctx, user, "TASK", "writers", []string{"worker"}, 0, "pool"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetQueueSecret(ctx, user, "TASK", "SHARED", "queue"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetQueueWorkflow(ctx, user, "TASK", "checks", 0); err != nil {
		t.Fatal(err)
	}
	if keys, err := svc.QueueSecretsInGlobalEnv(ctx, user, "TASK"); err != nil || !slices.Equal(keys, []string{"PROFILE"}) {
		t.Fatalf("global secret names did not match profile: %v", err)
	}
	task, err := svc.CreateTask(ctx, user, tasks.CreateTaskInput{Queue: "TASK", Title: "Check"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Advance(ctx, tasks.AgentActor("worker"), task.Key, tasks.AdvanceInput{Outcome: "done"}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	r.StartWorkers(ctx, wg.Go)
	defer func() {
		cancel()
		waitRuntimeWorkers(t, r, &wg)
	}()
	if !testutil.WaitFor(10*time.Second, func() bool {
		var n int
		return st.DB.QueryRowContext(ctx, "SELECT COUNT(DISTINCT run_as) FROM task_script_runs WHERE verdict='pass'").Scan(&n) == nil && n == 2
	}) {
		t.Fatal("both script modes must pass using the authenticated environment")
	}
}
