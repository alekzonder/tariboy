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

func TestGoalHooksAlsoWakeTheWorkflowDispatcher(t *testing.T) {
	t.Parallel()
	var calls []string
	signal := withWorkflowDispatch(func() { calls = append(calls, "goal") }, func() { calls = append(calls, "dispatch") })
	signal()
	if strings.Join(calls, ",") != "goal,dispatch" {
		t.Fatalf("calls = %v; want Goal signaled before dispatch", calls)
	}
}

func waitForDispatcher(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", what)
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
	defer cancel()
	done := make(chan struct{})
	go func() {
		runWorkflowDispatcher(ctx, fake, signal.C(), time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))
		close(done)
	}()
	waitForDispatcher(t, fake.calls, "startup dispatch")
	signal.Signal()
	waitForDispatcher(t, fake.calls, "signaled dispatch")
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
	waitForDispatcher(t, done, "dispatcher shutdown")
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
	defer cancel()
	done := make(chan struct{})
	go func() {
		runWorkflowDispatcher(ctx, fake, signal.C(), time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))
		close(done)
	}()
	waitForDispatcher(t, fake.calls, "startup dispatch")
	signal.Signal()
	waitForDispatcher(t, fake.calls, "signaled dispatch")
	cancel()
	waitForDispatcher(t, done, "dispatcher shutdown")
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
