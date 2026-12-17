package tasksmodule

import (
	"context"
	"log/slog"
	"time"
)

// workflowIngressSignal is a level-triggered, coalescing wakeup of the
// workflow dispatcher: a signal never waits for Tasks/SQLite work.
type workflowIngressSignal struct{ ch chan struct{} }

func newWorkflowIngressSignal() *workflowIngressSignal {
	return &workflowIngressSignal{ch: make(chan struct{}, 1)}
}

func (s *workflowIngressSignal) Signal() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *workflowIngressSignal) C() <-chan struct{} { return s.ch }

type workflowDispatcher interface {
	DispatchPending(context.Context) (int, error)
	CheckHolders(context.Context, time.Time) (int, error)
}

const workflowDispatchInterval = time.Minute

func withWorkflowDispatch(signal, dispatch func()) func() {
	return func() {
		signal()
		dispatch()
	}
}

// runWorkflowDispatcher assigns pool work to workflow tasks at startup, on each
// task change signal, and on the interval, until ctx ends. After each dispatch
// pass it checks that the holders of active pool statuses can work.
func runWorkflowDispatcher(ctx context.Context, dispatcher workflowDispatcher, signals <-chan struct{}, interval time.Duration, log *slog.Logger) {
	dispatch := func() {
		if _, err := dispatcher.DispatchPending(ctx); err != nil && ctx.Err() == nil {
			log.Warn("workflow dispatch", "err", err)
		}
		if _, err := dispatcher.CheckHolders(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("workflow holders", "err", err)
		}
	}
	dispatch()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
			dispatch()
		case <-ticker.C:
			dispatch()
		}
	}
}
