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

// The reader holds both the application and reconcile locks from End through
// completion. Save the wake before dispatch, even if a history read failed.
// Only a failure to identify or record the recipient holds the cursor.
func (r *Reconciler) completePrivateEnd(ctx context.Context, e modproto.Event, view *modproto.AgentView, work *goalWork, preloadErr error) error {
	if view == nil {
		if modkit.IsNotFound(preloadErr) {
			return nil
		}
		if preloadErr == nil {
			return errors.New("missing private Goal recipient")
		}
		return preloadErr
	}
	if e.Seq <= view.EventAfter {
		return nil
	}
	if err := r.store.recordCompletion(ctx, *view, e); err != nil {
		return err
	}
	if preloadErr != nil {
		r.logFailure(preloadErr, "agent", view.Name)
		r.Signal()
		return nil
	}
	ctx, err := r.store.readiness.Admit(ctx)
	if err != nil || r.store.readiness.Delivery(ctx) != nil {
		return nil
	}
	if err := r.reconcileAgent(ctx, *work); err != nil {
		r.logFailure(err, "agent", view.Name)
		if modkit.IsUnreachable(err) {
			r.armRedelivery(r.clock().Add(unreachableRetry))
		}
	}
	return nil
}

// A later toggle can be pending. Check lifetime and epoch here, and require
// the fully applied revision at delivery.
func (s *GoalStore) recordCompletion(ctx context.Context, v modproto.AgentView, e modproto.Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.ownerRevisionTx(ctx, tx, v); err != nil {
		if errors.Is(err, tasks.ErrGoalLifetimeChanged) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, errGoalOwnerChanged) {
			return errors.Join(errGoalRecoveryRequired, err)
		}
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE goal_owners SET completion_seq=?,completion_id=? WHERE agent=? AND completion_seq<?`, e.Seq, e.Data["iteration"], v.Name, e.Seq); err != nil {
		return err
	}
	return tx.Commit()
}

// Every delivery path, including a full scan and a replayed enable, reads
// pending evidence under the reconcile lock before considering terminal history.
func (s *GoalStore) pendingCompletion(ctx context.Context, w *goalWork) error {
	tx, err := s.beginGoalTx(ctx, w.view, true)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	if err := tx.QueryRowContext(ctx, "SELECT completion_seq,completion_id FROM goal_owners WHERE agent=?", w.view.Name).Scan(&w.completionSeq, &id); err != nil {
		return err
	}
	if w.completionSeq != 0 {
		w.iterationID = id
	}
	return nil
}

// A lost confirmation can leave an open, closed or dead letter. The wire
// projection omits the key, so use the exact key filter and match the envelope.
// Preserve the original timestamp without auditing a new retry.
func (r *Reconciler) confirmCompletion(ctx context.Context, w goalWork, goal Goal) (bool, error) {
	req := goalLetter(goal, w.iterationID)
	letters, err := readGoalLetters(ctx, r.mail, modproto.MailLettersQuery{To: req.To, Kinds: []string{KindGoal}, State: "any", IdempotencyKey: req.IdempotencyKey, Limit: 1})
	if err != nil || len(letters) == 0 {
		return false, err
	}
	if len(letters) != 1 || !modkit.MatchesGoalLetter(req, letters[0], false) {
		return false, fmt.Errorf("invalid stored Goal for %s", w.view.Name)
	}
	at, err := modkit.ParseStoredTime(letters[0].CreatedAt)
	if err != nil {
		return false, err
	}
	return true, r.store.finishDelivery(ctx, w, at)
}

// Clear only the evidence this pass consumed. A zero time retires ineligible
// work without changing the last delivery time.
func (s *GoalStore) finishDelivery(ctx context.Context, w goalWork, at time.Time) error {
	if w.completionSeq == 0 {
		if at.IsZero() {
			return nil
		}
		return s.MarkGoalDelivered(ctx, w.view, at)
	}
	tx, err := s.beginGoalTx(ctx, w.view, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE goal_owners SET completion_seq=0,completion_id=''
 WHERE agent=? AND completion_seq=? AND completion_id=?`, w.view.Name, w.completionSeq, w.iterationID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(errGoalOwnerChanged, err)
	}
	if !at.IsZero() {
		if err := markDeliveryTx(ctx, tx, w.view, at); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if !at.IsZero() {
		s.enqueue(w.view.Name)
	}
	return nil
}

func markDeliveryTx(ctx context.Context, tx *sql.Tx, v modproto.AgentView, at time.Time) error {
	state, _, err := readGoalState(ctx, tx, v)
	if err != nil {
		return err
	}
	if state.LastDeliveryAt != "" {
		previous, err := modkit.ParseStoredTime(state.LastDeliveryAt)
		if err != nil || !at.After(previous) {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE task_agent_goals SET last_delivery_at=? WHERE agent=?", modkit.FormatTime(at), v.Name)
	return err
}
