package mailkit

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Store struct{ db *sql.DB }

func Open(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("mailkit requires a database")
	}
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS mail_letters(
 id INTEGER PRIMARY KEY, root INTEGER, parent INTEGER NOT NULL,
 sender TEXT NOT NULL,recipient TEXT NOT NULL,subject TEXT NOT NULL,body TEXT NOT NULL,
 kind TEXT NOT NULL,status TEXT NOT NULL,is_read INTEGER NOT NULL DEFAULT 0,
 created INTEGER NOT NULL,deadline INTEGER,dedup TEXT,
 UNIQUE(sender,recipient,dedup));
 CREATE INDEX IF NOT EXISTS mail_inbox ON mail_letters(recipient,id);
 CREATE INDEX IF NOT EXISTS mail_sent ON mail_letters(sender,id);
 CREATE INDEX IF NOT EXISTS mail_thread ON mail_letters(coalesce(root,id));
 CREATE INDEX IF NOT EXISTS mail_due ON mail_letters(deadline) WHERE status='pending';`)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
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

const columns = "id,coalesce(root,id),parent,sender,recipient,subject,body,kind,status,is_read,created,deadline"

func scan(row interface{ Scan(...any) error }) (Letter, error) {
	var l Letter
	var created int64
	var due sql.NullInt64
	err := row.Scan(&l.ID, &l.Thread, &l.InReplyTo, &l.From, &l.To, &l.Subject, &l.Text, &l.Kind, &l.Status, &l.Read, &created, &due)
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

func insert(ctx context.Context, tx *sql.Tx, l Letter, key string) (Letter, error) {
	var due any
	if l.Deadline != nil {
		due = l.Deadline.UnixNano()
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO mail_letters(root,parent,sender,recipient,subject,body,kind,status,created,deadline,dedup)
 VALUES(nullif(?,0),?,?,?,?,?,?,?,?,?,nullif(?,''))
 ON CONFLICT(sender,recipient,dedup) DO NOTHING RETURNING `+columns,
		l.Thread, l.InReplyTo, l.From, l.To, l.Subject, l.Text, l.Kind, l.Status, time.Now().UnixNano(), due, key)
	result, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		result, err = scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE sender=? AND recipient=? AND dedup=?", l.From, l.To, key))
		result.Duplicate = err == nil
	}
	return result, err
}

func (s *Store) Read(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return scan(tx.QueryRowContext(ctx, "UPDATE mail_letters SET is_read=1 WHERE id=? AND recipient=? RETURNING "+columns, id, as))
	})
}

func collect(rows *sql.Rows, err error) ([]Letter, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Letter{}
	for rows.Next() {
		l, err := scan(rows)
		if err != nil {
			return nil, err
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
		return collect(tx.QueryContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE "+filter+" AND id>? ORDER BY id LIMIT 100", append(args, p.After)...))
	})
}
