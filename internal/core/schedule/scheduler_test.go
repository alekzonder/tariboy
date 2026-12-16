package schedule

import (
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	basestore "github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

// agentsDirectory knows a fixed set of agents and nothing else.
type agentsDirectory map[string]bool

func (d agentsDirectory) AgentExists(name string) (bool, error) { return d[name], nil }
func (agentsDirectory) InboxCap(string) (int, error)            { return 0, nil }
func (agentsDirectory) CustomerLogin() string                   { return "customer" }
func (agentsDirectory) PluginInstalled(string) (bool, error)    { return false, nil }
func (d agentsDirectory) PluginReceivesMail(name string) (bool, error) {
	return d.PluginInstalled(name)
}
func (agentsDirectory) GroupMembers(string) ([]string, bool, error) { return nil, false, nil }

func newMail(st *basestore.Store, clock func() time.Time, agents ...string) *mail.Mail {
	dir := agentsDirectory{}
	for _, a := range agents {
		dir[a] = true
	}
	return mail.New(st, clock, dir)
}

func TestSchedulerRetrySendsOnce(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	m := newMail(db, func() time.Time { return now }, "smoke")
	st := NewStore(db, func() time.Time { return now })
	if _, err := armTestDeadline(st, "smoke", "request", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`CREATE TRIGGER fail_schedule_mark BEFORE UPDATE ON schedules BEGIN SELECT RAISE(ABORT, 'fail'); END`); err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(st, m, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now }, nil)
	_, _ = scheduler.fireDue(now.Add(2 * time.Minute))
	if n, err := m.OpenCount("smoke"); err != nil || n != 0 {
		t.Fatalf("failed mark committed letter: %d %v", n, err)
	}
	if _, err := db.DB.Exec(`DROP TRIGGER fail_schedule_mark`); err != nil {
		t.Fatal(err)
	}
	_, _ = scheduler.fireDue(now.Add(2 * time.Minute))
	if n, err := m.OpenCount("smoke"); err != nil || n != 1 {
		t.Fatalf("scheduled retry left %d open letters, err=%v; want 1", n, err)
	}
}

// cancelingSender cancels the schedule between the tick's read and its send.
type cancelingSender struct {
	m      *mail.Mail
	cancel func()
}

func (p *cancelingSender) SendGuarded(l mail.Letter, guard func(*sql.Tx) error) ([]mail.Letter, error) {
	p.cancel()
	return p.m.SendGuarded(l, guard)
}

func TestSchedulerDoesNotSendStaleCancelledSchedule(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	m := newMail(db, func() time.Time { return now }, "smoke")
	st := NewStore(db, func() time.Time { return now })
	sch, err := armTestDeadline(st, "smoke", "request", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	pub := &cancelingSender{m: m, cancel: func() { _ = cancelTestDeadline(st, sch.CorrelationID) }}
	scheduler := NewScheduler(st, pub, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now }, nil)
	if n, err := scheduler.fireDue(now.Add(2 * time.Minute)); err != nil || n != 0 {
		t.Fatalf("cancelled schedule fired: n=%d err=%v", n, err)
	}
	if n, err := m.OpenCount("smoke"); err != nil || n != 0 {
		t.Fatalf("cancelled schedule sent %d letters, err=%v", n, err)
	}
}
