package tasksmodule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// SenderTasks sends a notification whose causing principal is not known or
// can no longer send, such as a deleted agent.
const SenderTasks = "system:tasks"

// kindTaskQuestion is the notification that asks for an answer: a request,
// answered on the task. Every other notification is a notice.
const kindTaskQuestion = "task.question"

// Closer runs the close intents Tasks wrote: tasks.TaskService.
type Closer interface {
	FlushMailCloses(ctx context.Context) (int, error)
}

// QueueAddresses registers the task queues as mail addresses of the module:
// tasks.TaskService.
type QueueAddresses interface {
	SyncQueueAddresses(ctx context.Context) error
	RepairQueueAddresses(ctx context.Context) error
}

// Limits registers the task budgets as AI limits of the core:
// tasks.Service.
type Limits interface {
	SyncBudgetLimits(ctx context.Context) error
}

// Publisher sends task notifications as letters from the causing principal
// through the core module API.
type Publisher struct {
	db        *sql.DB
	mail      tasks.Mailroom
	clock     func() time.Time
	log       *slog.Logger
	closer    Closer
	addresses QueueAddresses
	limits    Limits
	// afterCloses runs after a pass ran at least one close intent.
	afterCloses func()
	// synced is closed once Run's start-up sync of the queue addresses and
	// the budget limits has ended, whatever its result.
	synced chan struct{}
	// wake makes Run pass at once; a buffer of one keeps Signal from
	// blocking and folds signals that arrive during a pass into one.
	wake chan struct{}
	// tick is the period of the passes Run makes without a signal.
	tick time.Duration
	// limitsDownSince is when the limits step of the passes began to find
	// the core unreachable, zero while it does not; limitsDownWarned is when
	// that outage was last logged at Warn. Only Flush uses them.
	limitsDownSince, limitsDownWarned time.Time
	// adopted is the customer adoption barrier: while it is open, Flush and
	// Run's start-up sync send nothing to the core.
	adopted   <-chan struct{}
	readiness *tasks.GoalReadiness
}

// limitsUnreachableWarn is how long the limits step of the passes finds the
// core unreachable without a line before Flush logs it at Warn, and how often
// it logs it again while that lasts. The step is retried on every pass, so a
// core that stays unreachable, or a PUT whose body is too large and so reads
// as a transport error, would otherwise never show.
const limitsUnreachableWarn = time.Minute

func NewPublisher(db *sql.DB, mailroom tasks.Mailroom, clock func() time.Time, log *slog.Logger) *Publisher {
	if clock == nil {
		clock = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{db: db, mail: mailroom, clock: clock, log: log, wake: make(chan struct{}, 1), tick: time.Second,
		synced: make(chan struct{})}
}

// SetQueueAddresses sets what registers the queue addresses: Run syncs them
// once at start, and each pass repairs them when a registration failed.
func (p *Publisher) SetQueueAddresses(a QueueAddresses) { p.addresses = a }

// SetLimits sets what registers the task budgets as AI limits of the core:
// Run syncs them at start, after the queue addresses, and each pass syncs
// them when a change marked them.
func (p *Publisher) SetLimits(l Limits) { p.limits = l }

// QueueAddressesSynced is closed once Run's start-up sync of the queue
// addresses and then of the budget limits has ended, also when it failed or
// there is nothing to sync.
func (p *Publisher) QueueAddressesSynced() <-chan struct{} { return p.synced }

// SetAdoptionBarrier sets the channel Flush (and Run's start-up sync) waits
// on before anything reaches the core: the customer follower's Adopted
// channel, closed once the initial customer adoption has been applied.
func (p *Publisher) SetAdoptionBarrier(adopted <-chan struct{}) { p.adopted = adopted }

// waitAdopted waits for the adoption barrier or the end of ctx.
func (p *Publisher) waitAdopted(ctx context.Context) error {
	if p.adopted == nil {
		return nil
	}
	select {
	case <-p.adopted:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetCloser sets what runs the close intents of Tasks after the sends of
// each pass.
func (p *Publisher) SetCloser(c Closer) { p.closer = c }

// SetAfterCloses sets what a pass calls after it ran at least one close
// intent: the daemon wakes the Goal reconciler, whose next Goal letter waits
// for the close of the open one.
func (p *Publisher) SetAfterCloses(fn func()) { p.afterCloses = fn }

// Signal wakes Run without waiting for the tick. It never blocks.
func (p *Publisher) Signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

type outboxRow struct {
	id      string
	channel string
	typ     string
	subject string
	text    string
	data    string
	attempt int
}

// Flush is one pass: it registers the queue addresses again when a
// registration failed, syncs the budget limits when a change marked them,
// sends the due notifications, then runs the due close intents, in this
// order and in this goroutine. A question an answer marked sent while this
// pass was sending it is a letter by the time the close intent of that
// answer runs, so the intent closes it. A pass that ran a close intent calls
// afterCloses. A core that cannot be reached leaves the addresses and the
// limits to the next pass without an error. Whatever the limits step
// returns, the pass goes on to send and close: a limits call that timed out
// says nothing of the sends, which the core may still answer. A set of
// limits the core refuses is in the pass's error, which Run logs at Warn
// (at most once a minute: SyncBudgetLimits delays the retry of a refused
// set); a limits step that has found the core unreachable for
// limitsUnreachableWarn or longer is logged at Warn, at most once per
// limitsUnreachableWarn.
func (p *Publisher) Flush(ctx context.Context) error {
	if err := p.waitAdopted(ctx); err != nil {
		return err
	}
	ctx, err := p.readiness.Admit(ctx)
	if err != nil {
		return err
	}
	if p.addresses != nil {
		if addrErr := p.addresses.RepairQueueAddresses(ctx); addrErr != nil && !tasks.MailUnreachable(addrErr) {
			err = fmt.Errorf("repair queue addresses: %w", addrErr)
		}
	}
	if p.limits != nil {
		limErr := p.limits.SyncBudgetLimits(ctx)
		p.noteLimitsUnreachable(limErr)
		if limErr != nil && !tasks.MailUnreachable(limErr) {
			err = errors.Join(err, fmt.Errorf("sync budget limits: %w", limErr))
		}
	}
	err = errors.Join(err, p.flushNotifications(ctx))
	if ctx.Err() != nil || p.closer == nil {
		return err
	}
	ran, closeErr := p.closer.FlushMailCloses(ctx)
	if closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	first := closeErr == nil && p.readiness.FinishCloses(ctx)
	if (first || ran > 0) && p.afterCloses != nil {
		p.afterCloses()
	}
	return err
}

// noteLimitsUnreachable follows the outage of the limits step with err, the
// step's result: an unreachable core starts or continues it, and once it has
// lasted limitsUnreachableWarn it is logged at Warn, again no sooner than
// limitsUnreachableWarn after the last line; any other result ends it.
func (p *Publisher) noteLimitsUnreachable(err error) {
	if err == nil || !tasks.MailUnreachable(err) {
		p.limitsDownSince, p.limitsDownWarned = time.Time{}, time.Time{}
		return
	}
	now := p.clock()
	if p.limitsDownSince.IsZero() {
		p.limitsDownSince = now
		return
	}
	if now.Sub(p.limitsDownSince) < limitsUnreachableWarn ||
		!p.limitsDownWarned.IsZero() && now.Sub(p.limitsDownWarned) < limitsUnreachableWarn {
		return
	}
	p.limitsDownWarned = now
	p.log.Warn("task budget limits not synced: the core cannot be reached",
		"err", err, "since", p.limitsDownSince.UTC().Format(time.RFC3339))
}

// flushNotifications sends the due outbox rows in order. The rows are read
// and the iterator closed before the first send: the core writes the letter
// on the one write connection. A core that cannot be reached ends the sends
// without counting an attempt; the next pass repeats them.
func (p *Publisher) flushNotifications(ctx context.Context) error {
	now := p.clock().UTC()
	pending, err := p.due(ctx, now)
	if err != nil {
		return err
	}
	for _, row := range pending {
		if err := p.readiness.Check(ctx); err != nil {
			return err
		}
		stop, err := p.publish(ctx, row, now)
		if err != nil || stop {
			return err
		}
	}
	return nil
}

// due reads the rows due at now, at most 100, and closes the iterator.
func (p *Publisher) due(ctx context.Context, now time.Time) ([]outboxRow, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT notification_id, channel, message_type, subject, text, data, attempts
		FROM task_notification_outbox
		WHERE published_at = '' AND next_attempt_at <= ?
		ORDER BY event_sequence, notification_id
		LIMIT 100`, modkit.FormatTime(now))
	if err != nil {
		return nil, err
	}
	var pending []outboxRow
	for rows.Next() {
		var row outboxRow
		if err := rows.Scan(&row.id, &row.channel, &row.typ, &row.subject,
			&row.text, &row.data, &row.attempt); err != nil {
			rows.Close()
			return nil, err
		}
		pending = append(pending, row)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return pending, rows.Err()
}

// publish sends one row and records the outcome; stop ends the pass.
func (p *Publisher) publish(ctx context.Context, row outboxRow, now time.Time) (stop bool, err error) {
	data := map[string]any{}
	modkit.WarnCleanup(p.log, "notification data is not valid JSON", json.Unmarshal([]byte(row.data), &data), "row", row.id)
	req := notificationRequest(row, data)
	res, publishErr := p.send(ctx, req)
	if senderRefused(publishErr) {
		req.From = SenderTasks
		res, publishErr = p.send(ctx, req)
	}
	if modkit.IsUnreachable(publishErr) {
		// Not an attempt: the core is not listening yet, or is down.
		p.log.Debug("task notification send deferred: core unreachable", "notification", row.id, "err", publishErr)
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if coreCode(publishErr) == "unknown_recipient" {
		// The recipient is gone (an agent deleted after the enqueue): a
		// retry cannot succeed, so the row is closed as failed.
		if _, err := p.db.ExecContext(ctx, `
			UPDATE task_notification_outbox
			SET attempts = attempts + 1, published_at = ?, last_error = ?
			WHERE notification_id = ? AND published_at = ''`,
			modkit.FormatTime(now), errText(publishErr), row.id); err != nil {
			return true, err
		}
		p.log.Warn("task notification dropped", "notification", row.id, "to", row.channel, "err", publishErr)
		return false, nil
	}
	letterID, publishErr := sentLetter(res, publishErr)
	if publishErr != nil {
		return false, p.backOff(ctx, row, now, publishErr)
	}
	_, err = p.db.ExecContext(ctx, `
		UPDATE task_notification_outbox
		SET attempts = attempts + 1, published_message = ?, published_at = ?,
		    last_error = ''
		WHERE notification_id = ? AND published_at = ''`,
		letterID, modkit.FormatTime(now), row.id)
	return err != nil, err
}

// send is one bounded call to the core.
func (p *Publisher) send(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	ctx, cancel := tasks.MailContext(ctx)
	defer cancel()
	if err := p.readiness.Check(ctx); err != nil {
		return modproto.MailSendResponse{}, err
	}
	return p.mail.SendMail(ctx, req)
}

// backOff records a failed attempt and delays the next one.
func (p *Publisher) backOff(ctx context.Context, row outboxRow, now time.Time, publishErr error) error {
	attempts := row.attempt + 1
	delay := time.Second * time.Duration(1<<min(attempts, 8))
	next := modkit.FormatTime(now.Add(delay))
	if _, err := p.db.ExecContext(ctx, `
		UPDATE task_notification_outbox
		SET attempts = ?, next_attempt_at = ?, last_error = ?
		WHERE notification_id = ? AND published_at = ''`,
		attempts, next, errText(publishErr), row.id); err != nil {
		return err
	}
	p.log.Warn("task notification send failed",
		"notification", row.id, "attempts", attempts, "err", publishErr)
	return nil
}

// sentLetter is the id of the letter a send wrote. A letter the core stored
// dead because the recipient's inbox is full counts as sent, as the mail
// service returned it before the move.
func sentLetter(res modproto.MailSendResponse, err error) (string, error) {
	if dead, ok := modkit.InboxFullLetter(err); ok {
		return dead.ID, nil
	}
	if err != nil {
		return "", err
	}
	if len(res.Letters) == 0 {
		return "", errors.New("the core answered no letter")
	}
	return res.Letters[0].ID, nil
}

// senderRefused reports whether the core refused the sender of a letter
// because the principal is gone (400 unknown_sender). The notification then
// goes from system:tasks. A sender the module may not send as (403
// forbidden) is not replaced: the row backs off, so the misconfiguration
// shows in last_error and the log.
func senderRefused(err error) bool {
	var ce *modkit.CoreError
	return errors.As(err, &ce) && ce.Status == http.StatusBadRequest && ce.Code == "unknown_sender"
}

// coreCode is the error code of an answer of the core, "" for any other
// error.
func coreCode(err error) string {
	var ce *modkit.CoreError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// errText is the text last_error keeps: the message of the core's answer,
// as the mail service's error read before the move, or the error itself.
func errText(err error) string {
	var ce *modkit.CoreError
	if errors.As(err, &ce) && ce.Msg != "" {
		return ce.Msg
	}
	return err.Error()
}

// notificationRequest is the letter of one outbox row: from the causing
// principal to the notified one, kept under the outbox id. A task.question
// is a request, answered on the task; every other notification is a notice.
func notificationRequest(row outboxRow, data map[string]any) modproto.MailSendRequest {
	from, _ := data["from"].(string)
	if from == "" {
		from = SenderTasks
	}
	key, _ := data["task_key"].(string)
	if title, _ := data["task_title"].(string); title != "" {
		key += ": " + title
	}
	return modproto.MailSendRequest{
		IdempotencyKey: row.id,
		From:           from,
		To:             row.channel,
		Kind:           row.typ,
		Subject:        notificationSubject(row.typ, key),
		Text:           row.text,
		Data:           data,
		Notice:         row.typ != kindTaskQuestion,
	}
}

func notificationSubject(kind, key string) string {
	switch kind {
	case "task.assigned":
		return "Assigned " + key
	case kindTaskQuestion:
		return "Question on " + key
	case "task.answered":
		return "Answer on " + key
	case "task.triage":
		return "Triage " + key
	}
	return kind + " " + key
}

// Run registers every queue address and the budget limits, retrying an
// unreachable core. It flushes immediately after registration and on
// every tick and Signal until ctx ends.
func (p *Publisher) Run(ctx context.Context) {
	p.syncQueueAddresses(ctx)
	modkit.WarnCleanup(p.log, "task notification flush failed", p.Flush(ctx))
	ticker := time.NewTicker(p.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-p.wake:
		}
		if ctx.Err() != nil {
			return
		}
		if err := p.Flush(ctx); err != nil {
			p.log.Warn("task notification outbox flush failed", "err", err)
		}
	}
}

// syncQueueAddresses is Run's start-up step: it syncs the queue addresses,
// then the budget limits, each waiting for a core that does not listen yet.
// A sync that fails leaves its set marked, so a later pass sends it again; a
// set the core refuses is logged and does not hold the step.
func (p *Publisher) syncQueueAddresses(ctx context.Context) {
	defer close(p.synced)
	// Nothing of the publisher reaches the core before the customer
	// adoption has been applied.
	if err := p.waitAdopted(ctx); err != nil {
		return
	}
	if p.addresses != nil {
		err := modkit.WaitForCore(ctx, p.addresses.SyncQueueAddresses)
		if err != nil && ctx.Err() == nil {
			p.log.Warn("register the task queue addresses", "err", err)
		}
	}
	if p.limits != nil {
		err := modkit.WaitForCore(ctx, p.limits.SyncBudgetLimits)
		if err != nil && ctx.Err() == nil {
			p.log.Warn("register the task budgets as AI limits", "err", err)
		}
	}
}
