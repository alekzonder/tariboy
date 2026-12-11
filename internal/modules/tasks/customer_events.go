package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// customerCursor is the name of the customer follower's cursor in the event
// log.
const customerCursor = "customer"

// customerEventTypes are the event types the customer follower reads.
var customerEventTypes = []string{modproto.EventCustomerRenamed}

// Retry timing of the initial drain, mirroring modkit.FollowEvents: a
// doubling backoff from 500 ms to 10 s, reset by progress.
const (
	customerRetryMin = 500 * time.Millisecond
	customerRetryMax = 10 * time.Second
)

// CustomerEvents follows the customer.renamed events of the core's event
// log under the cursor customer: each event's previous principal is renamed
// to its current one by Apply, and the cursor is saved only after Apply
// succeeds, so an apply error holds the cursor and the event is read again.
// Applying a rename is idempotent, so a replay (an event delivered again
// after a failed save) has no new effect.
//
// Adopted is closed only after the initial drain reaches an empty read on
// every startup: pending events (including one logged by a previous daemon
// that stopped before applying it) are applied first. The publisher and
// the Goal reconciler wait on Adopted before they send anything. After the
// initial drain, Run follows the log with modkit.FollowEvents; an expired
// cursor runs Resync (one full discovery/adoption) before following from
// first_seq-1, and a resync or apply error holds its cursor.
type CustomerEvents struct {
	Core   modkit.Core
	Cursor EventCursor
	// Apply renames previous to current (full user:<login> principals).
	Apply func(context.Context, string, string) error
	// Resync runs one full discovery/adoption after an expired cursor.
	Resync func(context.Context) error
	Log    *slog.Logger

	adoptedMu   sync.Mutex
	adoptedCh   chan struct{}
	adoptedOnce sync.Once
}

// Adopted returns the channel closed once the initial drain has applied
// every pending rename and read the log empty.
func (p *CustomerEvents) Adopted() <-chan struct{} {
	p.adoptedMu.Lock()
	defer p.adoptedMu.Unlock()
	if p.adoptedCh == nil {
		p.adoptedCh = make(chan struct{})
	}
	return p.adoptedCh
}

// closeAdopted opens the adoption barrier, once.
func (p *CustomerEvents) closeAdopted() {
	p.adoptedOnce.Do(func() {
		p.adoptedMu.Lock()
		defer p.adoptedMu.Unlock()
		if p.adoptedCh == nil {
			p.adoptedCh = make(chan struct{})
		}
		close(p.adoptedCh)
	})
}

func (p *CustomerEvents) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// Run follows the log until ctx ends. The initial cursor load is retried
// with the initial drain's backoff until it succeeds or ctx ends, so a
// transient load failure cannot end the follower (and with it the adoption
// barrier) for the daemon's whole life. Run returns an error of a missing
// core or cursor store, and nil when ctx ends.
func (p *CustomerEvents) Run(ctx context.Context) error {
	if p.Core == nil {
		return errors.New("customer events have no core to read")
	}
	if p.Cursor == nil {
		return errors.New("customer events have no cursor store")
	}
	cursor, err := p.loadInitialCursor(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if err := p.drainInitial(ctx, &cursor); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	load := func() (int64, error) { return p.Cursor.EventCursor(customerCursor) }
	handle := func(e modproto.Event) error { return p.applyEvent(ctx, e) }
	save := func(seq int64) error { return p.Cursor.SaveEventCursor(customerCursor, seq) }
	onExpired := func() error {
		p.logger().Warn("the customer events expired before they were read; resyncing the adoption")
		if p.Resync == nil {
			return nil
		}
		return p.Resync(ctx)
	}
	return modkit.FollowEvents(ctx, p.Core, customerEventTypes, load, handle, save, onExpired)
}

// loadInitialCursor loads the saved cursor, retrying a failure with the
// same doubling backoff the initial drain uses, until the load succeeds or
// ctx ends. The barrier stays closed throughout.
func (p *CustomerEvents) loadInitialCursor(ctx context.Context) (int64, error) {
	backoff := customerRetryMin
	for {
		cursor, err := p.Cursor.EventCursor(customerCursor)
		if err == nil {
			return cursor, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		p.logger().Warn("load the customer cursor; retrying", "err", err)
		if !waitCustomerRetry(ctx, &backoff) {
			return 0, ctx.Err()
		}
	}
}

// drainInitial applies every pending event until a read comes back empty,
// then opens the barrier. A read, apply, save or resync error waits with a
// backoff and retries from the held cursor; the barrier stays closed.
func (p *CustomerEvents) drainInitial(ctx context.Context, cursor *int64) error {
	backoff := customerRetryMin
	for ctx.Err() == nil {
		events, err := p.Core.Events(ctx, *cursor, customerEventTypes, 0)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if modkit.IsCursorExpired(err) {
				next, probe, rerr := p.recoverExpired(ctx, *cursor)
				if rerr != nil {
					if !waitCustomerRetry(ctx, &backoff) {
						return ctx.Err()
					}
					continue
				}
				*cursor = next
				backoff = customerRetryMin
				if len(probe) == 0 {
					continue
				}
				events = probe
			} else {
				if !waitCustomerRetry(ctx, &backoff) {
					return ctx.Err()
				}
				continue
			}
		}
		if len(events) == 0 {
			p.closeAdopted()
			return nil
		}
		if !p.applyEvents(ctx, events, cursor) {
			// A failed apply or save held its cursor; wait and read again.
			if !waitCustomerRetry(ctx, &backoff) {
				return ctx.Err()
			}
			continue
		}
		backoff = customerRetryMin
	}
	return ctx.Err()
}

// applyEvents applies events in order, saving the cursor after each
// successful apply. It reports false when an apply or a save failed, with
// *cursor held at the last saved event.
func (p *CustomerEvents) applyEvents(ctx context.Context, events []modproto.Event, cursor *int64) bool {
	for _, e := range events {
		if err := p.applyEvent(ctx, e); err != nil {
			if ctx.Err() == nil {
				p.logger().Warn("apply a customer rename; the event is read again", "seq", e.Seq, "err", err)
			}
			return false
		}
		if err := p.Cursor.SaveEventCursor(customerCursor, e.Seq); err != nil {
			if ctx.Err() == nil {
				p.logger().Warn("save the customer cursor; the event is read again", "seq", e.Seq, "err", err)
			}
			return false
		}
		*cursor = e.Seq
	}
	return true
}

// applyEvent renames one event's principals. An event of another shape is
// logged and skipped: the core writes only well-formed renames, and a full
// resync covers a lost one.
func (p *CustomerEvents) applyEvent(ctx context.Context, e modproto.Event) error {
	var data modproto.CustomerRenamed
	if !decodeEvent(e, &data) || data.Previous == "" || data.Current == "" {
		p.logger().Warn("skip a customer rename event of unknown shape", "seq", e.Seq, "type", e.Type)
		return nil
	}
	if p.Apply == nil {
		return nil
	}
	return p.Apply(ctx, data.Previous, data.Current)
}

// recoverExpired runs one full resync for an expired cursor, then finds
// where to resume, mirroring modkit.FollowEvents: the probe from 0 either
// answers (its events are returned to apply, after saving 0) or expires
// again with a first_seq (saved as first_seq-1, no events). A resync error
// leaves the cursor where it was, so the retry resyncs again.
func (p *CustomerEvents) recoverExpired(ctx context.Context, cursor int64) (int64, []modproto.Event, error) {
	if p.Resync != nil {
		if err := p.Resync(ctx); err != nil {
			return cursor, nil, fmt.Errorf("resync the customer adoption: %w", err)
		}
	}
	events, err := p.Core.Events(ctx, 0, customerEventTypes, 0)
	if err == nil {
		if err := p.Cursor.SaveEventCursor(customerCursor, 0); err != nil {
			return cursor, nil, err
		}
		return 0, events, nil
	}
	var ce *modkit.CoreError
	if modkit.IsCursorExpired(err) && errors.As(err, &ce) && ce.FirstSeq > 0 {
		if err := p.Cursor.SaveEventCursor(customerCursor, ce.FirstSeq-1); err != nil {
			return cursor, nil, err
		}
		return ce.FirstSeq - 1, nil, nil
	}
	if modkit.IsCursorExpired(err) {
		return cursor, nil, errors.New("customer events: cursor_expired answer has no first_seq")
	}
	return cursor, nil, err
}

// waitCustomerRetry waits for the current backoff (then doubles it, bounded)
// or the end of ctx; false when ctx ended.
func waitCustomerRetry(ctx context.Context, backoff *time.Duration) bool {
	timer := time.NewTimer(*backoff)
	defer timer.Stop()
	*backoff = min(*backoff*2, customerRetryMax)
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
