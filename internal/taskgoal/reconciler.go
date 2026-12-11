package taskgoal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	basestore "github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
)

const DefaultReconcileInterval = time.Minute

// SenderGoal is the sender of every Goal letter.
const SenderGoal = "system:goal"

// KindGoal is the kind of every Goal letter.
const KindGoal = "task.goal"

// unreachableRetry is how soon a pass runs again after the core could not be
// reached: the workers start before the core listens, and the first Goal
// letter after a start must not wait for the next tick.
const unreachableRetry = time.Second

// AgentProjection is the narrow core read the reconciler needs: agent views
// and both iteration-history shapes (recent rowid-DESC of any status, and
// terminal ended_at-DESC). The two history reads stay distinct.
type AgentProjection interface {
	Agent(context.Context, string) (modproto.AgentView, error)
	Agents(context.Context) ([]modproto.AgentView, error)
	RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error)
	TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error)
}

type ReconcilerConfig struct {
	Store *basestore.Store
	// Agents is the narrow core projection source; every view and history
	// read goes through it, before Reconciler.mu is taken.
	Agents AgentProjection
	// GoalStore is the shared Tasks-owned Goal store; nil builds one from
	// Store. The daemon passes its store so reconcile commits enqueue core
	// projection repairs on the same instance the worker watches.
	GoalStore *Store
	// Mail is the core's mail service, reached through the module API as
	// the tasks module.
	Mail     tasks.Mailroom
	Clock    func() time.Time
	Interval time.Duration
	Log      *slog.Logger
	// Audit returns the agent's audit log for the goal_redelivered event;
	// nil writes no event.
	Audit func(agent string) Recorder
	// AfterFunc arms the timer that wakes a pass when a Goal is due again
	// after a failed iteration; nil uses time.AfterFunc.
	AfterFunc func(time.Duration, func()) Stopper
	// Adopted is the customer adoption barrier: Reconcile (and the inline
	// completions) wait on it or their context before anything is sent.
	// Nil means no barrier.
	Adopted <-chan struct{}
	// BeforeReconcile, when set, runs before each full-scan pass (an empty
	// agent name) — never before a single-agent pass. Test-only seam: a
	// test holds full scans there while it changes task state without a
	// signal, so no pass can straddle the change.
	BeforeReconcile func()
}

type Reconciler struct {
	agents   AgentProjection
	store    *Store
	mail     tasks.Mailroom
	clock    func() time.Time
	interval time.Duration
	log      *slog.Logger
	signals  chan struct{}
	mu       sync.Mutex

	audit           func(agent string) Recorder
	afterFunc       func(time.Duration, func()) Stopper
	adopted         <-chan struct{}
	beforeReconcile func()
	// The one redelivery timer, armed for the earliest due date.
	timerMu  sync.Mutex
	timer    Stopper
	timerDue time.Time
	timerGen uint64
}

func NewReconciler(config ReconcilerConfig) *Reconciler {
	if config.Clock == nil {
		config.Clock = time.Now
	}
	if config.Interval <= 0 {
		config.Interval = DefaultReconcileInterval
	}
	if config.Log == nil {
		config.Log = slog.Default()
	}
	if config.AfterFunc == nil {
		config.AfterFunc = func(d time.Duration, fn func()) Stopper { return time.AfterFunc(d, fn) }
	}
	goalStore := config.GoalStore
	if goalStore == nil {
		goalStore = NewStore(config.Store)
	}
	return &Reconciler{
		agents: config.Agents, store: goalStore, mail: config.Mail,
		clock: config.Clock, interval: config.Interval, log: config.Log, signals: make(chan struct{}, 1),
		audit: config.Audit, afterFunc: config.AfterFunc, adopted: config.Adopted,
		beforeReconcile: config.BeforeReconcile,
	}
}

// waitAdopted waits for the customer adoption barrier or the end of ctx:
// no Goal path sends before the adoption has been applied. Every entry to
// a pass goes through it, so Run, signals and the inline completions
// cannot bypass it.
func (r *Reconciler) waitAdopted(ctx context.Context) error {
	if r.adopted == nil {
		return nil
	}
	select {
	case <-r.adopted:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Signal coalesces task and agent configuration changes into one prompt scan.
func (r *Reconciler) Signal() {
	select {
	case r.signals <- struct{}{}:
	default:
	}
}

// IterationCompleted sends the next durable wake after a terminal
// iteration, keyed by the stable iteration ID.
func (r *Reconciler) IterationCompleted(agentName, iterationID string) {
	r.logFailure(r.Reconcile(context.Background(), agentName, iterationID), "agent", agentName, "iteration", iterationID)
}

// goalWork is immutable preloaded reconcile work: one agent view and both
// history shapes, loaded before Reconciler.mu.
type goalWork struct {
	view        modproto.AgentView
	recent      []modproto.IterationView
	terminal    []modproto.IterationView
	iterationID string
}

// Prepare loads one agent view and both required histories. It runs before
// Reconciler.mu and makes no Tasks write and no core write.
func (r *Reconciler) Prepare(ctx context.Context, agentName, iterationID string) (goalWork, error) {
	if r.agents == nil {
		return goalWork{}, errors.New("task goal reconciliation has no agent projection")
	}
	if err := ctx.Err(); err != nil {
		return goalWork{}, err
	}
	view, err := r.agents.Agent(ctx, agentName)
	if err != nil {
		return goalWork{}, fmt.Errorf("get agent for task goals: %w", err)
	}
	return r.prepareView(ctx, view, iterationID)
}

func (r *Reconciler) prepareView(ctx context.Context, view modproto.AgentView, iterationID string) (goalWork, error) {
	recent, err := r.agents.RecentAgentIterations(ctx, view.Name)
	if err != nil {
		return goalWork{}, fmt.Errorf("read recent iterations for task goal %s: %w", view.Name, err)
	}
	terminal, err := r.agents.TerminalAgentIterations(ctx, view.Name)
	if err != nil {
		return goalWork{}, fmt.Errorf("read terminal iterations for task goal %s: %w", view.Name, err)
	}
	return goalWork{view: view, recent: recent, terminal: terminal, iterationID: iterationID}, nil
}

// Complete runs one prepared pass under Reconciler.mu, using only the
// preloaded views and histories for its core reads.
func (r *Reconciler) Complete(ctx context.Context, work goalWork) error {
	if err := r.waitAdopted(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.reconcileAgent(ctx, work)
	if modkit.IsUnreachable(err) {
		r.armRedelivery(r.clock().Add(unreachableRetry))
	}
	return err
}

// PrepareGoalConfigChange preloads the work for an agent.config_changed
// event and returns its completion: Reset clears any stale selection
// first; the event's enabled value then decides -- a disable stops there
// (clearing before any later send), an enable completes the reconcile,
// which selects from current tasks. Either error is returned so the
// caller holds its cursor and retries. The event value, not the preloaded
// view, decides: a drain may apply a disable whose view already shows a
// later re-enable.
//
// The single exception is a deleted agent: its preload answers 404
// not_found because the agent row (and its PhaseCore Goal row) is already
// gone, so nothing remains to reset. That case is logged here and returns
// a no-op completion, letting the caller advance its cursor instead of
// holding every later event behind a transition that can never apply.
// Every other error still holds.
func (r *Reconciler) PrepareGoalConfigChange(ctx context.Context, agentName string, enabled bool) (func() error, error) {
	work, err := r.Prepare(ctx, agentName, "")
	if err != nil {
		if modkit.IsNotFound(err) {
			r.log.Warn("skip the Goal configuration change of a deleted agent", "agent", agentName, "err", err)
			return func() error { return nil }, nil
		}
		return nil, err
	}
	return func() error {
		if err := r.waitAdopted(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.store.Reset(ctx, work.view); err != nil {
			return fmt.Errorf("reset task goal for %s: %w", work.view.Name, err)
		}
		if !enabled {
			return nil
		}
		err := r.reconcileAgent(ctx, work)
		if modkit.IsUnreachable(err) {
			r.armRedelivery(r.clock().Add(unreachableRetry))
		}
		return err
	}, nil
}

// logFailure logs a failed pass: at debug level when every failure of it is
// an unreachable core (a pass runs again in a second), as a warning
// otherwise.
func (r *Reconciler) logFailure(err error, args ...any) {
	if err == nil {
		return
	}
	args = append(args, "err", err)
	if onlyUnreachable(err) {
		r.log.Debug("task goal reconciliation deferred: core unreachable", args...)
		return
	}
	r.log.Warn("task goal reconciliation failed", args...)
}

// onlyUnreachable reports whether err is an unreachable core and nothing
// else: every error a join holds, at any depth, is unreachable. A pass that
// also failed for another reason is not only deferred.
func onlyUnreachable(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		for _, e := range errs {
			if !onlyUnreachable(e) {
				return false
			}
		}
		return len(errs) > 0
	}
	return modkit.IsUnreachable(err)
}

// Reconcile selects current goals and sends a Goal letter for each
// non-waiting selection.
// Empty agentName scans every agent; failures are joined so later agents still
// receive their wake. Every view and history is loaded before Reconciler.mu.
func (r *Reconciler) Reconcile(ctx context.Context, agentName, iterationID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.waitAdopted(ctx); err != nil {
		return err
	}
	if agentName == "" && r.beforeReconcile != nil {
		r.beforeReconcile()
	}
	if r.agents == nil {
		return errors.New("task goal reconciliation has no agent projection")
	}
	var views []modproto.AgentView
	var failures []error
	if agentName != "" {
		view, err := r.agents.Agent(ctx, agentName)
		if err != nil {
			failures = append(failures, fmt.Errorf("get agent for task goals: %w", err))
		} else {
			views = []modproto.AgentView{view}
		}
	} else {
		loaded, err := r.agents.Agents(ctx)
		if err != nil {
			failures = append(failures, fmt.Errorf("list agents for task goals: %w", err))
		} else {
			views = loaded
		}
	}

	works := make([]goalWork, 0, len(views))
	for _, view := range views {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		work, err := r.prepareView(ctx, view, iterationID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		works = append(works, work)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, work := range works {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := r.reconcileAgent(ctx, work); err != nil {
			failures = append(failures, err)
		}
	}
	err := errors.Join(failures...)
	if modkit.IsUnreachable(err) {
		r.armRedelivery(r.clock().Add(unreachableRetry))
	}
	return err
}

// reconcileAgent selects the agent's goal and sends its Goal letter when one
// is due. The selection's transaction has committed before the first call to
// the core. Caller holds Reconciler.mu.
func (r *Reconciler) reconcileAgent(ctx context.Context, work goalWork) error {
	view := work.view
	goal, err := r.store.ReconcileAgent(ctx, view, r.clock().UTC())
	if err != nil {
		return fmt.Errorf("reconcile task goal for %s: %w", view.Name, err)
	}
	if goal.TaskKey == "" || goal.Waiting {
		return nil
	}
	if handled, err := r.redeliver(ctx, work, goal); handled || err != nil {
		return err
	}
	allowed, err := r.store.GoalDeliveryAllowed(ctx, r.mail, view, r.clock().UTC())
	if err != nil {
		return fmt.Errorf("check task goal delivery for %s: %w", view.Name, err)
	}
	if !allowed {
		return nil
	}
	generation := work.iterationID
	if generation == "" {
		generation = latestTerminalIteration(work.terminal)
	} else {
		goal.Reason = "iteration_completed"
	}
	if err := r.send(ctx, goalLetter(goal, generation)); err != nil {
		return fmt.Errorf("send task goal for %s: %w", view.Name, err)
	}
	if err := r.store.MarkGoalDelivered(ctx, view, r.clock().UTC()); err != nil {
		return fmt.Errorf("record task goal delivery for %s: %w", view.Name, err)
	}
	return nil
}

// latestTerminalIteration is row zero of the terminal projection: the latest
// ended iteration, however many newer running rows recent holds.
func latestTerminalIteration(terminal []modproto.IterationView) string {
	if len(terminal) == 0 {
		return ""
	}
	return terminal[0].ID
}

// goalLetter is the request that wakes the agent for its Goal; its reply is
// the agent's report on it. task-goal: is a legacy key prefix of the tasks
// module, so the core stores the key as it is.
func goalLetter(goal Goal, iterationID string) modproto.MailSendRequest {
	return modproto.MailSendRequest{
		IdempotencyKey: fmt.Sprintf("task-goal:%s:%s:%d:%s", goal.Agent, goal.TaskKey, goal.Revision, iterationID),
		From:           SenderGoal,
		To:             "agent:" + goal.Agent,
		Kind:           KindGoal,
		Subject:        "Goal " + goal.TaskKey,
		Text:           fmt.Sprintf("Work your Goal %s (%s): read the Goal block of this prompt.", goal.TaskKey, goal.Reason),
		Data:           map[string]any{"task_key": goal.TaskKey, "reason": goal.Reason},
	}
}

// send sends a Goal letter with one bounded call to the core. A letter the
// core stored dead because the inbox is full counts as sent, as the mail
// service returned it before the move.
func (r *Reconciler) send(ctx context.Context, req modproto.MailSendRequest) error {
	ctx, cancel := tasks.MailContext(ctx)
	defer cancel()
	_, err := r.mail.SendMail(ctx, req)
	if _, dead := modkit.InboxFullLetter(err); dead {
		return nil
	}
	return err
}

// Run performs startup recovery, then reconciles on the bounded cadence and
// coalesced mutation signals until cancellation.
func (r *Reconciler) Run(ctx context.Context) {
	run := func() {
		if err := r.Reconcile(ctx, "", ""); ctx.Err() == nil {
			r.logFailure(err)
		}
	}
	run()
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	defer r.stopRedeliveryTimer()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		case <-r.signals:
			run()
		}
	}
}
