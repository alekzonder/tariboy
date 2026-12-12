package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// workerStart is one beforeTaskWorker record: the worker name and the task
// customer it observed when it was allowed to start.
type workerStart struct {
	name     string
	customer string
}

// TestCustomerAdoptionBarrierOnRestart: the customer login is already
// persisted and its customer.renamed events are logged but unapplied (a
// daemon stopped after the core transaction, before the follower ran).
// While the follower is held, neither the publisher nor the Goal path
// starts or sends; after it is released, every task field is renamed
// before either worker starts, and both then deliver.
func TestCustomerAdoptionBarrierOnRestart(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := newEndBase(t)
	first := startEndDaemon(t, base, &endSpawner{}, Options{})
	first.worker(t, "worker") // creates and starts the agent, as a running daemon would
	first.stop()

	dbPath := paths.New(base).DB()
	var task tasks.Task
	var questionID string
	withStore(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		svc := tasks.NewService(st.DB, "olduser", time.Now)
		svc.SetAgentSource(storetest.AgentSource(st.Reader()))
		old := tasks.CustomerActor("olduser")
		if _, err := svc.CreateQueue(ctx, old, tasks.CreateQueueInput{Prefix: "ADOPT", Name: "Adopt"}); err != nil {
			t.Fatal(err)
		}
		var err error
		task, err = svc.CreateTask(ctx, old, tasks.CreateTaskInput{Queue: "ADOPT", Title: "Adopt me", Assignee: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AddComment(ctx, tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:olduser ?"}); err != nil {
			t.Fatal(err)
		}
		// A second task with no open wait on the customer: the Goal the
		// reconciler sends after adoption is for this one (the first task
		// waits on the customer, so it is no Goal candidate).
		if _, err := svc.CreateTask(ctx, old, tasks.CreateTaskInput{Queue: "ADOPT", Title: "Goal me", Assignee: "worker"}); err != nil {
			t.Fatal(err)
		}
		if err := st.DB.QueryRow(`SELECT notification_id FROM task_notification_outbox
			WHERE message_type = 'task.question' AND published_at = ''`).Scan(&questionID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`INSERT INTO mail(id, sender, recipient, created_at)
			VALUES ('m-adopt', 'user:olduser', 'agent:worker', '2026-12-01T00:00:00Z')`); err != nil {
			t.Fatal(err)
		}
		// Rewind to the state after the core transaction of a first run that
		// stopped before its follower started: no persisted login, no
		// customer cursor, no rename events; then resolve, which persists
		// the login, renames the mail and logs the events unapplied.
		for _, q := range []string{
			`DELETE FROM daemon_config WHERE key = 'customer_login'`,
			`DELETE FROM task_event_cursor WHERE name = 'customer'`,
			`DELETE FROM module_events WHERE type = 'customer.renamed'`,
		} {
			if _, err := st.DB.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		login, err := resolveCustomerLogin(st)
		if err != nil {
			t.Fatal(err)
		}
		if login != tasks.DefaultCustomerLogin {
			t.Fatalf("login = %q; want %q", login, tasks.DefaultCustomerLogin)
		}
	})

	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	var mu sync.Mutex
	var starts []workerStart
	customerNow := func() string {
		got := ""
		withStore(t, dbPath, func(st *store.Store) {
			_ = st.DB.QueryRow(`SELECT customer FROM tasks WHERE task_key = ?`, task.Key).Scan(&got)
		})
		return got
	}
	opts := Options{
		beforeCustomerEvents: func(ctx context.Context) {
			enterOnce.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
			}
		},
		beforeTaskWorker: func(name string) {
			mu.Lock()
			defer mu.Unlock()
			starts = append(starts, workerStart{name: name, customer: customerNow()})
		},
	}
	opts.BaseDir, opts.Listen, opts.LogLevel, opts.Spawner = base, "unix", "error", &endSpawner{db: dbPath}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, daemonTestOptions(opts)) }()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("daemon shutdown: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Error("daemon did not shut down")
			}
		})
	}
	t.Cleanup(stop)
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	sock := paths.New(base).Socket()
	waitAnswer(t, sock, "GET", "/api/daemon/status", 200, `"ok":true`)
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the customer follower never reached its hold")
	}
	// The workers are launched, but the barrier holds them: give them a
	// moment to attempt, then prove nothing started and nothing sent.
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	held := append([]workerStart(nil), starts...)
	mu.Unlock()
	if len(held) != 0 {
		t.Fatalf("task workers started before adoption: %+v", held)
	}
	value := func(query string, args ...any) string {
		got := ""
		withStore(t, dbPath, func(st *store.Store) {
			if err := st.DB.QueryRow(query, args...).Scan(&got); err != nil && !strings.Contains(err.Error(), "no rows") {
				t.Error(err)
			}
		})
		return got
	}
	if got := value(`SELECT customer FROM tasks WHERE task_key = ?`, task.Key); got != "user:olduser" {
		t.Fatalf("task customer while held = %q; want user:olduser", got)
	}
	if got := value(`SELECT channel FROM task_notification_outbox WHERE notification_id = ?`, questionID); got != "user:olduser" {
		t.Fatalf("question channel while held = %q; want user:olduser", got)
	}
	if got := value(`SELECT COUNT(*) FROM mail WHERE kind = 'task.goal'`); got != "0" {
		t.Fatalf("goal letters while held = %s; want 0", got)
	}
	if got := value(`SELECT sender FROM mail WHERE id = 'm-adopt'`); got != "user:customer" {
		t.Fatalf("mail sender = %q; want the core transaction's rename to user:customer", got)
	}

	releaseOnce.Do(func() { close(release) })

	if !testutil.WaitFor(30*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		names := map[string]string{}
		for _, s := range starts {
			names[s.name] = s.customer
		}
		return names["publisher"] == "user:customer" && names["goal"] == "user:customer"
	}) {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("worker starts = %+v; want publisher and goal started only after the rename", starts)
	}
	if !testutil.WaitFor(30*time.Second, func() bool {
		return value(`SELECT customer FROM tasks WHERE task_key = ?`, task.Key) == "user:customer" &&
			value(`SELECT author FROM tasks WHERE task_key = ?`, task.Key) == "user:customer" &&
			value(`SELECT expected_principal FROM task_waiting_for WHERE task_id = ?`, task.ID) == "user:customer" &&
			value(`SELECT published_at FROM task_notification_outbox WHERE notification_id = ?`, questionID) != "" &&
			value(`SELECT recipient FROM mail WHERE idempotency_key = ?`, questionID) == "user:customer" &&
			value(`SELECT COUNT(*) FROM mail WHERE recipient = 'agent:worker' AND kind = 'task.goal'`) != "0"
	}) {
		t.Fatalf("after adoption: customer %q author %q waiting %q published %q recipient %q goals %s; "+
			"agent enabled %s goal_enabled %s image %s; owned goal %q; tasks %s",
			value(`SELECT customer FROM tasks WHERE task_key = ?`, task.Key),
			value(`SELECT author FROM tasks WHERE task_key = ?`, task.Key),
			value(`SELECT expected_principal FROM task_waiting_for WHERE task_id = ?`, task.ID),
			value(`SELECT published_at FROM task_notification_outbox WHERE notification_id = ?`, questionID),
			value(`SELECT recipient FROM mail WHERE idempotency_key = ?`, questionID),
			value(`SELECT COUNT(*) FROM mail WHERE recipient = 'agent:worker' AND kind = 'task.goal'`),
			value(`SELECT enabled FROM agents WHERE name = 'worker'`),
			value(`SELECT goal_enabled FROM agents WHERE name = 'worker'`),
			value(`SELECT image_ref FROM agents WHERE name = 'worker'`),
			value(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'worker'`),
			value(`SELECT group_concat(task_key || ':' || status || ':' || assignee, ' ') FROM tasks WHERE queue_prefix = 'ADOPT'`))
	}
}
