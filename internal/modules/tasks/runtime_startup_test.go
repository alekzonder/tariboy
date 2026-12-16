package tasksmodule

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func privateStartupConfig(t *testing.T) RuntimeConfig {
	t.Helper()
	db := openTestDatabase(t, privateDatabaseDir(t))
	return RuntimeConfig{DB: db.writer, Read: db.reader, BaseDir: t.TempDir(), WorkflowsDir: t.TempDir(), CustomerLogin: tasks.DefaultCustomerLogin, Log: slog.New(slog.DiscardHandler)}
}

func TestTasksStartupDefaultQueue(t *testing.T) {
	t.Parallel()
	cfg := privateStartupConfig(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check := func(db *sql.DB, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM task_queues WHERE prefix='TASK'").Scan(&n); err != nil || n != want {
			t.Fatalf("default queues = %d, want %d, %v", n, want, err)
		}
	}
	svc := tasks.NewService(cfg.DB, cfg.CustomerLogin, time.Now)
	if err := svc.EnsureDefaultQueue(ctx); err == nil {
		t.Error("canceled startup seeded queue")
	}
	check(cfg.Read, 0)
	if err := svc.EnsureDefaultQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(cfg.Read, 1)
}

func seedStartupWaits(t *testing.T, r *Runtime, st *store.Store, principals []string) {
	t.Helper()
	ctx := t.Context()
	svc := r.service
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	customer := tasks.CustomerActor(r.cfg.CustomerLogin)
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
		if _, err := r.cfg.DB.Exec(`INSERT INTO task_waiting_for(task_id, expected_principal, requesting_principal,
			requesting_comment_id, requested_at) VALUES (?, ?, 'agent:asker', ?, '2026-11-03T09:00:00Z')`,
			task.ID, principal, comment.Comment.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTasksStartupOrphanCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		closed []string
	}{
		{"registered", []string{"agent:ghost", "agent:worker-.", "user:previous"}},
		{"empty", []string{"agent:worker", "agent:ghost", "agent:worker-.", "user:previous"}},
		{"agents unavailable", nil}, {"groups unavailable", nil}, {"incomplete groups", nil}, {"canceled", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := openTestRuntime(t, privateStartupConfig(t))
			st := storetest.Open(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			waits := []string{"agent:worker", "agent:ghost", "agent:worker-.", "user:customer", "user:previous"}
			seedStartupWaits(t, r, st, waits)
			var open int
			if err := r.cfg.Read.QueryRow("SELECT COUNT(*) FROM task_waiting_for WHERE resolved_at=''").Scan(&open); err != nil || open != len(waits) {
				t.Fatalf("before binding: %d open waits, %v", open, err)
			}
			agents := agent.NewStore(st)
			if tc.name != "empty" {
				if err := agents.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest"}); err != nil {
					t.Fatal(err)
				}
			}
			tokens := modulehost.NewTokenRegistry(nil)
			token, err := tokens.Mint(moduleapitest.TasksIdentity())
			if err != nil {
				t.Fatal(err)
			}
			cfg := moduleapi.Config{Tokens: tokens, Agents: moduleapi.NewStoreReader(agents)}
			if tc.name != "groups unavailable" {
				cfg.GroupServices = testutil.GroupSnapshot()
			}
			api := moduleapi.New(cfg)
			t.Cleanup(api.StopOperations)
			core := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case tc.name == "agents unavailable" && req.URL.Path == modproto.APIPrefix+"agents":
					w.WriteHeader(http.StatusServiceUnavailable)
				case tc.name == "incomplete groups" && req.URL.Path == modproto.APIPrefix+"groups":
					_, _ = w.Write([]byte(`{"ok":true,"result":null}`))
				default:
					api.ServeHTTP(w, req)
				}
			}), token)
			if tc.name == "canceled" {
				cancel()
			}
			r.Bind(ctx, t.Context(), core)
			if tc.name == "groups unavailable" {
				if _, err := r.service.Principals(ctx, tasks.CustomerActor(r.cfg.CustomerLogin)); err != nil {
					t.Errorf("principals without Groups: %v", err)
				}
			}
			for _, principal := range waits {
				var closed bool
				if err := r.cfg.Read.QueryRow("SELECT resolved_at<>'' FROM task_waiting_for WHERE expected_principal=?", principal).Scan(&closed); err != nil {
					t.Fatal(err)
				}
				if want := slices.Contains(tc.closed, principal); closed != want {
					t.Errorf("wait on %s closed=%v, want %v", principal, closed, want)
				}
			}
		})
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

func TestBuildTasksRecoversWorkflowImages(t *testing.T) {
	// Sequential to model the module working in a different directory.
	host, workdir := t.TempDir(), t.TempDir()
	t.Chdir(host)
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	ctx := t.Context()
	cfg := privateStartupConfig(t)
	if err := os.Symlink(cfg.BaseDir, "selected"); err != nil {
		t.Fatal(err)
	}
	cfg.BaseDir = filepath.Join(host, "selected")
	cfg.WorkflowsDir = filepath.Join(cfg.BaseDir, "workflows")
	svc := tasks.NewService(cfg.DB, cfg.CustomerLogin, time.Now)
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	disk := &workflowimage.Store{Dir: cfg.WorkflowsDir}
	images := svc.OpenWorkflowImages(ctx, disk.Dir)
	first, _, err := images.PublishChecked(ctx, phaseWorkflowSource(t, "1.0.0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(disk.ContentDir(first.Name, first.Digest), 0700) })
	customer := tasks.CustomerActor(cfg.CustomerLogin)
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
	r := openTestRuntime(t, cfg)
	reg := workflowimage.Registry{Store: disk, DB: cfg.DB}
	if got, err := reg.Get(second.Digest); err != nil || got.Digest != second.Digest {
		t.Fatalf("recovered row = %s, %v", got.Digest, err)
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Digest != first.Digest || got.Revision != 1 {
		t.Fatalf("followed tag before client binding: %+v, %v", got, err)
	}
	var blocked int
	if err := cfg.DB.QueryRow("SELECT COUNT(*) FROM task_events WHERE kind='queue.workflow_follow_blocked'").Scan(&blocked); err != nil || blocked != 0 {
		t.Fatalf("checked secrets before binding: %d blocked events, %v", blocked, err)
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	var calls atomic.Int32
	core := moduleapitest.NewClient(t, moduleapi.Config{Environment: func(ctx context.Context, agent string) (string, []string, error) {
		probe, release := context.WithTimeout(ctx, time.Second)
		defer release()
		if err := cfg.DB.PingContext(probe); err != nil {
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
	r.Bind(startup, ctx, core)
	r.module.StopWorkflowImages()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("startup did not consult authenticated environment")
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Revision != 1 {
		t.Fatalf("canceled binding = %+v, %v", got, err)
	}

	t.Chdir(host)
	r = openTestRuntime(t, cfg)
	t.Chdir(workdir)
	r.Bind(ctx, ctx, core)
	defer r.module.StopWorkflowImages()
	if calls.Load() != 2 {
		t.Error("restart did not retry authenticated lookup")
	}
	if got, err := svc.GetQueueWorkflow(ctx, customer, "TASK"); err != nil || got.Digest != second.Digest || got.Revision != 2 {
		t.Fatalf("recovered binding = %+v, %v", got, err)
	}
}

func TestTaskMutationSignalsGoalReconciler(t *testing.T) {
	t.Parallel()
	cfg := privateStartupConfig(t)
	service := tasks.NewService(cfg.DB, "customer", time.Now)
	actor := tasks.CustomerActor("customer")
	if _, err := service.CreateQueue(context.Background(), actor, tasks.CreateQueueInput{Prefix: "GOAL", Name: "Goals"}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	service.SetGoalSignal(func() { calls++ })

	if _, err := service.CreateTask(context.Background(), actor, tasks.CreateTaskInput{
		Queue: "GOAL", Title: "Wake worker", Assignee: "agent:worker",
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("goal signals = %d, want 1", calls)
	}
}
