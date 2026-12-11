package taskgoal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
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

type ReconcilerConfig struct {
	Store *basestore.Store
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
}

type Reconciler struct {
	agents   *agent.Store
	store    *Store
	mail     tasks.Mailroom
	clock    func() time.Time
	interval time.Duration
	log      *slog.Logger
	signals  chan struct{}
	mu       sync.Mutex

	audit     func(agent string) Recorder
	afterFunc func(time.Duration, func()) Stopper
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
		agents: agent.NewStore(config.Store), store: goalStore, mail: config.Mail,
		clock: config.Clock, interval: config.Interval, log: config.Log, signals: make(chan struct{}, 1),
		audit: config.Audit, afterFunc: config.AfterFunc,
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
// receive their wake.
func (r *Reconciler) Reconcile(ctx context.Context, agentName, iterationID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var views []modproto.AgentView
	if agentName != "" {
		a, err := r.agents.Get(agentName)
		if err != nil {
			return fmt.Errorf("get agent for task goals: %w", err)
		}
		views = []modproto.AgentView{a.ModuleView()}
	} else {
		agents, err := r.agents.List()
		if err != nil {
			return fmt.Errorf("list agents for task goals: %w", err)
		}
		views = make([]modproto.AgentView, len(agents))
		for i := range agents {
			views[i] = agents[i].ModuleView()
		}
	}

	var failures []error
	for _, view := range views {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := r.reconcileAgent(ctx, view, iterationID); err != nil {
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
// the core.
func (r *Reconciler) reconcileAgent(ctx context.Context, view modproto.AgentView, iterationID string) error {
	goal, err := r.store.ReconcileAgent(ctx, view, r.clock().UTC())
	if err != nil {
		return fmt.Errorf("reconcile task goal for %s: %w", view.Name, err)
	}
	if goal.TaskKey == "" || goal.Waiting {
		return nil
	}
	if handled, err := r.redeliver(ctx, view, goal); handled || err != nil {
		return err
	}
	allowed, err := r.store.GoalDeliveryAllowed(ctx, r.mail, view, r.clock().UTC())
	if err != nil {
		return fmt.Errorf("check task goal delivery for %s: %w", view.Name, err)
	}
	if !allowed {
		return nil
	}
	generation := iterationID
	if generation == "" {
		generation, err = r.latestTerminalIteration(view.Name)
		if err != nil {
			return fmt.Errorf("read latest iteration for task goal %s: %w", view.Name, err)
		}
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

func (r *Reconciler) latestTerminalIteration(agentName string) (string, error) {
	var id string
	err := r.store.db.QueryRow(`SELECT id FROM iterations
		WHERE agent=? AND ended_at<>'' ORDER BY ended_at DESC, id DESC LIMIT 1`, agentName).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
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
