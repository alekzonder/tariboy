package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
)

// A close of letters that a task transaction decides cannot call the core
// inside that transaction: the core writes the letter on the one write
// connection. The transaction writes the close as an intent row instead, and
// the notification worker runs it through the Mailroom after the commit. A
// close is idempotent (it closes open letters only), so a row run twice, as
// after a crash between the call and the delete, closes nothing more.

// flushMailClosesLimit bounds the intents one pass reads.
const flushMailClosesLimit = 100

// enqueueMailCloseTx records a close to run after tx commits.
func enqueueMailCloseTx(ctx context.Context, tx *sql.Tx, req modproto.MailCloseRequest, now string) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO task_mail_close_outbox(request, created_at, next_attempt_at) VALUES (?, ?, ?)`,
		string(raw), now, now)
	return err
}

// mailCloseIntent is one due row of task_mail_close_outbox.
type mailCloseIntent struct {
	id       int64
	request  string
	attempts int
}

// FlushMailCloses runs the due closes in id order and returns how many ran.
// A row is deleted when its call succeeds, whatever it closed. A failed call
// counts an attempt and delays the row; the rows after it still run. A core
// that cannot be reached ends the pass without counting an attempt. The rows
// are read and the iterator closed before the first call.
func (s *TaskService) FlushMailCloses(ctx context.Context) (int, error) {
	now := s.clock().UTC()
	due, err := s.dueMailCloses(ctx, now)
	if err != nil {
		return 0, err
	}
	room := s.mailroom()
	ran := 0
	for _, intent := range due {
		var req modproto.MailCloseRequest
		callErr := json.Unmarshal([]byte(intent.request), &req)
		if callErr == nil {
			callCtx, cancel := MailContext(ctx)
			_, callErr = room.CloseMail(callCtx, req)
			cancel()
		}
		if modkit.IsUnreachable(callErr) {
			s.logger().Debug("task mail close deferred: core unreachable", "intent", intent.id, "err", callErr)
			return ran, nil
		}
		if err := ctx.Err(); err != nil {
			return ran, err
		}
		if callErr != nil {
			if err := s.backOffMailClose(ctx, intent, now, callErr); err != nil {
				return ran, err
			}
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM task_mail_close_outbox WHERE id = ?`, intent.id); err != nil {
			return ran, err
		}
		ran++
	}
	return ran, nil
}

// dueMailCloses reads the intents due at now, oldest first, and closes the
// iterator.
func (s *TaskService) dueMailCloses(ctx context.Context, now time.Time) ([]mailCloseIntent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, request, attempts FROM task_mail_close_outbox
		WHERE next_attempt_at <= ? ORDER BY id LIMIT ?`, store.FormatTime(now), flushMailClosesLimit)
	if err != nil {
		return nil, err
	}
	var due []mailCloseIntent
	for rows.Next() {
		var intent mailCloseIntent
		if err := rows.Scan(&intent.id, &intent.request, &intent.attempts); err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, intent)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return due, rows.Err()
}

// backOffMailClose records a failed call and delays the next one by
// 2^min(attempts, 8) seconds.
func (s *TaskService) backOffMailClose(ctx context.Context, intent mailCloseIntent, now time.Time, callErr error) error {
	attempts := intent.attempts + 1
	next := now.Add(time.Second * time.Duration(1<<min(attempts, 8)))
	if _, err := s.db.ExecContext(ctx, `
		UPDATE task_mail_close_outbox SET attempts = ?, next_attempt_at = ?, last_error = ? WHERE id = ?`,
		attempts, store.FormatTime(next), mailErrorText(callErr), intent.id); err != nil {
		return err
	}
	s.logger().Warn("task mail close failed", "intent", intent.id, "attempts", attempts, "err", callErr)
	return nil
}

// mailErrorText is the message of an answer of the core, or the error.
func mailErrorText(err error) string {
	var ce *modkit.CoreError
	if errors.As(err, &ce) && ce.Msg != "" {
		return ce.Msg
	}
	return err.Error()
}

// SetMailroom sets the mail service of the core Tasks closes and reads
// letters through. Without one every call fails as a core not ready yet.
func (s *TaskService) SetMailroom(room Mailroom) { s.mail = room }

// SetOutboxSignal sets the function Tasks calls after a commit that wrote a
// notification or a close. It must not block.
func (s *TaskService) SetOutboxSignal(signal func()) { s.outboxSignal = signal }

// mailroom is the Mailroom set, or one that answers modkit.ErrCoreNotReady.
func (s *core) mailroom() Mailroom {
	if s.mail == nil {
		return noMailroom{}
	}
	return s.mail
}

// noMailroom is the Mailroom of a service none was set on.
type noMailroom struct{}

func (noMailroom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, modkit.ErrCoreNotReady
}

func (noMailroom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}

func (noMailroom) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, modkit.ErrCoreNotReady
}
