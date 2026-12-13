package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// iterationCursor is the name of the iteration reader's cursor in the event
// log.
const iterationCursor = "iteration"

// iterationEventTypes are the event types the iteration reader reads.
var iterationEventTypes = []string{modproto.EventIterationFinished, modproto.EventAgentChanged, modproto.EventAgentConfigChanged}

// iterationHarnessError is the status of an iteration whose harness could
// not run or died before it worked (agent.IterationHarnessError of the core).
const iterationHarnessError = "harness_error"

// EventCursor keeps where a reader of the event log stands: tasks.Service.
type EventCursor interface {
	EventCursor(name string) (int64, error)
	SaveEventCursor(name string, seq int64) error
}

// IterationEvents applies the events iteration.finished, agent.changed and
// agent.config_changed of the core's event log: the end of an iteration is
// recorded, then the Goal of that agent is reconciled and the workflow
// dispatcher woken; a change of an agent wakes the Goal reconciler and the
// dispatcher; a Goal configuration transition resets and re-selects under
// the rules of its completion. The cursor is kept under the name iteration.
//
// Run follows the log in the background; Drain applies what is pending now.
// Both share one cursor under one lock held across every application, so an
// event is applied once by this reader and in sequence order, whichever of
// them reads it. Each waits for the lock only while its context lasts.
//
// Preparation happens before that lock: Prepare loads every projection read
// it needs and returns a completion that uses only preloaded state. After
// acquiring the lock, the reader discards work prepared before another
// Run or Drain advanced the generation. The cursor skips events already
// applied by that other reader. The completion
// then runs under the lock in the End-to-completion-to-cursor-save order,
// and the generation advances only after the cursor save. There is no
// second cursor lock or sequencer.
//
// A drain's context bounds only its wait: the preparation and application
// run in a goroutine under the reader's lifetime. StartWorkers sets it
// before enabling drains. A standalone reader uses context.Background()
// until Run starts. The application can outlive the caller's wait.
// At most one application runs at a time; Run, before it returns, waits for
// the one in flight.
//
// The saved cursor only moves forward. An event whose save failed, or whose
// End saw the reader's lifetime end, is applied again by the next reader
// after a restart; recording the same end twice counts one idle iteration
// (tasks.RecordIterationEnd).
type IterationEvents struct {
	recovery *iterationRecovery
	goals    *GoalStore
	Core     modkit.Core
	Cursor   EventCursor
	// End records one iteration's end (tasks.Service.RecordIterationEnd).
	End func(context.Context, tasks.IterationEnd) error
	// PrepareEnd takes precedence for iteration.finished. Its captured
	// recipient and completion are discarded together on a generation change.
	PrepareEnd func(context.Context, modproto.Event) (*modproto.AgentView, func() error, error)
	// Prepare preloads one event's work before the application lock and
	// returns its completion, to run under the lock after End. generation
	// identifies the reader position at preparation time.
	// With neither preparation hook, Completed and Changed serve as
	// the completion.
	Prepare func(context.Context, modproto.Event, uint64) (func() error, error)
	// Completed runs after End for every finished iteration when both preparation
	// hooks are nil (legacy): the Goal reconcile of that agent, then the workflow
	// dispatcher's wake.
	Completed func(agent, iterationID string)
	// Changed runs for an agent.changed event when Prepare is nil
	// (legacy): the Goal reconciler's signal, then the workflow
	// dispatcher's wake.
	Changed func()
	// Resync runs after an expired cursor: one full Goal pass.
	Resync func()
	Log    *slog.Logger

	// lock is the reader's lock: a one-slot channel, so a wait for it can
	// end with its context. lockOnce makes it.
	lock     chan struct{}
	lockOnce sync.Once
	// life is the worker context set by StartWorkers or Run.
	lifeMu sync.Mutex
	life   context.Context
	loaded bool
	// applied is the last event applied; saved the last one stored. Both
	// are guarded by the lock; appliedSeq mirrors applied for reads that
	// prepare before the lock.
	applied, saved int64
	appliedSeq     atomic.Int64
	// Each successful event save and private sweep commit invalidates
	// preloads, including a sweep that retained the same cursor.
	generation atomic.Uint64
}

// Drain applies every event in the log after the cursor and returns after an
// empty read. Read failures and private recording failures hold progress.
// An error from End in shared mode is logged.
// Shared mode leaves expiry to Run. Private mode reconciles owners and
// drains retained events before returning.
//
// The preparation and application run in a goroutine under the reader's
// lifetime, not under ctx: preparation reads projections before the lock,
// then each application holds the lock. When ctx ends first, Drain returns
// an error wrapping ctx.Err() -- the lock-wait form while the goroutine has
// not taken the lock yet, the background form once it has -- and the
// application goes on, each event once and in order, the cursor saved after
// each; it logs an error it meets then. When the lifetime ends inside End,
// the event is not saved and the next reader applies it again.
func (p *IterationEvents) Drain(ctx context.Context) error {
	life := p.lifetime()
	if life == nil {
		life = context.Background()
	}
	return p.drain(ctx, life)
}

func (p *IterationEvents) drain(ctx, life context.Context) error {
	// mu orders the hand-off: the result goes to a Drain still waiting, or
	// to the log once it has left. done is buffered, so the goroutine never
	// waits for a reader. acquired is closed when the goroutine first
	// takes the lock.
	var mu sync.Mutex
	left := false
	done := make(chan error, 1)
	acquired := make(chan struct{})
	life, doneDrain, err := p.registerDrain(life)
	if err != nil {
		return err
	}
	go func() {
		if doneDrain != nil {
			defer doneDrain()
		}
		err := p.drainHeld(life, acquired)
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
	select {
	case <-acquired:
		return fmt.Errorf("apply the iteration events; they go on in the background: %w", ctx.Err())
	default:
		return fmt.Errorf("wait for the iteration events reader; they go on in the background: %w", ctx.Err())
	}
}

// drainHeld is the body of Drain: it loads the cursor under a brief lock,
// then reads with no wait and applies each event (preparation before the
// lock, application under it) until an empty read.
func (p *IterationEvents) drainHeld(ctx context.Context, acquired chan struct{}) error {
	if p.recovery != nil {
		for {
			empty, err := p.privateStep(ctx, 0, acquired, false)
			if err != nil || empty {
				return err
			}
		}
	}
	if err := p.acquire(ctx); err != nil {
		return err
	}
	signalAcquired(acquired)
	err := p.loadLocked()
	p.release()
	if err != nil {
		return err
	}
	for {
		events, err := p.Core.Events(ctx, p.appliedSeq.Load(), iterationEventTypes, 0)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for _, e := range events {
			if err := p.applyEvent(ctx, e); err != nil {
				return err
			}
		}
	}
}

func signalAcquired(acquired chan struct{}) {
	if acquired == nil {
		return
	}
	select {
	case <-acquired:
	default:
		close(acquired)
	}
}

func (p *IterationEvents) setLifetime(ctx context.Context) {
	p.lifeMu.Lock()
	p.life = ctx
	p.lifeMu.Unlock()
}

func (p *IterationEvents) lifetime() context.Context {
	p.lifeMu.Lock()
	defer p.lifeMu.Unlock()
	return p.life
}

// Run follows the log until ctx ends. A shared reader returns an initial
// load error. A private reader retries it. Later drains use ctx as the
// worker lifetime. Before it returns, Run waits for the application in flight,
// so a caller that waits for Run knows no application touches the store
// afterwards but one a later drain starts, which ends at once on the ended
// lifetime.
func (p *IterationEvents) Run(ctx context.Context) error {
	p.setLifetime(ctx)
	defer p.waitIdle()
	if p.recovery != nil {
		defer p.joinDrains()
		return p.runPrivate(ctx)
	}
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
		return p.applyEvent(ctx, e)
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

// loadLocked reads the saved cursor once and retries any outstanding save
// before the next request.
func (p *IterationEvents) loadLocked() error {
	if p.loaded {
		return p.flushLocked()
	}
	seq, err := p.Cursor.EventCursor(iterationCursor)
	if err != nil {
		return err
	}
	p.applied, p.saved, p.loaded = seq, seq, true
	p.appliedSeq.Store(seq)
	return nil
}

// prepareEvent builds one event's completion. With Prepare set it runs the
// caller's preload (every projection read) now, before the lock; without
// one it keeps the legacy Completed/Changed behaviour -- except for
// agent.config_changed, which a legacy reader cannot apply and so returns
// an error for, holding its cursor.
func (p *IterationEvents) prepareEvent(ctx context.Context, e modproto.Event, generation uint64) (func() error, error) {
	if p.Prepare != nil {
		return p.Prepare(ctx, e, generation)
	}
	switch e.Type {
	case modproto.EventIterationFinished:
		end, ok := iterationEnd(e)
		if !ok || p.Completed == nil {
			return func() error { return nil }, nil
		}
		return func() error {
			p.Completed(end.Agent, end.IterationID)
			return nil
		}, nil
	case modproto.EventAgentConfigChanged:
		// A legacy reader without Prepare cannot apply a Goal transition:
		// hold the cursor instead of silently skipping it through Changed.
		return nil, fmt.Errorf("apply %s event seq %d agent %q: no Prepare configured to apply the Goal transition", modproto.EventAgentConfigChanged, e.Seq, e.Agent)
	case modproto.EventAgentChanged:
		if p.Changed == nil {
			return func() error { return nil }, nil
		}
		return func() error {
			p.Changed()
			return nil
		}, nil
	}
	return func() error { return nil }, nil
}

type preparedEvent struct {
	captureErr error
	recipient  *modproto.AgentView
	complete   func() error
	err        error
}

// Defer even a capture error until the reader has checked the position.
// A finish still needs a sequenced close, accounting and dispatch.
func (p *IterationEvents) preload(ctx context.Context, e modproto.Event, generation uint64) (context.Context, preparedEvent, error) {
	var work preparedEvent
	captured, err := p.goals.captureEvent(ctx)
	if err != nil {
		if e.Type != modproto.EventIterationFinished || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ctx, work, err
		}
		work.captureErr = err
		return ctx, work, nil
	}
	if e.Type == modproto.EventIterationFinished && p.PrepareEnd != nil {
		work.recipient, work.complete, work.err = p.PrepareEnd(captured, e)
	} else {
		work.complete, work.err = p.prepareEvent(captured, e, generation)
	}
	return captured, work, nil
}

// applyEvent prepares e before the lock, then applies it under the lock:
// stale prepared work is discarded and reprepared when the generation
// advanced meanwhile, and an already-applied event is skipped by cursor.
// Cancellation, private recording errors and failed configuration work
// hold the cursor and generation for retry.
func (p *IterationEvents) applyEvent(ctx context.Context, e modproto.Event) error {
	return p.applyFrom(ctx, e, nil)
}

func (p *IterationEvents) applyFrom(ctx context.Context, e modproto.Event, pos *iterationPosition) error {
	for {
		generation := p.generation.Load()
		eventCtx, prepared, err := p.preload(ctx, e, generation)
		if err := p.acquire(ctx); err != nil {
			return err
		}
		if pos != nil && !p.currentLocked(*pos) {
			p.release()
			return errStaleIterationPage
		}
		if err := p.flushLocked(); err != nil {
			p.release()
			return err
		}
		if e.Seq <= p.applied {
			p.release()
			return nil
		}
		if p.generation.Load() != generation {
			p.release()
			continue
		}
		if err == nil {
			err = p.applyPreparedLocked(eventCtx, e, prepared)
		}
		if pos != nil {
			*pos = p.positionLocked()
			if errors.Is(err, errGoalRecoveryRequired) {
				p.invalidateLocked()
			}
		}
		p.release()
		return err
	}
}

// applyPreparedLocked runs End, then the prepared completion, then saves
// the cursor and advances the generation, all under the lock. Invalid
// transitions and unrecorded private finishes hold the cursor.
func (p *IterationEvents) applyPreparedLocked(ctx context.Context, e modproto.Event, prepared preparedEvent) error {
	complete, prepareErr := prepared.complete, prepared.err
	switch e.Type {
	case modproto.EventIterationFinished:
		end, ok := iterationEnd(e)
		if !ok {
			if prepared.captureErr != nil {
				return prepared.captureErr
			}
			p.logger().Warn("skip an iteration event of unknown shape", "seq", e.Seq, "type", e.Type, "agent", e.Agent)
			break
		}
		if err := p.finishLocked(ctx, e, end, prepared); err != nil {
			return err
		}
	case modproto.EventAgentChanged:
		var data modproto.AgentChanged
		if !decodeEvent(e, &data) {
			p.logger().Warn("skip an iteration event of unknown shape", "seq", e.Seq, "type", e.Type, "agent", e.Agent)
			break
		}
		p.logCompletionError(e, prepareErr, complete)
	case modproto.EventAgentConfigChanged:
		var data modproto.AgentConfigChanged
		if !decodeEvent(e, &data) {
			// Fail closed like every other config error: no cursor or
			// generation advance, so BeforeSync fails and the transition
			// is retried rather than silently skipped.
			return fmt.Errorf("decode %s event seq %d agent %q: malformed data", modproto.EventAgentConfigChanged, e.Seq, e.Agent)
		}
		if prepareErr != nil {
			return prepareErr
		}
		if complete != nil {
			if err := complete(); err != nil {
				return err
			}
		}
	case modproto.EventAgentCreated, modproto.EventAgentRemoved:
		// A private page containing these signals has already forced a sweep.
	default:
		p.logger().Warn("skip an iteration event of unknown shape", "seq", e.Seq, "type", e.Type, "agent", e.Agent)
	}
	p.applied = e.Seq
	p.appliedSeq.Store(e.Seq)
	return p.flushLocked()
}

func (p *IterationEvents) flushLocked() error {
	if p.applied <= p.saved {
		return nil
	}
	if err := p.saveLocked(p.applied); err != nil {
		return err
	}
	p.generation.Add(1)
	return nil
}

func (p *IterationEvents) finishLocked(ctx context.Context, e modproto.Event, end tasks.IterationEnd, prepared preparedEvent) error {
	end.Recipient = prepared.recipient
	if p.recovery != nil {
		p.recovery.goal.mu.Lock()
		defer p.recovery.goal.mu.Unlock()
	}
	if err := p.recordEnd(ctx, end); err != nil || prepared.captureErr != nil {
		if p.goals != nil && p.goals.private && p.Completed != nil {
			p.Completed(end.Agent, end.IterationID)
		}
		return errors.Join(prepared.captureErr, err)
	}
	if p.recovery == nil {
		p.logCompletionError(e, prepared.err, prepared.complete)
		return nil
	}
	if prepared.err != nil || prepared.complete == nil {
		return prepared.err
	}
	return prepared.complete()
}

// logCompletionError runs complete (unless preparation already failed) and
// logs either error: the log-and-advance rule of iteration.finished and
// agent.changed.
func (p *IterationEvents) logCompletionError(e modproto.Event, prepareErr error, complete func() error) {
	if prepareErr != nil {
		p.logger().Warn("prepare an iteration event", "seq", e.Seq, "type", e.Type, "agent", e.Agent, "err", prepareErr)
		return
	}
	if complete != nil {
		if err := complete(); err != nil {
			p.logger().Warn("complete an iteration event", "seq", e.Seq, "type", e.Type, "agent", e.Agent, "err", err)
		}
	}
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
	p.appliedSeq.Store(p.applied)
	return nil
}

// recordEnd runs End and logs its error as the loop did: Debug when only the
// mail could not be reached (a close left to its intent, which the tasks
// worker runs once the core serves), Warn otherwise. It returns an error
// when ctx ended or a private operation needs retry.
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
	if p.goals != nil && p.goals.private && !tasks.IterationCloseDeferred(err) {
		return err
	}
	return nil
}

func (p *IterationEvents) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// iterationEnd decodes an iteration.finished event; false for data of
// another shape: no positive sequence, no agent, no iteration id or no
// readable finished_at. Missing or unreadable prepared_at gives a zero StartedAt.
func iterationEnd(e modproto.Event) (tasks.IterationEnd, bool) {
	var data modproto.IterationFinished
	if e.Seq <= 0 || !decodeEvent(e, &data) || e.Agent == "" || data.Iteration == "" {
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
		SourceSeq:    e.Seq,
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
