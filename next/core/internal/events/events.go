// Package events pairs a durable journal with bounded live notifications.
package events

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/doug-martin/goqu/v9"
)

type Event struct {
	ID    int64           `json:"id"`
	Name  string          `json:"name"`
	Data  json.RawMessage `json:"data,omitempty"`
	Reset bool            `json:"reset,omitempty"`
}

type Bus struct {
	db          *sql.DB
	retain      int
	mu          sync.Mutex
	subscribers map[chan Event]struct{}
}

func Open(db *sql.DB, retain int) (*Bus, error) {
	if retain <= 0 {
		return nil, errors.New("event retention must be positive")
	}
	q := goqu.New("sqlite3", db)
	cutoff := q.From("events").Select(goqu.L("max(id) - ?", retain))
	if _, err := q.Delete("events").Prepared(true).Where(goqu.C("id").Lte(cutoff)).Executor().Exec(); err != nil {
		return nil, err
	}
	return &Bus{db: db, retain: retain, subscribers: make(map[chan Event]struct{})}, nil
}

// Append journals a change inside its owner's transaction. Call Notify only after commit.
func (b *Bus) Append(ctx context.Context, tx *sql.Tx, name string, data any) (Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, err
	}
	q := goqu.NewTx("sqlite3", tx)
	result, err := q.Insert("events").Prepared(true).Rows(goqu.Record{"name": name, "data": raw}).
		Executor().ExecContext(ctx)
	if err != nil {
		return Event{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Event{}, err
	}
	if _, err := q.Delete("events").Prepared(true).Where(goqu.C("id").Lte(id - int64(b.retain))).
		Executor().ExecContext(ctx); err != nil {
		return Event{}, err
	}
	return Event{ID: id, Name: name, Data: raw}, nil
}

// Replay registers new consumers at the current boundary. A gap requires
// resynchronization followed by acknowledgment of the returned reset ID.
func (b *Bus) Replay(ctx context.Context, consumer string) ([]Event, error) {
	if consumer == "" {
		return nil, errors.New("empty event consumer")
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var oldest, latest int64
	bounds := goqu.Select(
		goqu.COALESCE(goqu.From("events").Select(goqu.MIN("id")), 0),
		goqu.COALESCE(goqu.From("events").Select(goqu.MAX("id")), 0),
	)
	if err := storage.Scan(ctx, tx, bounds, &oldest, &latest); err != nil {
		return nil, err
	}
	var ack int64
	cursor := goqu.Ex{"consumer": consumer}
	q := goqu.NewTx("sqlite3", tx)
	err = storage.Scan(ctx, tx, goqu.From("event_cursors").Select("ack").Where(cursor), &ack)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := q.Insert("event_cursors").Prepared(true).
			Rows(goqu.Record{"consumer": consumer, "ack": latest, "offered": latest}).
			Executor().ExecContext(ctx); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	var batch []Event
	if ack < oldest-1 {
		batch = []Event{{ID: latest, Reset: true}}
	} else {
		batch, err = readBatch(ctx, tx, ack)
		if err != nil {
			return nil, err
		}
	}
	if n := len(batch); n > 0 {
		if _, err := q.Update("event_cursors").Prepared(true).
			Set(goqu.Record{"offered": batch[n-1].ID, "reset": batch[0].Reset}).
			Where(cursor).Executor().ExecContext(ctx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return batch, nil
}

func readBatch(ctx context.Context, tx *sql.Tx, ack int64) ([]Event, error) {
	rows, err := goqu.NewTx("sqlite3", tx).From("events").Prepared(true).Select("id", "name", "data").
		Where(goqu.C("id").Gt(ack)).Order(goqu.C("id").Asc()).Limit(100).Executor().QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Name, &e.Data); err != nil {
			return nil, err
		}
		batch = append(batch, e)
	}
	return batch, rows.Err()
}

// Ack advances the durable cursor through the last successfully processed ID.
func (b *Bus) Ack(ctx context.Context, consumer string, id int64) error {
	if id <= 0 {
		return errors.New("invalid event acknowledgment")
	}
	allowed := goqu.And(
		goqu.Ex{"consumer": consumer}, goqu.C("ack").Lte(id), goqu.C("offered").Gte(id),
		goqu.Or(goqu.C("reset").IsFalse(), goqu.C("offered").Eq(id)),
	)
	result, err := goqu.New("sqlite3", b.db).Update("event_cursors").Prepared(true).
		Set(goqu.Record{"ack": id}).Where(allowed).Executor().ExecContext(ctx)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errors.New("invalid event acknowledgment")
	}
	return err
}

// Subscribe supplies live hints only. On overflow the channel closes.
// Subscribe before Replay to avoid missing changes during a read.
func (b *Bus) Subscribe() (<-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan Event, 64)
	if b.subscribers == nil {
		close(ch)
	} else {
		b.subscribers[ch] = struct{}{}
	}
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subscribers[ch]; ok {
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

func (b *Bus) Notify(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subscribers {
		item := e
		item.Data = bytes.Clone(e.Data)
		select {
		case ch <- item:
		default:
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

func (b *Bus) Publish(name string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	b.Notify(Event{Name: name, Data: raw})
	return nil
}

func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subscribers {
		close(ch)
	}
	b.subscribers = nil
}

// Forget drops a consumer cursor when the operator purges its data.
func (b *Bus) Forget(ctx context.Context, tx *sql.Tx, consumer string) error {
	_, err := goqu.NewTx("sqlite3", tx).Delete("event_cursors").Prepared(true).
		Where(goqu.Ex{"consumer": consumer}).Executor().ExecContext(ctx)
	return err
}
