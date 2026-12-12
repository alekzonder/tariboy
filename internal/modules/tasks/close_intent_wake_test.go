package tasksmodule

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/tasknotify"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// closeDownRoom is the core whose close calls cannot be reached.
type closeDownRoom struct{ tasks.Mailroom }

func (closeDownRoom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}

// An iteration end whose close of the Goal letter could not reach the core
// leaves an intent; the publisher's pass that runs it wakes the Goal
// reconciler, which then sends the next Goal letter without waiting for its
// tick.
func TestCloseIntentOfAnIterationEndWakesTheGoalReconciler(t *testing.T) {
	t.Parallel()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	var mu sync.Mutex
	now := goalNow
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	messageBus := mail.New(base, clock, goalDirectory{base})
	core := goalCore(t, base, messageBus)
	r := NewReconciler(ReconcilerConfig{GoalStore: s, Agents: goalProjection(base), Mail: core, Clock: clock, Interval: time.Hour, Log: log})
	ctx := context.Background()
	if err := r.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	first := onlyGoalMessage(t, messageBus, "worker")

	svc := tasks.NewService(base.DB, "customer", clock)
	svc.SetAgentSource(storetest.AgentSource(base.Reader()))
	svc.SetMailroom(closeDownRoom{core})
	seedTerminalIteration(t, base, "iter-1", "worker")
	end := tasks.IterationEnd{Agent: "worker", IterationID: "iter-1", GoalTaskKey: "T-1",
		StartedAt: goalNow.Add(-time.Minute), FinishedAt: goalNow.Add(time.Second)}
	if err := svc.RecordIterationEnd(ctx, end); !tasks.MailUnreachable(err) {
		t.Fatalf("RecordIterationEnd = %v; want the unreachable close", err)
	}
	// The pass right after the iteration finds the Goal letter still open.
	r.IterationCompleted("worker", "iter-1")
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 1 {
		t.Fatalf("Goal letters before the intent ran = %d; want 1", len(letters))
	}

	mu.Lock()
	now = now.Add(2 * time.Minute) // past the delivery cooldown
	mu.Unlock()
	svc.SetMailroom(core)
	pub := tasknotify.New(base.DB, core, clock, log)
	pub.SetCloser(svc)
	pub.SetAfterCloses(r.Signal)
	if err := pub.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := messageBus.Show("agent:worker", first.ID); got.Open() || got.CloseNote != "iteration-end:iter-1" {
		t.Fatalf("first Goal letter = %+v; want closed by the intent", got)
	}
	select {
	case <-r.signals:
	default:
		t.Fatal("the pass that ran the close intent did not wake the Goal reconciler")
	}
	if err := r.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 2 {
		t.Fatalf("Goal letters after the woken pass = %d; want 2", len(letters))
	}
}
