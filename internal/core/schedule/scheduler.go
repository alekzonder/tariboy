package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/tidy"
)

// Sender is the slice of the mail service the scheduler needs: a send that
// writes only while guard, run in the same transaction, allows it.
type Sender interface {
	SendGuarded(mail.Letter, func(*sql.Tx) error) ([]mail.Letter, error)
}

// SenderSchedule is the sender of every letter a schedule fires.
const SenderSchedule = "system:schedule"

type Scheduler struct {
	store *Store
	pub   Sender
	log   *slog.Logger
	clock func() time.Time
	after func(time.Duration) <-chan time.Time
}

func NewScheduler(st *Store, pub Sender, log *slog.Logger,
	clock func() time.Time, after func(time.Duration) <-chan time.Time) *Scheduler {
	if clock == nil {
		clock = time.Now
	}
	if after == nil {
		after = time.After
	}
	return &Scheduler{store: st, pub: pub, log: log, clock: clock, after: after}
}

// Run fires due schedules once per second until ctx is done.
func (s *Scheduler) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.after(time.Second):
			if _, err := s.fireDue(s.clock()); err != nil {
				s.log.Error("scheduler tick", "err", err)
			}
		}
	}
}

// fireDue sends the letter of each due deadline and disables it in the mail transaction.
func (s *Scheduler) fireDue(now time.Time) (int, error) {
	due, err := s.store.DueBefore(now)
	if err != nil {
		return 0, err
	}
	fired := 0
	for _, sch := range due {
		if _, err := s.pub.SendGuarded(renderTemplate(sch), scheduleGuard(sch)); err != nil {
			if !errors.Is(err, mail.ErrGuardDenied) {
				s.log.Error("schedule send", "id", sch.ID, "err", err)
			}
			continue
		}
		fired++
	}
	return fired, nil
}

// scheduleGuard lets the letter through only while the schedule is still
// enabled at the firing it was read for, so a cancel racing the tick wins.
func scheduleGuard(sch Schedule) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE schedules SET enabled=0 WHERE id=? AND enabled=1 AND next_fire_at=? AND correlation_id<>'' AND correlation_id=?`, sch.ID, sch.NextFireAt, sch.CorrelationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return mail.ErrGuardDenied
		}
		return err
	}
}

// renderTemplate builds the letter of one firing from the schedule's message
// template {kind, subject, text, data, notice}. The older template field type
// names the kind when kind is absent, and an object subject is kept in data.
func renderTemplate(sch Schedule) mail.Letter {
	var tpl struct {
		Kind    string          `json:"kind"`
		Type    string          `json:"type"`
		Subject json.RawMessage `json:"subject"`
		Text    string          `json:"text"`
		Data    map[string]any  `json:"data"`
		Notice  bool            `json:"notice"`
	}
	tidy.Log(nil, "schedule message template is not valid JSON; using defaults", json.Unmarshal([]byte(sch.MessageTemplate), &tpl), "schedule", sch.ID)
	kind := tpl.Kind
	if kind == "" {
		kind = tpl.Type
	}
	if kind == "" {
		kind = "schedule.fire"
	}
	if tpl.Data == nil {
		tpl.Data = map[string]any{}
	}
	tpl.Data["schedule_id"] = sch.ID
	subject := ""
	if len(tpl.Subject) > 0 && json.Unmarshal(tpl.Subject, &subject) != nil {
		var obj map[string]any
		if json.Unmarshal(tpl.Subject, &obj) == nil && obj != nil {
			tpl.Data["subject"] = obj
		}
	}
	if subject == "" {
		subject = fmt.Sprintf("Schedule %s", sch.ID)
	}
	return mail.Letter{
		From: SenderSchedule, To: sch.Recipient, Subject: subject, Body: tpl.Text, Kind: kind,
		Data: tpl.Data, NeedsReply: !tpl.Notice,
		IdempotencyKey: "schedule:" + sch.ID + ":" + sch.NextFireAt,
	}
}
