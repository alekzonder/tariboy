package tasksmodule

import (
	"context"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// Shared and standalone readers do not depend on a private publisher.
func (s *GoalStore) gate() *tasks.GoalReadiness {
	if s == nil {
		return nil
	}
	return s.readiness
}

// Initialize only the composed private runtime. Standalone iteration readers
// have no publisher, and embedded Tasks continues to use its adoption barrier.
func (r *Runtime) gatePublication(p *IterationEvents) {
	if r.publisher == nil {
		return
	}
	gate := r.service.BeginGoalRecovery()
	p.goals.readiness = gate
	r.publisher.readiness = gate
	initial := make(chan struct{})
	p.recovery.initial = initial
	p.recovery.onReady = func() {
		select {
		case <-initial:
		default:
			close(initial)
		}
		r.publisher.Signal()
	}
}

func (r *Runtime) waitGoals(ctx context.Context) bool {
	if p := r.iterationEvents; p != nil && p.recovery != nil && p.recovery.initial != nil {
		select {
		case <-ctx.Done():
			return false
		case <-p.recovery.initial:
		}
	}
	return true
}

func (p *IterationEvents) invalidateLocked() {
	p.recovery.ready = false
	p.goals.readiness.Block()
}

// During replay we need the ownership fence even though ordinary operations
// are blocked. Only the reader can use this path.
func (s *GoalStore) captureEvent(ctx context.Context) (context.Context, error) {
	if s == nil || !s.private {
		return ctx, nil
	}
	return tasks.CaptureGoalGeneration(ctx, s.read)
}

// A caller may stop waiting before its drain finishes. Seal registration
// before joining, including readers still preparing outside the lock.
func (p *IterationEvents) registerDrain(ctx context.Context) (context.Context, func(), error) {
	r := p.recovery
	if r == nil {
		return ctx, nil, nil
	}
	p.lifeMu.Lock()
	defer p.lifeMu.Unlock()
	if err := r.shutdown.Err(); err != nil {
		return ctx, nil, err
	}
	r.drains.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.shutdown, cancel)
	return ctx, func() { stop(); cancel(); r.drains.Done() }, nil
}

func (p *IterationEvents) joinDrains() {
	p.lifeMu.Lock()
	r := p.recovery
	r.stop()
	p.lifeMu.Unlock()
	r.drains.Wait()
	p.goals.readiness.Block()
}
