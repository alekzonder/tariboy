package tasks

import (
	"context"
	"database/sql"
)

// Only private /deliver has the core's ordered retry guarantee. Direct
// observations can carry a sequence for activation without advancing it.
type triggerDelivery struct {
	triggerID int64
	seq       int64
}

func (s *WorkflowEngine) triggerCandidates(ctx context.Context, queue string, deliverySeq int64) (*sql.Rows, error) {
	const candidates = `
		SELECT id, queue_prefix, pattern, correlation_key, action, created_by, created_at,
			created_after_sequence, activation_sequence_set
		FROM task_queue_workflow_triggers AS t WHERE enabled = 1 AND queue_prefix = ?`
	if deliverySeq == 0 {
		return s.db.QueryContext(ctx, candidates+" ORDER BY id", queue)
	}
	// Avoid loading a fresh workflow snapshot on a replay. Recheck under
	// the writer in case another delivery committed after this read.
	return s.db.QueryContext(ctx, candidates+`
		AND NOT EXISTS (
			SELECT 1 FROM trigger_delivery WHERE trigger_id = t.id AND last_applied_seq >= ?
		)
		ORDER BY id`, queue, deliverySeq)
}

// advance claims this letter in the same transaction as the trigger effect.
// A removed or disabled trigger, or a duplicate, needs no further work.
func (d triggerDelivery) advance(ctx context.Context, tx *sql.Tx, queue string) (bool, error) {
	result, err := tx.ExecContext(ctx, `
		INSERT INTO trigger_delivery(trigger_id, last_applied_seq)
		SELECT id, ? FROM task_queue_workflow_triggers WHERE id = ? AND queue_prefix = ? AND enabled = 1
		ON CONFLICT(trigger_id) DO UPDATE SET last_applied_seq = excluded.last_applied_seq
		WHERE excluded.last_applied_seq > trigger_delivery.last_applied_seq`, d.seq, d.triggerID, queue)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
