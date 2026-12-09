package tasksmodule

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// iterationCursor is the name of the iteration reader's cursor in the event
// log.
const iterationCursor = "iteration"

// iterationEventTypes are the event types the iteration reader reads.
var iterationEventTypes = []string{modproto.EventIterationFinished, modproto.EventAgentChanged}

// iterationHarnessError is the status of an iteration whose harness could
// not run or died before it worked (agent.IterationHarnessError of the core).
const iterationHarnessError = "harness_error"

// EventCursor keeps where a reader of the event log stands: tasks.Service.
type EventCursor interface {
	EventCursor(name string) (int64, error)
	SaveEventCursor(name string, seq int64) error
}

// IterationEvents applies the events iteration.finished and agent.changed
// of the core's event log: the end of an iteration is recorded, then the Goal
// of that agent is reconciled and the workflow dispatcher woken; a change of
// an agent wakes the Goal reconciler and the dispatcher. The cursor is kept
// under the name iteration.
//
// Run follows the log in the background; Drain applies what is pending now.
// Both share one cursor under one lock held across every application, so an
// event is applied once by this reader and in sequence order, whichever of
// them reads it. Each waits for the lock only while its context lasts.
//
// A drain's context bounds only its wait: once it holds the lock, the
// application runs in a goroutine that owns the lock, under the reader's
// lifetime (the context Run was started with; context.Background() before
// Run starts), and a drain whose context ends first returns while the
// application goes on. At most one application runs at a time; Run, before
// it returns, waits for the one in flight.
//
// The saved cursor only moves forward. An event whose save failed, or whose
// End saw the reader's lifetime end, is applied again by the next reader
// after a restart; recording the same end twice counts one idle iteration
// (tasks.RecordIterationEnd).
type IterationEvents struct {
	Core   modkit.Core
	Cursor EventCursor
	// End records one iteration's end (tasks.Service.RecordIterationEnd).
	End func(context.Context, tasks.IterationEnd) error
	// Completed runs after End for every finished iteration: the Goal
	// reconcile of that agent, then the workflow dispatcher's wake.
	Completed func(agent, iterationID string)
	// Changed runs for an agent.changed event: the Goal reconciler's
	// signal, then the workflow dispatcher's wake.
	Changed func()
	// Resync runs after an expired cursor: one full Goal pass.
	Resync func()
	Log    *slog.Logger

	// lock is the reader's lock: a one-slot channel, so a wait for it can
	// end with its context. lockOnce makes it.
	lock     chan struct{}
	lockOnce sync.Once
	// life is the context Run was started with; nil before Run starts.
	lifeMu sync.Mutex
	life   context.Context
	loaded bool
	// applied is the last event applied; saved the last one stored.
	applied, saved int64
}

// Drain applies every event in the log after the cursor and returns after an
// empty read. It returns the error of a read; an error of End is logged.
// An expired cursor is returned as the read's error: Run resyncs it. When ctx
// ends before the lock is free, Drain returns an error wrapping ctx.Err() and
// has applied nothing.
//
// Once Drain holds the lock, the application runs in a goroutine under the
// reader's lifetime, not under ctx: when ctx ends first, Drain returns an
// error wrapping ctx.Err() and the application goes on, each event once and
// in order, the cursor saved after each; it logs an error it meets then. When
// the lifetime ends inside End, the event is not saved and the next reader
// applies it again.
func (p *IterationEvents) Drain(ctx context.Context) error {
	if err := p.acquire(ctx); err != nil {
		return err
	}
	life := p.lifetime()
	// mu orders the hand-off: the result goes to a Drain still waiting, or
	// to the log once it has left. done is buffered, so the goroutine never
	// waits for a reader.
	var mu sync.Mutex
	left := false
	done := make(chan error, 1)
	go func() {
		err := p.drainHeld(life)
		mu.Lock()
		defer mu.Unlock()
		if !left {
			done <- err
			return
		}
		if err != nil && life.Err() == nil {
			p.logger().Warn("apply iteration events", "err", err)
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	select {
	case err := <-done:
		return err
	default:
	}
	left = true
	return fmt.Errorf("apply the iteration events; they go on in the background: %w", ctx.Err())
}

// drainHeld is the body of Drain under the lock it took: it reads with no
// wait and applies until an empty read, then frees the lock, also when it
// panics.
func (p *IterationEvents) drainHeld(ctx context.Context) error {
	defer p.release()
	if err := p.loadLocked(); err != nil {
		return err
	}
	for {
		events, err := p.Core.Events(ctx, p.applied, iterationEventTypes, 0)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for _, e := range events {
			if err := p.applyLocked(ctx, e); err != nil {
				return err
			}
		}
	}
}

// lifetime is the context a drain's application runs under: the one Run was
// started with, or context.Background() before Run starts.
func (p *IterationEvents) lifetime() context.Context {
	p.lifeMu.Lock()
	defer p.lifeMu.Unlock()
	if p.life == nil {
		return context.Background()
	}
	return p.life
}

// Run follows the log until ctx ends. It returns only an error of loading
// the cursor. ctx is the reader's lifetime: the applications of later drains
// run under it. Before it returns, Run waits for the application in flight,
// so a caller that waits for Run knows no application touches the store
// afterwards but one a later drain starts, which ends at once on the ended
// lifetime.
func (p *IterationEvents) Run(ctx context.Context) error {
	p.lifeMu.Lock()
	p.life = ctx
	p.lifeMu.Unlock()
	defer p.waitIdle()
	load := func() (int64, error) {
		if err := p.acquire(ctx); err != nil {
			return 0, err
		}
		defer p.release()
		if err := p.loadLocked(); err != nil {
			return 0, err
		}
		return p.applied, nil
	}
	handle := func(e modproto.Event) error {
		if err := p.acquire(ctx); err != nil {
			return err
		}
		defer p.release()
		return p.applyLocked(ctx, e)
	}
	save := func(seq int64) error {
		if err := p.acquire(ctx); err != nil {
			return err
		}
		defer p.release()
		return p.saveLocked(seq)
	}
	onExpired := func() error {
		p.logger().Warn("the iteration events expired before they were read; reconciling every Goal")
		if p.Resync != nil {
			p.Resync()
		}
		return nil
	}
	err := modkit.FollowEvents(ctx, p.Core, iterationEventTypes, load, handle, save, onExpired)
	if ctx.Err() != nil {
		return nil // stopped while it waited for the lock
	}
	return err
}

// acquire takes the reader's lock, or returns an error wrapping ctx.Err()
// when ctx ends first.
func (p *IterationEvents) acquire(ctx context.Context) error {
	p.lockOnce.Do(func() { p.lock = make(chan struct{}, 1) })
	select {
	case p.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the iteration events reader: %w", ctx.Err())
	}
}

// release frees the lock acquire took.
func (p *IterationEvents) release() { <-p.lock }

// waitIdle waits until no application holds the lock.
func (p *IterationEvents) waitIdle() {
	if err := p.acquire(context.Background()); err == nil {
		p.release()
	}
}

// loadLocked reads the saved cursor once.
func (p *IterationEvents) loadLocked() error {
	if p.loaded {
		return nil
	}
	seq, err := p.Cursor.EventCursor(iterationCursor)
	if err != nil {
		return err
	}
	p.applied, p.saved, p.loaded = seq, seq, true
	return nil
}

// applyLocked applies e unless an earlier read already did, then saves the
// cursor. When ctx ends inside End, the event is neither counted as applied
// nor saved.
func (p *IterationEvents) applyLocked(ctx context.Context, e modproto.Event) error {
	if e.Seq <= p.applied {
		return nil
	}
	if err := p.apply(ctx, e); err != nil {
		return err
	}
	p.applied = e.Seq
	return p.saveLocked(e.Seq)
}

// saveLocked stores seq when it is past the saved cursor.
func (p *IterationEvents) saveLocked(seq int64) error {
	if seq <= p.saved {
		return nil
	}
	if err := p.Cursor.SaveEventCursor(iterationCursor, seq); err != nil {
		return err
	}
	p.saved = seq
	p.applied = max(p.applied, seq)
	return nil
}

// apply runs the callbacks of one event. It returns an error only when ctx
// ended inside End.
func (p *IterationEvents) apply(ctx context.Context, e modproto.Event) error {
	switch e.Type {
	case modproto.EventIterationFinished:
		end, ok := iterationEnd(e)
		if !ok {
			break
		}
		if err := p.recordEnd(ctx, end); err != nil {
			return err
		}
		if p.Completed != nil {
			p.Completed(end.Agent, end.IterationID)
		}
		return nil
	case modproto.EventAgentChanged:
		var data modproto.AgentChanged
		if !decodeEvent(e, &data) {
			break
		}
		if p.Changed != nil {
			p.Changed()
		}
		return nil
	}
	p.logger().Warn("skip an iteration event of unknown shape", "seq", e.Seq, "type", e.Type, "agent", e.Agent)
	return nil
}

// recordEnd runs End and logs its error as the loop did: Debug when only the
// mail could not be reached (a close left to its intent, which the tasks
// worker runs once the core serves), Warn otherwise. It returns an error
// only when ctx ended.
func (p *IterationEvents) recordEnd(ctx context.Context, end tasks.IterationEnd) error {
	if p.End == nil {
		return nil
	}
	err := p.End(ctx, end)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	level := slog.LevelWarn
	if onlyMailUnreachable(err) {
		level = slog.LevelDebug
	}
	p.logger().Log(context.Background(), level, "record iteration end",
		"agent", end.Agent, "id", end.IterationID, "goal", end.GoalTaskKey, "err", err)
	return nil
}

func (p *IterationEvents) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// iterationEnd decodes an iteration.finished event; false for data of
// another shape: no agent, no iteration id or no readable finished_at. A
// missing or unreadable prepared_at gives a zero StartedAt.
func iterationEnd(e modproto.Event) (tasks.IterationEnd, bool) {
	var data modproto.IterationFinished
	if !decodeEvent(e, &data) || e.Agent == "" || data.Iteration == "" {
		return tasks.IterationEnd{}, false
	}
	finishedAt, err := time.Parse(time.RFC3339Nano, data.FinishedAt)
	if err != nil {
		return tasks.IterationEnd{}, false
	}
	var startedAt time.Time
	if data.PreparedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, data.PreparedAt); err == nil {
			startedAt = t
		}
	}
	return tasks.IterationEnd{
		Agent:        e.Agent,
		IterationID:  data.Iteration,
		GoalTaskKey:  data.FocusKey,
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
		HarnessError: data.FocusKey != "" && data.Status == iterationHarnessError,
	}, true
}

// decodeEvent decodes the data of e into v; false for data of another shape.
func decodeEvent(e modproto.Event, v any) bool {
	raw, err := json.Marshal(e.Data)
	if err != nil {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

// onlyMailUnreachable reports whether err, or every error it joins, is an
// unreachable core (tasks.MailUnreachable).
func onlyMailUnreachable(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		for _, e := range errs {
			if !onlyMailUnreachable(e) {
				return false
			}
		}
		return len(errs) > 0
	}
	return tasks.MailUnreachable(err)
}
