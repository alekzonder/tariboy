package mailkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/google/uuid"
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
	if err := migrate(db); err != nil {
		return nil, err
	}
	return &Store{db: db, policy: p}, nil
}

// A supplied transaction belongs to the caller, including rollback on any error.
func within[T any](ctx context.Context, db *sql.DB, tx *sql.Tx, f func(*goqu.TxDatabase) (T, error)) (T, error) {
	if tx != nil {
		return f(goqu.NewTx("sqlite3", tx))
	}
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	v, err := f(goqu.NewTx("sqlite3", tx))
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return v, nil
}

// goqu's sqlite3 dialect disables RETURNING and window functions. Its default
// dialect emits both with SQLite-compatible placeholders.
const returningDialect = "default"

var thread = goqu.COALESCE(goqu.C("root"), goqu.C("id"))
var columns = []any{"id", thread, "parent", "sender", "recipient", "subject", "body", "kind", "status", "is_read", "created", "deadline", "iteration_id"}

// Match the mail_open partial index.
var openLetter = goqu.L("(status='pending' OR (status='notice' AND is_read=0))")

func queryLetter(ctx context.Context, tx *goqu.TxDatabase, query exp.SQLExpression) (Letter, error) {
	stmt, args, err := query.ToSQL()
	if err != nil {
		return Letter{}, err
	}
	return scan(tx.QueryRowContext(ctx, stmt, args...))
}

func updateLetter(tx *goqu.TxDatabase, changes goqu.Record, match goqu.Ex) *goqu.UpdateDataset {
	return tx.Update("mail_letters").WithDialect(returningDialect).
		Set(changes).Where(match).Returning(columns...).Prepared(true)
}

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

func (s *Store) insert(ctx context.Context, tx *goqu.TxDatabase, l Letter, key string) (Letter, error) {
	var due any
	if l.Deadline != nil {
		due = l.Deadline.UnixNano()
	}
	query := tx.Insert("mail_letters").WithDialect(returningDialect).Rows(goqu.Record{
		"root": goqu.Func("NULLIF", l.Thread, 0), "parent": l.InReplyTo, "sender": l.From,
		"recipient": l.To, "subject": l.Subject, "body": l.Text, "kind": l.Kind, "status": l.Status,
		"created": time.Now().UnixNano(), "deadline": due, "dedup": goqu.Func("NULLIF", key, ""),
		"iteration_id": l.IterationID,
	}).OnConflict(goqu.DoNothing()).Returning(columns...).Prepared(true)
	result, err := queryLetter(ctx, tx, query)
	if errors.Is(err, sql.ErrNoRows) {
		result, err = queryLetter(ctx, tx, tx.From("mail_letters").Select(columns...).
			Where(goqu.Ex{"sender": l.From, "recipient": l.To, "dedup": key}).Prepared(true))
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
		_, err = tx.From("mail_letters").Select(goqu.COUNT("*")).
			Where(goqu.C("recipient").Eq(l.To), openLetter).Prepared(true).ScanValContext(ctx, &count)
		if err == nil && count > s.policy.MaxQueueSize {
			return Letter{}, ErrQueueFull
		}
	}
	return result, err
}

func (s *Store) single(ctx context.Context, tx *goqu.TxDatabase, query exp.SQLExpression) (Letter, error) {
	l, err := queryLetter(ctx, tx, query)
	if err == nil {
		_, err = s.addSize(1, l)
	}
	if err != nil {
		return Letter{}, err
	}
	return l, nil
}

func (s *Store) Read(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (Letter, error) {
		return s.single(ctx, tx, updateLetter(tx, goqu.Record{"is_read": 1}, goqu.Ex{"id": id, "recipient": as}))
	})
}

func (s *Store) collect(ctx context.Context, tx *goqu.TxDatabase, filter exp.Expression, page bool) ([]Letter, error) {
	rows, err := tx.From("mail_letters").Select(columns...).Where(filter).
		Order(goqu.C("id").Asc()).Limit(uint(s.policy.PageSize)).Prepared(true).Executor().QueryContext(ctx)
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
	var filter exp.Expression = goqu.C("recipient").Eq(as)
	if p.Sent {
		filter = goqu.C("sender").Eq(as)
	}
	if p.Thread != 0 {
		filter = goqu.And(thread.Eq(p.Thread), goqu.ExOr{"recipient": as, "sender": as})
	}
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) ([]Letter, error) {
		return s.collect(ctx, tx, goqu.And(filter, goqu.C("id").Gt(p.After)), true)
	})
}

// Retire disconnects an address before reuse. Preserve the other party's
// history, including stable letter IDs, but prevent replies to a new owner.
func (s *Store) Retire(ctx context.Context, tx *sql.Tx, address string) error {
	if !ValidAddress(address) {
		return errors.New("invalid mailbox")
	}
	_, err := within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (sql.Result, error) {
		sent := tx.From("mail_letters").Select("id").Where(goqu.C("sender").Eq(address))
		if _, err := tx.Delete("mail_outbox").Where(goqu.C("letter").In(sent)).Prepared(true).Executor().ExecContext(ctx); err != nil {
			return nil, err
		}
		retired := "retired:" + uuid.NewString()
		return tx.Update("mail_letters").Set(goqu.Record{
			"sender":    goqu.Case().When(goqu.C("sender").Eq(address), retired).Else(goqu.C("sender")),
			"recipient": goqu.Case().When(goqu.C("recipient").Eq(address), retired).Else(goqu.C("recipient")),
			"status":    goqu.Case().When(goqu.C("status").Eq("pending"), "closed").Else(goqu.C("status")),
		}).Where(goqu.ExOr{"sender": address, "recipient": address}).Prepared(true).Executor().ExecContext(ctx)
	})
	return err
}
