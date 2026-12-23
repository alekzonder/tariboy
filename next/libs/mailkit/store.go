package mailkit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Store struct {
	policy      Policy
	db          *sql.DB
	iterationID string
}

// WithIteration binds outgoing sends and replies to a host-authenticated iteration.
func (s Store) WithIteration(id string) *Store {
	s.iterationID = id
	return &s
}

func Open(db *sql.DB) (*Store, error) {
	return OpenWithPolicy(db, DefaultPolicy())
}

func OpenWithPolicy(db *sql.DB, p Policy) (*Store, error) {
	if p == (Policy{}) {
		p = DefaultPolicy()
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if db == nil {
		return nil, errors.New("mailkit requires a database")
	}
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS mail_letters(
 id INTEGER PRIMARY KEY, root INTEGER, parent INTEGER NOT NULL,
 sender TEXT NOT NULL,recipient TEXT NOT NULL,subject TEXT NOT NULL,body TEXT NOT NULL,
 kind TEXT NOT NULL,status TEXT NOT NULL,is_read INTEGER NOT NULL DEFAULT 0,
 created INTEGER NOT NULL,deadline INTEGER,dedup TEXT,iteration_id TEXT NOT NULL,
 UNIQUE(sender,recipient,dedup));
 CREATE INDEX IF NOT EXISTS mail_inbox ON mail_letters(recipient,id);
 CREATE INDEX IF NOT EXISTS mail_sent ON mail_letters(sender,id);
 CREATE INDEX IF NOT EXISTS mail_thread ON mail_letters(coalesce(root,id));
 CREATE TABLE IF NOT EXISTS mail_outbox(letter INTEGER PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS mail_delivery(letter INTEGER PRIMARY KEY,run TEXT NOT NULL,attempts INTEGER NOT NULL,failures INTEGER NOT NULL DEFAULT 0,retry INTEGER);
 CREATE INDEX IF NOT EXISTS mail_run ON mail_delivery(run,letter);
 CREATE INDEX IF NOT EXISTS mail_open ON mail_letters(recipient,id) WHERE status='pending' OR (status='notice' AND is_read=0);
 CREATE INDEX IF NOT EXISTS mail_due ON mail_letters(deadline) WHERE status='pending';`)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, policy: p}, nil
}

// A supplied transaction belongs to the caller, including rollback on any error.
func within[T any](ctx context.Context, db *sql.DB, tx *sql.Tx, f func(*sql.Tx) (T, error)) (T, error) {
	if tx != nil {
		return f(tx)
	}
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	v, err := f(tx)
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return v, nil
}

const columns = "id,coalesce(root,id),parent,sender,recipient,subject,body,kind,status,is_read,created,deadline,iteration_id"

func scan(row interface{ Scan(...any) error }) (Letter, error) {
	var l Letter
	var created int64
	var due sql.NullInt64
	err := row.Scan(&l.ID, &l.Thread, &l.InReplyTo, &l.From, &l.To, &l.Subject, &l.Text, &l.Kind, &l.Status, &l.Read, &created, &due, &l.IterationID)
	if err != nil {
		return Letter{}, err
	}
	l.Created = time.Unix(0, created).UTC()
	if due.Valid {
		at := time.Unix(0, due.Int64).UTC()
		l.Deadline = &at
	}
	return l, nil
}

var ErrQueueFull = errors.New("agent mail queue full")
var ErrMessageTooLarge = errors.New("mail subject and text exceed message size limit")

var ErrTooLarge = errors.New("mail result exceeds size limit")

// Count the opening bracket once and a comma or closing bracket per letter.
func (s *Store) addSize(used int, l Letter) (int, error) {
	encoded, err := json.Marshal(l)
	if err != nil {
		return 0, err
	}
	used += len(encoded) + 1
	if int64(used) > s.policy.MaxResultSize {
		return 0, ErrTooLarge
	}
	return used, nil
}

func (s *Store) insert(ctx context.Context, tx *sql.Tx, l Letter, key string) (Letter, error) {
	var due any
	if l.Deadline != nil {
		due = l.Deadline.UnixNano()
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO mail_letters(root,parent,sender,recipient,subject,body,kind,status,created,deadline,dedup,iteration_id)
 VALUES(nullif(?,0),?,?,?,?,?,?,?,?,?,nullif(?,''),?)
 ON CONFLICT(sender,recipient,dedup) DO NOTHING RETURNING `+columns,
		l.Thread, l.InReplyTo, l.From, l.To, l.Subject, l.Text, l.Kind, l.Status, time.Now().UnixNano(), due, key, l.IterationID)
	result, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		result, err = scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE sender=? AND recipient=? AND dedup=?", l.From, l.To, key))
		result.Duplicate = err == nil
	}
	if err != nil || result.Duplicate {
		return result, err
	}
	if l.Kind != "deadline" && int64(len(l.Subject)+len(l.Text)) > s.policy.MaxMessageSize {
		return Letter{}, ErrMessageTooLarge
	}
	if strings.HasPrefix(l.To, "agent:") {
		var count int
		err = tx.QueryRowContext(ctx, "SELECT count(*) FROM mail_letters WHERE recipient=? AND (status='pending' OR (status='notice' AND is_read=0))", l.To).Scan(&count)
		if err == nil && count > s.policy.MaxQueueSize {
			return Letter{}, ErrQueueFull
		}
	}
	return result, err
}

func (s *Store) single(row *sql.Row) (Letter, error) {
	l, err := scan(row)
	if err == nil {
		_, err = s.addSize(1, l)
	}
	if err != nil {
		return Letter{}, err
	}
	return l, nil
}

func (s *Store) Read(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return s.single(tx.QueryRowContext(ctx, "UPDATE mail_letters SET is_read=1 WHERE id=? AND recipient=? RETURNING "+columns, id, as))
	})
}

func (s *Store) collect(rows *sql.Rows, err error, page bool) ([]Letter, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Letter{}
	used := 1
	for rows.Next() {
		l, err := scan(rows)
		if err != nil {
			return nil, err
		}
		if page {
			used, err = s.addSize(used, l)
			if errors.Is(err, ErrTooLarge) && len(out) > 0 {
				break
			}
			if err != nil {
				return nil, err
			}
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) List(ctx context.Context, tx *sql.Tx, as string, p ListParams) ([]Letter, error) {
	if !ValidAddress(as) || p.After < 0 || p.Thread < 0 || p.Sent && p.Thread != 0 {
		return nil, errors.New("invalid mailbox query")
	}
	filter, args := "recipient=?", []any{as}
	if p.Sent {
		filter = "sender=?"
	}
	if p.Thread != 0 {
		filter = "coalesce(root,id)=? AND (recipient=? OR sender=?)"
		args = []any{p.Thread, as, as}
	}
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]Letter, error) {
		rows, err := tx.QueryContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE "+filter+" AND id>? ORDER BY id LIMIT ?", append(args, p.After, s.policy.PageSize)...)
		return s.collect(rows, err, true)
	})
}

// Retire disconnects an address before reuse. Preserve the other party's
// history, including stable letter IDs, but prevent replies to a new owner.
func (s *Store) Retire(ctx context.Context, tx *sql.Tx, address string) error {
	if !ValidAddress(address) {
		return errors.New("invalid mailbox")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM mail_outbox WHERE letter IN (SELECT id FROM mail_letters WHERE sender=?)", address); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE mail_letters SET
 sender=CASE sender WHEN ?1 THEN ?2 ELSE sender END,
 recipient=CASE recipient WHEN ?1 THEN ?2 ELSE recipient END,
 status=CASE status WHEN 'pending' THEN 'closed' ELSE status END
 WHERE sender=?1 OR recipient=?1`, address, "retired:"+rand.Text())
	return err
}
