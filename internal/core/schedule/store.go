package schedule

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
)

// seqWidth is the zero-pad width of the numeric suffix in a schedule id,
// chosen so ids sort lexicographically in (ts, seq) order.
const seqWidth = 9

type Schedule struct {
	ID    string
	Agent string
	Kind  string
	Spec  string
	// Recipient is the principal the schedule's letters go to.
	Recipient       string
	MessageTemplate string // JSON: {kind, subject, text, data, notice}
	NextFireAt      string // store.TimeLayout
	Enabled         bool
	CreatedAt       string
	// CorrelationID tags a request-deadline one-shot with the request letter's
	// id so the reply that closes the request cancels exactly that entry via
	// CancelTx.
	CorrelationID string
}

type Store struct {
	db    *sql.DB
	clock func() time.Time
}

func NewStore(s *store.Store, clock func() time.Time) *Store {
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: s.DB, clock: clock}
}

func (s *Store) addDeadline(tx *sql.Tx, sch Schedule) error {
	now := s.clock().UTC()
	id, err := nextScheduleID(tx, sch.Agent, now)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO schedules
		(id,agent,kind,spec,recipient,message_template,next_fire_at,enabled,created_at,correlation_id)
		VALUES (?,?,'oneshot',?,?,?,?,1,?,?)`, id, sch.Agent, sch.Spec, sch.Recipient, sch.MessageTemplate, sch.Spec, store.FormatTime(now), sch.CorrelationID)
	return err
}

// nextScheduleID derives a collision-safe, (ts, seq)-sortable id of the form
// sch-<agent>-<yyyymmddhhmmss>-<zero-padded seq>. The seq is MAX(existing seq
// for this agent+second)+1, computed inside the caller's tx. This mirrors
// bus.nextMessageID: using MAX (not COUNT) means pruning the oldest rows can
// never make a future seq collide with a survivor, and matching the prefix
// with substr (not LIKE) means agent names containing '_'/'%' cannot
// over-match.
func nextScheduleID(x *sql.Tx, agent string, now time.Time) (string, error) {
	prefix := "sch-" + agent + "-" + now.UTC().Format("20060102150405") + "-"
	var maxSeq int64
	if err := x.QueryRow(`SELECT COALESCE(MAX(CAST(substr(id, ?) AS INTEGER)), 0)
		FROM schedules WHERE agent = ? AND substr(id, 1, ?) = ?`,
		len(prefix)+1, agent, len(prefix), prefix).Scan(&maxSeq); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%0*d", prefix, seqWidth, maxSeq+1), nil
}

func (s *Store) List(agent string) ([]Schedule, error) {
	rows, err := s.db.Query(`SELECT id, agent, kind, spec, recipient, message_template, next_fire_at, enabled, created_at, correlation_id
		FROM schedules WHERE correlation_id<>'' AND agent=? ORDER BY created_at, id`, agent)
	if err != nil {
		return nil, err
	}
	return scanSchedules(rows)
}

func (s *Store) cancelDeadline(o schedulerproto.Owner, id string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM schedules WHERE id=? AND agent=? AND correlation_id<>''
		AND EXISTS(SELECT 1 FROM agent_identities WHERE name=? AND incarnation=?)`, id, o.Agent, o.Agent, o.Incarnation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DueBefore returns enabled schedules whose next_fire_at is <= t.
func (s *Store) DueBefore(t time.Time) ([]Schedule, error) {
	rows, err := s.db.Query(`SELECT id, agent, kind, spec, recipient, message_template, next_fire_at, enabled, created_at, correlation_id
		FROM schedules WHERE correlation_id<>'' AND enabled=1 AND next_fire_at<=? ORDER BY next_fire_at, id`,
		store.FormatTime(t))
	if err != nil {
		return nil, err
	}
	return scanSchedules(rows)
}

func scanSchedules(rows *sql.Rows) ([]Schedule, error) {
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		var sch Schedule
		var enabled int
		if err := rows.Scan(&sch.ID, &sch.Agent, &sch.Kind, &sch.Spec, &sch.Recipient,
			&sch.MessageTemplate, &sch.NextFireAt, &enabled, &sch.CreatedAt, &sch.CorrelationID); err != nil {
			return nil, err
		}
		sch.Enabled = enabled != 0
		out = append(out, sch)
	}
	return out, rows.Err()
}
