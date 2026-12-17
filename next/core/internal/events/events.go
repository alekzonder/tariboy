// Package events pairs a durable journal with bounded live notifications.
package events

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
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
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, data BLOB NOT NULL
 );
 CREATE TABLE IF NOT EXISTS event_cursors (
  consumer TEXT PRIMARY KEY, ack INTEGER NOT NULL, offered INTEGER NOT NULL, reset BOOLEAN NOT NULL DEFAULT FALSE
 );`)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("DELETE FROM events WHERE id <= (SELECT max(id) FROM events) - ?", retain); err != nil {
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
	var id int64
	err = tx.QueryRowContext(ctx, "INSERT INTO events(name,data) VALUES(?,?) RETURNING id", name, raw).Scan(&id)
	if err != nil {
		return Event{}, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM events WHERE id <= ?", id-int64(b.retain)); err != nil {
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
	if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT min(id) FROM events),0),coalesce((SELECT max(id) FROM events),0)").Scan(&oldest, &latest); err != nil {
		return nil, err
	}
	var ack int64
	err = tx.QueryRowContext(ctx, "SELECT ack FROM event_cursors WHERE consumer=?", consumer).Scan(&ack)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, "INSERT INTO event_cursors(consumer,ack,offered) VALUES(?,?,?)", consumer, latest, latest); err != nil {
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
		if _, err := tx.ExecContext(ctx, "UPDATE event_cursors SET offered=?, reset=? WHERE consumer=?", batch[n-1].ID, batch[0].Reset, consumer); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return batch, nil
}

func readBatch(ctx context.Context, tx *sql.Tx, ack int64) ([]Event, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,name,data FROM events WHERE id>? ORDER BY id LIMIT 100", ack)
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
	result, err := b.db.ExecContext(ctx, `UPDATE event_cursors SET ack=?1
 WHERE consumer=?2 AND ?1>0 AND ?1 BETWEEN ack AND offered
 AND (NOT reset OR ?1=offered)`, id, consumer)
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
	_, err := tx.ExecContext(ctx, "DELETE FROM event_cursors WHERE consumer=?", consumer)
	return err
}
