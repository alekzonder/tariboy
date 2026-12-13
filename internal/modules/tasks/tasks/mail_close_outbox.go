package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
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
	_, err := insertMailCloseTx(ctx, tx, req, now)
	return err
}

// insertMailCloseTx records a close to run after tx commits and returns its
// row id.
func insertMailCloseTx(ctx context.Context, tx *sql.Tx, req modproto.MailCloseRequest, now string) (int64, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO task_mail_close_outbox(request, created_at, next_attempt_at) VALUES (?, ?, ?)`,
		string(raw), now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// A close that names letters by id needs no send before it, so the command
// that wrote it runs it right after its commit: the customer who answered a
// question sees the letter closed when the command returns. The command
// collects the row ids its transaction wrote in an eagerCloses carried by its
// context (withEagerCloses), commits, and calls runEagerCloses before it
// signals the worker. The run takes at most EagerCloseTimeout, not the bound
// of a Mailroom call. A run that fails leaves the row to the worker; it
// counts no attempt and never fails the command. The worker may run the same
// row at the same time: the close is idempotent, and deleting or backing off
// a deleted row changes nothing.

type eagerClosesKey struct{}

// eagerCloses are the by-id close intents one transaction wrote.
type eagerCloses struct{ ids []int64 }

// withEagerCloses returns ctx carrying a new eagerCloses for the transaction
// a command is about to run.
func withEagerCloses(ctx context.Context) (context.Context, *eagerCloses) {
	e := &eagerCloses{}
	return context.WithValue(ctx, eagerClosesKey{}, e), e
}

// noteEagerClose records intent id in the eagerCloses of ctx, if any. Without
// one, the worker runs the intent.
func noteEagerClose(ctx context.Context, id int64) {
	if e, ok := ctx.Value(eagerClosesKey{}).(*eagerCloses); ok {
		e.ids = append(e.ids, id)
	}
}

// runEagerCloses runs, after the commit, the intents e collected; see
// runMailClosesNow.
func (s *core) runEagerCloses(ctx context.Context, e *eagerCloses) {
	runMailClosesNow(ctx, s.db, s.mailroom(), s.logger(), e.ids)
}

// runMailClosesNow runs only by-ID requests through room, all within
// EagerCloseTimeout, and deletes each one that succeeds. A row the worker
// already ran is skipped. A failure leaves the row as it is; an unreachable
// core or the end of the bound ends the run. No database handle is held
// across a call.
func runMailClosesNow(ctx context.Context, db *sql.DB, room Mailroom, log *slog.Logger, ids []int64) {
	deadline := time.Now().Add(eagerCloseTimeout)
	for _, id := range ids {
		if !time.Now().Before(deadline) {
			log.Debug("task mail closes left to the worker: bound reached", "intent", id)
			return
		}
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT request FROM task_mail_close_outbox WHERE id = ?`, id).Scan(&raw); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				log.Debug("task mail close left to the worker", "intent", id, "err", err)
			}
			continue
		}
		var req modproto.MailCloseRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil || len(req.IDs) == 0 {
			continue
		}
		callCtx, cancel := context.WithDeadline(ctx, deadline)
		_, err := room.CloseMail(callCtx, req)
		cancel()
		if err != nil {
			log.Debug("task mail close left to the worker", "intent", id, "err", err)
			if MailUnreachable(err) {
				return
			}
			continue
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM task_mail_close_outbox WHERE id = ?`, id); err != nil {
			log.Debug("task mail close ran; its row stays for the worker", "intent", id, "err", err)
		}
	}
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
		if MailUnreachable(callErr) {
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
		WHERE next_attempt_at <= ? ORDER BY id LIMIT ?`, modkit.FormatTime(now), flushMailClosesLimit)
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
		attempts, modkit.FormatTime(next), mailErrorText(callErr), intent.id); err != nil {
		return err
	}
	s.logger().Warn("task mail close failed", "intent", intent.id, "attempts", attempts, "err", callErr)
	return nil
}

// SetMailroom sets the mail service of the core Tasks closes and reads
// letters through. Without one every call fails as a core not ready yet.
func (s *TaskService) SetMailroom(room Mailroom) { s.mail = room }

// SetOutboxSignal sets the function Tasks calls after a commit that wrote a
// notification or a close. It must not block.
func (s *TaskService) SetOutboxSignal(signal func()) { s.outboxSignal = signal }

// mailroom is the Mailroom set, or one that answers errNoMailroom.
func (s *core) mailroom() Mailroom {
	if s.mail == nil {
		return noMailroom{}
	}
	return s.mail
}

// noMailroom is the Mailroom of a service none was set on.
type noMailroom struct{}

func (noMailroom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, errNoMailroom
}

func (noMailroom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, errNoMailroom
}

func (noMailroom) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, errNoMailroom
}

func (noMailroom) SetMailAddresses(context.Context, []string) error { return errNoMailroom }

func (noMailroom) AddMailAddress(context.Context, string) error { return errNoMailroom }

func (noMailroom) MailPosition(context.Context) (int64, error) { return 0, errNoMailroom }
