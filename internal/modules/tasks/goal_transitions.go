package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

var errGoalRecoveryRequired = errors.New("private Goal history needs reconciliation")

// The current view may already reflect several later toggles. Only the
// current revision can publish, and only a missing Agent proves deletion.
func (r *Reconciler) prepareTransition(ctx context.Context, e modproto.Event) (func() error, error) {
	change, err := goalTransition(e)
	if err != nil {
		return nil, err
	}
	v, err := r.loadAgent(ctx, e.Agent)
	if modkit.IsNotFound(err) || err == nil && e.Seq <= v.EventAfter {
		return func() error { return nil }, nil
	}
	if err != nil {
		return nil, err
	}
	rev := change.GoalConfigRevision
	// Each revision flips the flag, so the distance fixes its parity.
	sameFlag := v.GoalConfigRevision%2 == rev%2
	if rev > v.GoalConfigRevision || (change.Enabled == v.GoalEnabled) != sameFlag {
		return nil, fmt.Errorf("contradictory Goal change for %s at sequence %d", e.Agent, e.Seq)
	}
	work := goalWork{view: v, ownerGeneration: tasks.CapturedGoalGeneration(ctx)}
	if change.Enabled && rev == v.GoalConfigRevision {
		work, err = r.prepareView(ctx, v, "")
		if err != nil {
			return nil, err
		}
	}
	return func() error { return r.completeTransition(ctx, work, change) }, nil
}

func (r *Reconciler) completeTransition(ctx context.Context, work goalWork, change modproto.AgentConfigChanged) error {
	if r.store.readiness == nil {
		if err := r.waitAdopted(ctx); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	goal, err := r.store.transition(ctx, work.view, change, r.clock().UTC())
	if err != nil || change.GoalConfigRevision != work.view.GoalConfigRevision {
		return err
	}
	ctx, err = r.store.readiness.Admit(ctx)
	if err != nil {
		return nil
	}
	r.store.enqueue(work.view.Name)
	if r.store.readiness.Delivery(ctx) != nil {
		return nil
	}
	err = r.deliverGoal(ctx, work, goal)
	if modkit.IsUnreachable(err) {
		r.armRedelivery(r.clock().Add(unreachableRetry))
	}
	return err
}

// Commit the selection with the revision. A failed delivery or cursor save
// can replay the event, but cannot undo a subsequent manual choice.
func (s *GoalStore) transition(ctx context.Context, v modproto.AgentView, change modproto.AgentConfigChanged, now time.Time) (Goal, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Goal{}, err
	}
	defer tx.Rollback()
	applied, err := s.ownerRevisionTx(ctx, tx, v)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, tasks.ErrGoalLifetimeChanged) || errors.Is(err, errGoalOwnerChanged) {
		return Goal{}, errors.Join(errGoalRecoveryRequired, err)
	}
	if err != nil {
		return Goal{}, err
	}
	rev := change.GoalConfigRevision
	switch {
	case applied > v.GoalConfigRevision || rev > applied+1:
		return Goal{}, errGoalRecoveryRequired
	case rev <= applied:
		if rev != v.GoalConfigRevision || !change.Enabled {
			return Goal{}, nil
		}
		return retrySelection(ctx, tx, v, now)
	}
	v.GoalConfigRevision, v.GoalEnabled = rev, change.Enabled
	goal, err := resetSelectionTx(ctx, tx, v, now)
	if err != nil {
		return Goal{}, err
	}
	return goal, tx.Commit()
}

func retrySelection(ctx context.Context, tx *sql.Tx, v modproto.AgentView, now time.Time) (Goal, error) {
	state, _, err := readGoalState(ctx, tx, v)
	if err != nil || state.CurrentTaskKey == "" {
		return Goal{}, err
	}
	goal, _, err := reconcileAgent(tx, v, state, now, false)
	if goal.TaskKey != state.CurrentTaskKey {
		return Goal{}, err
	}
	return goal, err
}

func resetSelectionTx(ctx context.Context, tx *sql.Tx, v modproto.AgentView, now time.Time) (Goal, error) {
	if err := ensureStateTx(ctx, tx, v); err != nil {
		return Goal{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE task_agent_goals SET current_task_key='' WHERE agent=?", v.Name); err != nil {
		return Goal{}, err
	}
	var goal Goal
	if v.GoalEnabled {
		var err error
		goal, _, err = reconcileAgent(tx, v, GoalState{}, now, true)
		if err != nil {
			return Goal{}, err
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE goal_owners SET applied_revision=? WHERE agent=?", v.GoalConfigRevision, v.Name)
	return goal, err
}
