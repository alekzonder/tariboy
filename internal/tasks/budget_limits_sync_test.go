package tasks_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// countingLedger passes every call to the real core through the module API.
// It counts the SetAILimits calls; with down set they fail as a core that is
// not listening, and during runs once inside the first call that reaches the
// core, before it is passed on.
type countingLedger struct {
	tasks.Ledger
	mu     sync.Mutex
	puts   int
	down   bool
	during func()
}

func (l *countingLedger) SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error) {
	l.mu.Lock()
	l.puts++
	down, during := l.down, l.during
	l.during = nil
	l.mu.Unlock()
	if down {
		return 0, modkit.ErrCoreNotReady
	}
	if during != nil {
		during()
	}
	return l.Ledger.SetAILimits(ctx, limits)
}

func (l *countingLedger) putCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.puts
}

func (l *countingLedger) setDown(down bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = down
}

// ledgerFixture is a tasks service whose ledger is the real core through the
// module API, with a root task TASK-… that has a budget.
type ledgerFixture struct {
	st     *store.Store
	svc    *tasks.Service
	ledger *countingLedger
	root   tasks.Task
}

func newLedgerFixture(t *testing.T) *ledgerFixture {
	t.Helper()
	clock := func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) }
	f := &ledgerFixture{st: storetest.Open(t)}
	f.svc = tasks.NewService(f.st.DB, "customer", clock)
	m := mail.New(f.st, clock, intentDirectory{})
	core := moduleapitest.NewCore(t, f.st, m, moduleapitest.TasksIdentity())
	f.svc.SetMailroom(core)
	f.ledger = &countingLedger{Ledger: core}
	f.svc.SetLedger(f.ledger)
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if err := f.svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	root, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "TASK", Title: "root"})
	if err != nil {
		t.Fatal(err)
	}
	budget := 5.0
	if f.root, err = f.svc.UpdateTask(ctx, customer, root.Key,
		tasks.UpdateTaskInput{BudgetUSD: &budget, Revision: root.Revision}); err != nil {
		t.Fatal(err)
	}
	return f
}

// coreLimits is what the core holds for the module tasks: each limit's
// scope and its values in order.
func coreLimits(t *testing.T, st *store.Store) map[string][]string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT l.scope, v.value FROM ai_limits l
		JOIN ai_limit_values v ON v.module = l.module AND v.limit_id = l.id
		WHERE l.module = 'tasks' ORDER BY l.scope, v.value`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var scope, value string
		if err := rows.Scan(&scope, &value); err != nil {
			t.Fatal(err)
		}
		out[scope] = append(out[scope], value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *ledgerFixture) sync(t *testing.T) {
	t.Helper()
	if err := f.svc.SyncBudgetLimits(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestSyncBudgetLimitsSendsOnlyAMarkedSet: the first sync of a service sends
// its set with one PUT; a sync with nothing marked calls nothing; a budget
// change is sent by the next sync.
func TestSyncBudgetLimitsSendsOnlyAMarkedSet(t *testing.T) {
	t.Parallel()
	f := newLedgerFixture(t)
	f.sync(t)
	if n := f.ledger.putCount(); n != 1 {
		t.Fatalf("PUTs after the first sync = %d; want 1", n)
	}
	want := map[string][]string{"task:" + f.root.Key: {f.root.Key}}
	if got := coreLimits(t, f.st); !reflect.DeepEqual(got, want) {
		t.Fatalf("core limits = %v; want %v", got, want)
	}
	f.sync(t)
	if n := f.ledger.putCount(); n != 1 {
		t.Fatalf("PUTs after a sync with nothing marked = %d; want 1", n)
	}
	zero := 0.0
	if _, err := f.svc.UpdateTask(context.Background(), tasks.CustomerActor("customer"), f.root.Key,
		tasks.UpdateTaskInput{BudgetUSD: &zero, Revision: f.root.Revision}); err != nil {
		t.Fatal(err)
	}
	f.sync(t)
	if n := f.ledger.putCount(); n != 2 {
		t.Fatalf("PUTs after a budget change = %d; want 2", n)
	}
	if got := coreLimits(t, f.st); len(got) != 0 {
		t.Fatalf("core limits after the budget was removed = %v; want none", got)
	}
}

// TestSyncBudgetLimitsKeepsTheMarkWhenTheCoreIsDown: a core that cannot be
// reached fails the sync with an error MailUnreachable accepts and leaves the
// set marked, so the next sync sends it.
func TestSyncBudgetLimitsKeepsTheMarkWhenTheCoreIsDown(t *testing.T) {
	t.Parallel()
	f := newLedgerFixture(t)
	f.ledger.setDown(true)
	err := f.svc.SyncBudgetLimits(context.Background())
	if err == nil || !tasks.MailUnreachable(err) {
		t.Fatalf("sync with the core down = %v; want an unreachable core", err)
	}
	if got := coreLimits(t, f.st); len(got) != 0 {
		t.Fatalf("core limits = %v; want none", got)
	}
	f.ledger.setDown(false)
	f.sync(t)
	if n := f.ledger.putCount(); n != 2 {
		t.Fatalf("PUTs = %d; want 2: the failed one and the retry", n)
	}
	if got := coreLimits(t, f.st); len(got[("task:"+f.root.Key)]) != 1 {
		t.Fatalf("core limits after the retry = %v", got)
	}
}

// TestSyncBudgetLimitsOfAServiceWithoutLedger fails as an unreachable core.
func TestSyncBudgetLimitsOfAServiceWithoutLedger(t *testing.T) {
	t.Parallel()
	svc := tasks.NewService(storetest.Open(t).DB, "customer", nil)
	if err := svc.SyncBudgetLimits(context.Background()); !tasks.MailUnreachable(err) {
		t.Fatalf("sync without a ledger = %v; want an unreachable core", err)
	}
}

// TestSyncBudgetLimitsKeepsAChangeMadeDuringTheCall: a subtask committed
// while the PUT is in flight is not in the set that PUT sends, and it is not
// lost: the commit marks the set again and the next sync sends it.
func TestSyncBudgetLimitsKeepsAChangeMadeDuringTheCall(t *testing.T) {
	t.Parallel()
	f := newLedgerFixture(t)
	var child tasks.Task
	f.ledger.during = func() {
		var err error
		child, err = f.svc.CreateTask(context.Background(), tasks.CustomerActor("customer"),
			tasks.CreateTaskInput{ParentKey: f.root.Key, Title: "child"})
		if err != nil {
			t.Error(err)
		}
	}
	f.sync(t)
	if got := coreLimits(t, f.st)["task:"+f.root.Key]; reflect.DeepEqual(got, sortedPair(f.root.Key, child.Key)) {
		t.Fatalf("the in-flight PUT already holds the child: %v", got)
	}
	f.sync(t)
	if n := f.ledger.putCount(); n != 2 {
		t.Fatalf("PUTs = %d; want 2", n)
	}
	if got := coreLimits(t, f.st)["task:"+f.root.Key]; !reflect.DeepEqual(got, sortedPair(f.root.Key, child.Key)) {
		t.Fatalf("root limit values = %v; want %v", got, sortedPair(f.root.Key, child.Key))
	}
}

func sortedPair(a, b string) []string {
	if b < a {
		a, b = b, a
	}
	return []string{a, b}
}
