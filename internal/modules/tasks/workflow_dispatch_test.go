package tasksmodule

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

type fakeGoalHooks struct{ calls []string }

func (f *fakeGoalHooks) Signal() { f.calls = append(f.calls, "goal.signal") }

func (f *fakeGoalHooks) IterationCompleted(agent, iterationID string) {
	f.calls = append(f.calls, "goal.iteration:"+agent+":"+iterationID)
}

func TestGoalHooksAlsoWakeTheWorkflowDispatcher(t *testing.T) {
	t.Parallel()
	goal := &fakeGoalHooks{}
	signal, iterationCompleted := withWorkflowDispatch(goal, func() { goal.calls = append(goal.calls, "dispatch") })
	signal()
	iterationCompleted("dev-1", "it-1")
	want := []string{"goal.signal", "dispatch", "goal.iteration:dev-1:it-1", "dispatch"}
	if strings.Join(goal.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v; want %v (goal first, so dispatch sees the cleared Goal)", goal.calls, want)
	}
}

type fakeDispatcher struct {
	calls chan struct{}
	err   error
	// order records the passes' calls; mu guards it.
	mu    sync.Mutex
	order []string
}

func (f *fakeDispatcher) DispatchPending(context.Context) (int, error) {
	f.mu.Lock()
	f.order = append(f.order, "dispatch")
	f.mu.Unlock()
	select {
	case f.calls <- struct{}{}:
	default:
	}
	return 0, f.err
}

func (f *fakeDispatcher) CheckHolders(context.Context, time.Time) (int, error) {
	f.mu.Lock()
	f.order = append(f.order, "holders")
	f.mu.Unlock()
	return 0, f.err
}

func TestWorkflowDispatcherChecksHoldersAfterEachDispatch(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	fake := &fakeDispatcher{calls: make(chan struct{}, 8), err: context.DeadlineExceeded}
	signal := newWorkflowIngressSignal()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runWorkflowDispatcher(ctx, fake, signal.C(), time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))
		close(done)
	}()
	<-fake.calls
	signal.Signal()
	<-fake.calls
	var order string
	if !testutil.WaitFor(time.Second, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		order = strings.Join(fake.order, ",")
		return order == "dispatch,holders,dispatch,holders"
	}) {
		t.Fatalf("order = %s", order)
	}
	cancel()
	<-done
	if !strings.Contains(logs.String(), "workflow holders") {
		t.Fatalf("holder check error was not logged: %s", logs.String())
	}
}

func TestWorkflowDispatcherRunsAtStartupOnSignalAndPeriodicallyAndStops(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	fake := &fakeDispatcher{calls: make(chan struct{}, 8), err: context.DeadlineExceeded}
	signal := newWorkflowIngressSignal()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runWorkflowDispatcher(ctx, fake, signal.C(), time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))
		close(done)
	}()
	wait := func(what string) {
		t.Helper()
		select {
		case <-fake.calls:
		case <-time.After(time.Second):
			t.Fatalf("%s dispatch did not arrive", what)
		}
	}
	wait("startup")
	signal.Signal()
	wait("signaled")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not stop")
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "workflow dispatch") {
		t.Fatalf("dispatch error was not logged at warn: %s", logs.String())
	}

	periodic := &fakeDispatcher{calls: make(chan struct{}, 8)}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go runWorkflowDispatcher(ctx, periodic, make(chan struct{}), 5*time.Millisecond, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for i := 0; i < 3; i++ {
		select {
		case <-periodic.calls:
		case <-time.After(time.Second):
			t.Fatalf("periodic dispatch %d did not arrive", i+1)
		}
	}
}
