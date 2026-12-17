package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func appendEventTx(
	ctx context.Context,
	tx *sql.Tx,
	task Task,
	kind string,
	actor Actor,
	payload map[string]any,
	now string,
) (int64, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_events(
			event_id, task_id, queue_prefix, kind, actor, task_revision, payload, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("te"), task.ID, task.Queue, kind, actor.Principal, task.Revision, string(raw), now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func appendQueueEventTx(
	ctx context.Context,
	tx *sql.Tx,
	queue Queue,
	kind string,
	actor Actor,
	payload map[string]any,
	now string,
) (int64, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_events(
			event_id, task_id, queue_prefix, kind, actor, task_revision, payload, created_at
		) VALUES (?, NULL, ?, ?, ?, ?, ?, ?)`,
		newID("te"), queue.Prefix, kind, actor.Principal, queue.Revision, string(raw), now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// notificationRecipient is the mail recipient of a notification to
// principal: an agent or the customer. Anyone else gets none.
func notificationRecipient(principal string) string {
	if strings.HasPrefix(principal, "agent:") || strings.HasPrefix(principal, "user:") {
		return principal
	}
	return ""
}

func enqueueNotificationTx(
	ctx context.Context,
	tx *sql.Tx,
	sequence int64,
	principal string,
	from string,
	typ string,
	task Task,
	text string,
	now string,
) error {
	recipient := notificationRecipient(principal)
	if recipient == "" {
		return nil
	}
	notificationID := newID("tn")
	subject, _ := json.Marshal(map[string]any{
		"notification_id": notificationID,
		"task_key":        task.Key,
		"event_sequence":  sequence,
	})
	// from is the principal that caused the notification; the letter is sent
	// from it.
	data, _ := json.Marshal(map[string]any{
		"task_key":        task.Key,
		"task_title":      task.Title,
		"queue":           task.Queue,
		"principal":       principal,
		"from":            from,
		"notification_id": notificationID,
	})
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_notification_outbox(
			notification_id, event_sequence, channel, message_type, subject, text,
			data, next_attempt_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		notificationID, sequence, recipient, typ, string(subject), text, string(data), now); err != nil {
		return err
	}
	return nil
}

// kindTaskQuestion is the letter kind of a question asked on a task.
const kindTaskQuestion = "task.question"

// closeQuestionIDsPerIntent bounds the letter ids one close intent names.
const closeQuestionIDsPerIntent = 500

// closeQuestionLettersTx closes the task.question letters askers sent
// recipient about task, once their questions are answered on the task, and
// marks the question notifications not sent yet as sent, so an answered
// question never arrives as an open letter. The close runs after the commit:
// the transaction writes intents the notification worker runs. They name
// letters exactly, so a question enqueued later, even in this transaction, is
// never closed by them:
//   - the letters already sent, by the ids their outbox rows recorded; a row
//     is not filtered by channel, which a customer login rename leaves behind
//     while the letter's recipient follows it, so the core checks recipient;
//   - for each row marked here, the letter a pass that already read the row
//     may still send, by its notification id. The worker sends before it
//     closes in one pass, so such a letter exists when its intent runs.
func closeQuestionLettersTx(ctx context.Context, tx *sql.Tx, task Task, recipient string, askers []string, note, now string) error {
	if len(askers) == 0 {
		return nil
	}
	if err := closeDeliveredQuestionsTx(ctx, tx, task, recipient, askers, note, now); err != nil {
		return err
	}
	inFlight, err := questionRowsTx(ctx, tx, `SELECT notification_id`, `published_at = '' AND channel = ?`,
		task, askers, recipient)
	if err != nil {
		return err
	}
	for _, id := range inFlight {
		if err := enqueueMailCloseTx(ctx, tx, modproto.MailCloseRequest{
			Kinds: []string{kindTaskQuestion},
			To:    recipient,
			Data:  map[string]string{"task_key": task.Key, "notification_id": id},
			Note:  note,
		}, now); err != nil {
			return err
		}
	}
	for _, asker := range askers {
		if _, err := tx.ExecContext(ctx, `
			UPDATE task_notification_outbox SET published_at = ?, last_error = 'answered before delivery'
			WHERE published_at = '' AND message_type = 'task.question' AND channel = ?
			AND json_extract(data, '$.task_key') = ? AND json_extract(data, '$.from') = ?`,
			now, recipient, task.Key, asker); err != nil {
			return err
		}
	}
	return nil
}

// closeDeliveredQuestionsTx writes the intents that close the question
// letters askers' notifications about task were delivered as, by letter id,
// in the order the notifications were enqueued.
func closeDeliveredQuestionsTx(ctx context.Context, tx *sql.Tx, task Task, recipient string, askers []string, note, now string) error {
	// An empty asker matched no letter before; it names none here either.
	askers = slices.DeleteFunc(slices.Clone(askers), func(a string) bool { return a == "" })
	if len(askers) == 0 {
		return nil
	}
	ids, err := questionRowsTx(ctx, tx, `SELECT published_message`, `published_message <> ''`, task, askers)
	if err != nil {
		return err
	}
	for chunk := range slices.Chunk(ids, closeQuestionIDsPerIntent) {
		id, err := insertMailCloseTx(ctx, tx, modproto.MailCloseRequest{
			IDs: chunk, Kinds: []string{kindTaskQuestion}, To: recipient, Note: note,
		}, now)
		if err != nil {
			return err
		}
		// A by-id close needs no send before it: the command runs it right
		// after its commit (runEagerCloses).
		noteEagerClose(ctx, id)
	}
	return nil
}

// questionRowsSQL is the statement of questionRowsTx for askers askers. The
// task key term is the expression of idx_task_outbox_question_task (0085),
// which the statement searches by.
func questionRowsSQL(selectSQL, cond string, askers int) string {
	return selectSQL + ` FROM task_notification_outbox
		WHERE message_type = 'task.question' AND json_extract(data, '$.task_key') = ? AND ` + cond + `
		AND json_extract(data, '$.from') IN (` + strings.TrimSuffix(strings.Repeat("?, ", askers), ", ") + `)
		ORDER BY event_sequence, notification_id`
}

// questionRowsTx returns the column selectSQL names of the task.question
// notification rows about task from askers that also meet cond, in the order
// they were enqueued. condArgs are the arguments of cond.
func questionRowsTx(ctx context.Context, tx *sql.Tx, selectSQL, cond string, task Task, askers []string, condArgs ...any) ([]string, error) {
	args := append([]any{task.Key}, condArgs...)
	for _, a := range askers {
		args = append(args, a)
	}
	rows, err := tx.QueryContext(ctx, questionRowsSQL(selectSQL, cond, len(askers)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
