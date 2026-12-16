// Package scheduler owns agent calendars.
package scheduler

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/recurrence"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

//go:embed migrations/*.sql
var migrations embed.FS

var ErrNotFound = errors.New("not found")
var ErrInvalid = errors.New("invalid schedule")

type Schedule = schedulerproto.Schedule

// RecipientForChannel maps the channel of an older schedule call to the
// recipient the 0072 migration gives it: the service chat and the inbox of an
// agent become that agent, anything else the agent that owns the schedule.
func RecipientForChannel(agent, channel string) string {
	if name, ok := strings.CutPrefix(channel, "chat:service:"); ok && name != "" && !strings.Contains(name, ":") {
		return "agent:" + name
	}
	if rest, ok := strings.CutPrefix(channel, "agent:"); ok {
		if name, ok := strings.CutSuffix(rest, ":inbox"); ok && name != "" && !strings.Contains(name, ":") {
			return "agent:" + name
		}
	}
	return "agent:" + agent
}

type Store struct {
	db       *sql.DB
	clock    func() time.Time
	location *time.Location
}

func Open(workdir string, clock func() time.Time) (*Store, error) {
	if clock == nil {
		clock = time.Now
	}
	db, err := modkit.OpenDB(filepath.Join(workdir, "scheduler.db"), migrations, "migrations")
	if err != nil {
		return nil, err
	}
	return &Store{db: db, clock: clock, location: time.Local}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Add(sch Schedule) (Schedule, error) {
	now := s.clock().UTC()
	if sch.Agent == "" || sch.Incarnation == "" {
		return Schedule{}, ErrInvalid
	}
	next, err := computeNext(sch.Kind, sch.Spec, now)
	if err != nil {
		return Schedule{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if sch.MessageTemplate == "" {
		sch.MessageTemplate = "{}"
	}
	sch.NextFireAt, sch.Enabled, sch.CreatedAt = next, true, modkit.FormatTime(now)
	tx, err := s.db.Begin()
	if err != nil {
		return Schedule{}, err
	}
	defer tx.Rollback()
	// Keep the high-water mark across cancellation so retries cannot alias a new letter.
	// Numeric suffixes belong to migrated rows and independently allocated mail deadlines.
	prefix := "sch-" + sch.Agent + "-" + now.Format("20060102150405") + "-m"
	var seq int64
	err = tx.QueryRow(`INSERT INTO counters(prefix,seq)
 SELECT ?,coalesce(max(cast(substr(id,length(?)+1) AS INTEGER)),0)+1 FROM schedules
 WHERE agent=? AND substr(id,1,length(?))=?
 ON CONFLICT(prefix) DO UPDATE SET seq=max(seq+1,excluded.seq) RETURNING seq`,
		prefix, prefix, sch.Agent, prefix, prefix).Scan(&seq)
	if err != nil {
		return Schedule{}, err
	}
	sch.ID = fmt.Sprintf("%s%09d", prefix, seq)
	_, err = tx.Exec(`INSERT INTO schedules (`+columns+`) VALUES (?,?,?,?,?,?,?,?,?,?)`, sch.Agent, sch.Incarnation, sch.ID, sch.Kind, sch.Spec, sch.Recipient, sch.MessageTemplate, sch.NextFireAt, sch.Enabled, sch.CreatedAt)
	if err != nil {
		return Schedule{}, err
	}
	return sch, tx.Commit()
}

const columns = "agent,incarnation,id,kind,spec,recipient,message_template,next_fire_at,enabled,created_at"

func (s *Store) List(agent, incarnation string) ([]Schedule, error) {
	return s.query(`WHERE agent=? AND incarnation=? ORDER BY created_at,id`, agent, incarnation)
}

func (s *Store) DueBefore(t time.Time) ([]Schedule, error) {
	return s.query(`WHERE enabled=1 AND next_fire_at<=? ORDER BY next_fire_at,id`, modkit.FormatTime(t))
}

func (s *Store) query(where string, args ...any) ([]Schedule, error) {
	rows, err := s.db.Query("SELECT "+columns+" FROM schedules "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		var v Schedule
		if err := rows.Scan(&v.Agent, &v.Incarnation, &v.ID, &v.Kind, &v.Spec, &v.Recipient, &v.MessageTemplate, &v.NextFireAt, &v.Enabled, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) Cancel(agent, incarnation, id string) error {
	res, err := s.db.Exec("DELETE FROM schedules WHERE agent=? AND incarnation=? AND id=? AND phase NOT IN ('sending','run')", agent, incarnation, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		var exists bool
		if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM schedules WHERE agent=? AND incarnation=? AND id=?)", agent, incarnation, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errBusy
		}
		return ErrNotFound
	}
	return err
}

type Rule struct{ Agent, Incarnation, Text, Revision string }

func (s *Store) Rule(agent, incarnation string) (Rule, error) {
	r := Rule{Agent: agent, Incarnation: incarnation}
	err := s.db.QueryRow("SELECT spec,revision FROM rules WHERE agent=? AND incarnation=?", agent, incarnation).Scan(&r.Text, &r.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

func (s *Store) SetRule(agent, incarnation, text string) (Rule, error) {
	if agent == "" || incarnation == "" {
		return Rule{}, ErrInvalid
	}
	if text != "" {
		normalized, err := recurrence.NormalizeRRule(text, s.clock(), s.location)
		if err != nil {
			return Rule{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		text = normalized
	}
	r := Rule{Agent: agent, Incarnation: incarnation, Text: text}
	err := s.db.QueryRow(`INSERT INTO rules(agent,incarnation,spec) VALUES(?,?,?)
 ON CONFLICT(agent,incarnation) DO UPDATE SET spec=excluded.spec,revision=excluded.revision, phase='',held_at='',attempt='',at=''
 RETURNING revision`, agent, incarnation, text).Scan(&r.Revision)
	return r, err
}

// computeNext derives the first firing at/after now for a new schedule.
func computeNext(kind, spec string, now time.Time) (string, error) {
	switch kind {
	case "oneshot":
		t, err := modkit.ParseInputTime(spec)
		if err != nil {
			return "", fmt.Errorf("oneshot spec must be RFC 3339: %w", err)
		}
		return modkit.FormatTime(t), nil
	case "cron":
		cr, err := recurrence.ParseCron(spec)
		if err != nil {
			return "", err
		}
		next, ok := cr.Next(now) // first firing strictly after now
		if !ok {
			return "", fmt.Errorf("cron %q never fires", spec)
		}
		return modkit.FormatTime(next), nil
	default:
		return "", fmt.Errorf("schedule kind must be oneshot|cron, got %q", kind)
	}
}

// NextAfter recomputes a cron schedule's next firing (used by the scheduler).
func NextAfter(spec string, after time.Time) (string, bool) {
	cr, err := recurrence.ParseCron(spec)
	if err != nil {
		return "", false
	}
	next, ok := cr.Next(after)
	if !ok {
		return "", false
	}
	return modkit.FormatTime(next), true
}
