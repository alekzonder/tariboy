package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
// keeps (first_seq - 1, or 0, saved before reading on); onExpired may therefore run
// again after a failure. Because delivery is at-least-once, handle and
// onExpired must be idempotent. A handle or save error that never clears
// blocks the follower on that event: it is retried forever, with the backoff.
// An error of load is returned.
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
		if cursor, events, err = f.recover(ctx, cursor); err != nil {
			return cursor, err
		}
	} else if err != nil {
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

// recover runs onExpired and finds where to resume. When the log still answers
// cursor 0, the cursor 0 is saved and the events of that probe are returned to
// be handled; otherwise the next cursor_expired answer gives first_seq, and the
// cursor first_seq - 1 is saved and returned with no events. Either way the
// saved cursor no longer expires, even when no event follows.
func (f *follower) recover(ctx context.Context, cursor int64) (int64, []modproto.Event, error) {
	if err := f.onExpired(); err != nil {
		return cursor, nil, err
	}
	events, err := f.core.Events(ctx, 0, f.types, 0)
	if err == nil {
		if err := f.save(0); err != nil {
			return cursor, nil, err
		}
		return 0, events, nil
	}
	var ce *CoreError
	if IsCursorExpired(err) && errors.As(err, &ce) && ce.FirstSeq > 0 {
		if err := f.save(ce.FirstSeq - 1); err != nil {
			return cursor, nil, err
		}
		return ce.FirstSeq - 1, nil, nil
	}
	if IsCursorExpired(err) {
		return cursor, nil, errors.New("modkit: cursor_expired answer has no first_seq")
	}
	return cursor, nil, err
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

// EventPublisher is the optional publishing capability of the module API client.
type EventPublisher interface {
	PublishEvent(context.Context, modproto.PublishEventRequest) (modproto.PublishEventResponse, error)
}

// PublishEvent sends once. Retry an uncertain result with the original ID and payload.
func (c *Client) PublishEvent(ctx context.Context, req modproto.PublishEventRequest) (modproto.PublishEventResponse, error) {
	var result json.RawMessage
	var out modproto.PublishEventResponse
	if err := c.postRead(ctx, callTimeout, "events", req, &result); err != nil {
		return out, err
	}
	if json.Unmarshal(modproto.ExactJSONFields(result, "seq")["seq"], &out.Seq) != nil || out.Seq <= 0 {
		return modproto.PublishEventResponse{}, errors.New("invalid event receipt")
	}
	return out, nil
}
