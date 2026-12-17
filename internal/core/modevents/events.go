// Package modevents is the durable event log modules read with a cursor. An
// event row is written in the same transaction as the state change it
// describes, so an event is never lost and never appears without its change.
// The package imports only the standard library, the store and modproto.
package modevents

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ErrCursorExpired means the cursor is older than the oldest kept event, or
// ahead of the last issued one (the database was restored from an older
// copy).
var ErrCursorExpired = errors.New("event cursor expired")

// ExpiredError is the error of an expired cursor. It matches ErrCursorExpired
// with errors.Is and carries the first sequence number the log still keeps, so
// a reader can resume from First-1.
type ExpiredError struct {
	// First is the smallest sequence number a read can return now.
	First int64
}

func (e *ExpiredError) Error() string { return ErrCursorExpired.Error() }

// Is reports that e is ErrCursorExpired.
func (e *ExpiredError) Is(target error) bool { return target == ErrCursorExpired }

// AppendTx appends an event in the caller's transaction. data nil is stored as
// an empty object.
func AppendTx(tx *sql.Tx, typ, agent string, data map[string]any, at time.Time) error {
	if data == nil {
		data = map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", typ, err)
	}
	_, err = tx.Exec(`INSERT INTO module_events (type, agent, ts, data) VALUES (?,?,?,?)`,
		typ, agent, store.FormatTime(at), string(b))
	return err
}

// Log reads the event log and wakes long-polling readers.
type Log struct {
	st *store.Store

	mu   sync.Mutex
	wake chan struct{}

	closeOnce sync.Once
	closed    chan struct{}

	// afterMin is a test hook run between the reads of query; nil in production.
	afterMin func()
}

// New returns the log over the store.
func New(s *store.Store) *Log {
	return &Log{st: s, wake: make(chan struct{}), closed: make(chan struct{})}
}

// Notify wakes every reader waiting for new events. Call it after a commit
// that appended an event.
func (l *Log) Notify() {
	l.mu.Lock()
	close(l.wake)
	l.wake = make(chan struct{})
	l.mu.Unlock()
}

// Shutdown ends every long poll at once and makes later reads return without
// waiting. The daemon calls it when it starts to stop its API servers, before
// http.Server.Shutdown, which does not cancel handler contexts and would
// otherwise wait for a 25 s poll. Calling it again does nothing.
func (l *Log) Shutdown() {
	l.closeOnce.Do(func() { close(l.closed) })
}

func (l *Log) waiter() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wake
}

// Read returns the events with seq > after, ordered by seq, at most limit.
// types empty means every type. When none are available it waits up to wait
// for Notify, Shutdown or the end of ctx, then reads once more. It returns
// ErrCursorExpired when the cursor is older than the oldest kept event or
// greater than the last issued seq.
func (l *Log) Read(ctx context.Context, after int64, types []string, limit int, wait time.Duration) ([]modproto.Event, error) {
	if limit <= 0 {
		limit = 100
	}
	ch := l.waiter()
	events, err := l.query(ctx, after, types, limit)
	if err != nil || len(events) > 0 || wait <= 0 {
		return events, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ch:
	case <-l.closed:
	case <-timer.C:
	case <-ctx.Done():
	}
	// The context may have ended; the read below then fails or returns what is there.
	rctx := ctx
	if ctx.Err() != nil {
		rctx = context.WithoutCancel(ctx)
	}
	return l.query(rctx, after, types, limit)
}

func (l *Log) query(ctx context.Context, after int64, types []string, limit int) ([]modproto.Event, error) {
	// One read transaction gives the three reads below a single snapshot, so an
	// append between them cannot make the cursor look expired.
	db, err := l.st.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer db.Rollback()
	first, last, err := l.bounds(ctx, db)
	if err != nil {
		return nil, err
	}
	if first == 0 {
		// Retention removed even MaxInt64. No first_seq exists for an
		// expired cursor, but the last issued position is still current.
		if after == last {
			return []modproto.Event{}, nil
		}
		return nil, errors.New("event retention boundary exceeds the SQLite sequence range")
	}
	if after < first-1 || after > last {
		return nil, &ExpiredError{First: first}
	}
	q := `SELECT seq, type, agent, ts, data, COALESCE(event_id,''), COALESCE(version,0)
 FROM module_events LEFT JOIN module_event_receipts USING(seq) WHERE seq > ?`
	args := []any{after}
	if len(types) > 0 {
		q += ` AND type IN (?` + strings.Repeat(`,?`, len(types)-1) + `)`
		for _, t := range types {
			args = append(args, t)
		}
	}
	q += ` ORDER BY seq LIMIT ?`
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []modproto.Event{}
	for rows.Next() {
		var e modproto.Event
		var data string
		if err := rows.Scan(&e.Seq, &e.Type, &e.Agent, &e.TS, &data, &e.ID, &e.Version); err != nil {
			return nil, err
		}
		if err := decodeData([]byte(data), &e); err != nil {
			return nil, fmt.Errorf("event %d data: %w", e.Seq, err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Check the original object before decoding to a map. Duplicate revisions
// or flags would otherwise disappear before the module could check them.
func decodeData(raw []byte, e *modproto.Event) error {
	if strings.HasPrefix(e.Type, "module.") {
		if e.ID == "" || e.Version <= 0 {
			return errors.New("invalid public event")
		}
		e.Data = modproto.EventObject(raw)
		if e.Data == nil {
			return errors.New("invalid public event payload")
		}
		return nil
	}
	if e.Type != modproto.EventAgentConfigChanged {
		return json.Unmarshal(raw, &e.Data)
	}
	if !json.Valid(raw) || len(modproto.ExactJSONFields(raw, "field", "enabled", "goal_config_revision")) != 3 {
		return errors.New("invalid agent configuration event")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(&e.Data)
}

// bounds returns the first seq a read can return and the last seq ever
// issued. An emptied table's first is last + 1, or zero when exhausted.
func (l *Log) bounds(ctx context.Context, db *sql.Tx) (first, last int64, err error) {
	var minSeq, maxSeq sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MIN(seq), MAX(seq) FROM module_events`).Scan(&minSeq, &maxSeq); err != nil {
		return 0, 0, err
	}
	if l.afterMin != nil {
		l.afterMin()
	}
	err = db.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name='module_events'`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, err
	}
	last = max(last, maxSeq.Int64)
	if minSeq.Valid {
		return minSeq.Int64, last, nil
	}
	if last == math.MaxInt64 {
		return 0, last, nil
	}
	return last + 1, last, nil
}
