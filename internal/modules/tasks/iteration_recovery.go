package tasksmodule

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

var privateIterationTypes = append([]string{modproto.EventAgentCreated, modproto.EventAgentRemoved}, iterationEventTypes...)

// Protected by the application lock. Only the elected reader may sweep
// and drain retained events. Others can abandon their wait on cancellation.
type iterationRecovery struct {
	goal    *Reconciler
	active  chan struct{}
	initial <-chan struct{}
	onReady func()
	ready   bool
	blocked error
	// Highest lifecycle signal that has requested a sweep. While the
	// request is outstanding, no ordinary page may be applied.
	lifecycle int64
	// lifeMu seals registration before Run cancels and joins outstanding calls.
	shutdown context.Context
	stop     context.CancelFunc
	drains   sync.WaitGroup
}

type iterationPosition struct {
	after      int64
	generation uint64
	owner      chan struct{}
}

func (p *IterationEvents) positionLocked() iterationPosition {
	return iterationPosition{p.applied, p.generation.Load(), p.recovery.active}
}

func (p *IterationEvents) currentLocked(pos iterationPosition) bool {
	return (p.recovery.ready || pos.owner != nil) && pos == p.positionLocked()
}

// A periodic pass requests a sweep even without a lifecycle notification.
func (p *IterationEvents) recoverGoals(ctx context.Context) error {
	ctx, done, err := p.registerDrain(ctx)
	if err != nil {
		return err
	}
	defer done()
	_, err = p.privateStep(ctx, 0, nil, true)
	return err
}

// Load and flush before any request, including the first after a failed
// save. The lock is never held across a poll or registry preload.
func (p *IterationEvents) privateStep(ctx context.Context, wait time.Duration, acquired chan struct{}, force bool) (bool, error) {
	for {
		if err := p.acquire(ctx); err != nil {
			return false, err
		}
		signalAcquired(acquired)
		rec := p.recovery
		if active := rec.active; active != nil {
			p.release()
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-active:
				continue
			}
		}
		if rec.blocked != nil {
			p.release()
			return false, rec.blocked
		}
		if err := p.loadLocked(); err != nil {
			p.release()
			return false, err
		}
		if force || !rec.ready {
			p.invalidateLocked()
			rec.active = make(chan struct{})
			pos := p.positionLocked()
			p.release()
			return true, p.catchUp(ctx, pos)
		}
		pos := p.positionLocked()
		p.release()
		empty, err := p.readPage(ctx, &pos, wait)
		if !errors.Is(err, errGoalRecoveryRequired) {
			return empty, err
		}
	}
}

// Recovery owns the reader until the first explicit empty page after
// commit. It never calls Drain, which would wait for itself.
func (p *IterationEvents) catchUp(ctx context.Context, pos iterationPosition) (err error) {
	defer func() {
		p.acquire(context.Background())
		rec := p.recovery
		if err == nil {
			err = ctx.Err()
		}
		rec.ready = err == nil
		if err == nil && rec.onReady != nil {
			p.goals.readiness.Open()
			rec.onReady()
		}
		if errors.Is(err, errIncompatibleGoalPair) {
			rec.blocked = err
		}
		close(rec.active)
		rec.active = nil
		p.release()
		if err == nil && p.Resync != nil {
			p.Resync()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		sweep, err := p.prepareSweep(ctx, pos.after)
		if err == nil {
			pos, err = p.commitSweep(ctx, pos, sweep)
		}
		for err == nil {
			var empty bool
			empty, err = p.readPage(ctx, &pos, 0)
			if empty {
				if err == nil && p.recovery.onReady != nil {
					return p.recovery.goal.waitAdopted(ctx)
				}
				return err
			}
		}
		if !errors.Is(err, errGoalRecoveryRequired) {
			return err
		}
	}
}

func (p *IterationEvents) commitSweep(ctx context.Context, pos iterationPosition, sweep goalSweep) (iterationPosition, error) {
	if err := p.acquire(ctx); err != nil {
		return pos, err
	}
	defer p.release()
	if !p.currentLocked(pos) {
		return p.positionLocked(), errGoalRecoveryRequired
	}
	r := p.recovery.goal
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := sweep.commit(ctx, p.goals, r.clock().UTC()); err != nil {
		return pos, err
	}
	p.saved, p.applied = sweep.resume, sweep.resume
	p.appliedSeq.Store(sweep.resume)
	p.generation.Add(1)
	return p.positionLocked(), nil
}

var errStaleIterationPage = errors.New("iteration page superseded")

// Discard stale answers of every kind, including errors and empty pages.
// A later application can also invalidate the unprocessed tail of a page.
func (p *IterationEvents) readPage(ctx context.Context, pos *iterationPosition, wait time.Duration) (bool, error) {
	events, err := p.Core.Events(ctx, pos.after, privateIterationTypes, wait)
	if lockErr := p.acquire(ctx); lockErr != nil {
		return false, lockErr
	}
	if !p.currentLocked(*pos) {
		p.release()
		return false, nil
	}
	err = p.validatePageLocked(pos.after, events, err)
	p.release()
	if err != nil {
		return false, err
	}
	for _, e := range events {
		err := p.applyFrom(ctx, e, pos)
		if errors.Is(err, errStaleIterationPage) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return len(events) == 0, nil
}

func (p *IterationEvents) validatePageLocked(after int64, events []modproto.Event, err error) error {
	rec := p.recovery
	if modkit.IsCursorExpired(err) {
		p.invalidateLocked()
		if _, cause := retentionStart(after, err); cause != nil {
			if errors.Is(cause, errIncompatibleGoalPair) {
				rec.blocked = cause
			}
			return cause
		}
		return errGoalRecoveryRequired
	}
	if err != nil {
		return err
	}
	if events == nil {
		return errors.New("missing private iteration events")
	}
	var signal int64
	for _, e := range events {
		if e.Seq <= after {
			return errors.New("out-of-order private iteration events")
		}
		after = e.Seq
		if e.Type == modproto.EventAgentRemoved || e.Type == modproto.EventAgentCreated {
			signal = e.Seq
		}
	}
	if signal > rec.lifecycle {
		rec.lifecycle = signal
		p.invalidateLocked()
		return errGoalRecoveryRequired
	}
	return nil
}

// Match modkit.FollowEvents polling and backoff, with the shared position
// checked again before each request and load errors retried as well.
func (p *IterationEvents) runPrivate(ctx context.Context) error {
	const retry = 500 * time.Millisecond
	backoff := retry
	for ctx.Err() == nil {
		started := time.Now()
		after := p.appliedSeq.Load()
		empty, err := p.privateStep(ctx, 25*time.Second, nil, false)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil || p.appliedSeq.Load() != after {
			backoff = retry
		}
		var delay time.Duration
		if err != nil {
			p.logger().Warn("follow private iteration events", "err", err)
			delay = backoff
			backoff = min(backoff*2, 10*time.Second)
		} else if empty {
			delay = 200*time.Millisecond - time.Since(started)
		}
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
	}
	return nil
}
