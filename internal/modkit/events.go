package modkit

import (
	"context"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Timing of FollowEvents. Tests shorten them; they are never changed while a
// follower runs.
var (
	// followWait is the long-poll wait of one Events call.
	followWait = 25 * time.Second
	// followMinBackoff and followMaxBackoff bound the retry delay, which
	// doubles after each failure and resets after a success.
	followMinBackoff = 500 * time.Millisecond
	followMaxBackoff = 10 * time.Second
	// followMinPoll is the least time an empty answer may take before the next
	// call, so an answer that comes back at once (the daemon is stopping) is
	// not polled in a hot loop.
	followMinPoll = 200 * time.Millisecond
)

// FollowEvents delivers the events of the given types to handle until ctx
// ends, then returns nil. Delivery is at-least-once: load gives the cursor,
// handle runs for each event in order and save stores its sequence number; when
// handle or save fails the cursor does not move past that event, and the event
// is read again after a backoff. An unreachable or failing core is retried with
// a doubling backoff (500 ms to 10 s). When the core answers cursor_expired,
// FollowEvents calls onExpired, then resumes from the first event the log still
// keeps (first_seq - 1, saved before reading on); onExpired may therefore run
// again after a failure and must be idempotent. An error of load is returned.
func FollowEvents(ctx context.Context, core Core, types []string,
	load func() (int64, error), handle func(modproto.Event) error,
	save func(int64) error, onExpired func() error) error {
	cursor, err := load()
	if err != nil {
		return err
	}
	f := follower{core: core, types: types, handle: handle, save: save, onExpired: onExpired}
	backoff := followMinBackoff
	for ctx.Err() == nil {
		next, err := f.step(ctx, cursor)
		if err == nil {
			cursor, backoff = next, followMinBackoff
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if next != cursor { // progress was made before the failure
			cursor, backoff = next, followMinBackoff
		}
		sleep(ctx, backoff)
		backoff = min(backoff*2, followMaxBackoff)
	}
	return nil
}

type follower struct {
	core      Core
	types     []string
	handle    func(modproto.Event) error
	save      func(int64) error
	onExpired func() error
}

// step reads once from cursor and returns the cursor to continue from. On an
// error it still returns the cursor reached, which may have moved.
func (f *follower) step(ctx context.Context, cursor int64) (int64, error) {
	started := time.Now()
	events, err := f.core.Events(ctx, cursor, f.types, followWait)
	if IsCursorExpired(err) {
		return f.recover(ctx, cursor)
	}
	if err != nil {
		return cursor, err
	}
	for _, e := range events {
		if err := f.handle(e); err != nil {
			return cursor, err
		}
		if err := f.save(e.Seq); err != nil {
			return cursor, err
		}
		cursor = e.Seq
	}
	if len(events) == 0 {
		if rest := followMinPoll - time.Since(started); rest > 0 {
			sleep(ctx, rest)
		}
	}
	return cursor, nil
}

// recover runs onExpired and finds where to resume: the cursor 0 when the log
// still answers it, else first_seq - 1 of the next cursor_expired answer.
func (f *follower) recover(ctx context.Context, cursor int64) (int64, error) {
	if err := f.onExpired(); err != nil {
		return cursor, err
	}
	_, err := f.core.Events(ctx, 0, f.types, 0)
	if err == nil {
		return f.moveTo(0, cursor)
	}
	var ce *CoreError
	if IsCursorExpired(err) && errors.As(err, &ce) && ce.FirstSeq > 0 {
		return f.moveTo(ce.FirstSeq-1, cursor)
	}
	if IsCursorExpired(err) {
		return cursor, errors.New("modkit: cursor_expired answer has no first_seq")
	}
	return cursor, err
}

func (f *follower) moveTo(next, cursor int64) (int64, error) {
	if err := f.save(next); err != nil {
		return cursor, err
	}
	return next, nil
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
