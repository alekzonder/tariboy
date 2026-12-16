package modevents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var ErrEventConflict = errors.New("event ID already used with different content")

// Publish appends a validated event once. The single store writer serializes
// receipt lookup and insert, including concurrent retries after a timeout.
func (l *Log) Publish(ctx context.Context, publisher string, version int, req modproto.PublishEventRequest, authorize func() error) (int64, error) {
	data, err := json.Marshal(req.Data)
	if err != nil {
		return 0, err
	}
	hash := sha256.New()
	hash.Write([]byte(req.Type))
	hash.Write([]byte{0})
	hash.Write(data)
	digest := hash.Sum(nil)
	tx, err := l.st.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// The token may have been revoked while waiting for the writer.
	if err := authorize(); err != nil {
		return 0, err
	}
	var seq int64
	var prior []byte
	var oldVersion int
	err = tx.QueryRowContext(ctx, `SELECT seq, digest, version FROM module_event_receipts WHERE publisher=? AND event_id=?`, publisher, req.ID).Scan(&seq, &prior, &oldVersion)
	if err == nil {
		if oldVersion != version || !bytes.Equal(prior, digest) {
			return 0, ErrEventConflict
		}
		return seq, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO module_events (type, ts, data) VALUES (?,?,?) RETURNING seq`, req.Type, store.FormatTime(time.Now()), string(data)).Scan(&seq)
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO module_event_receipts (publisher,event_id,digest,seq,version) VALUES (?,?,?,?,?)`, publisher, req.ID, digest, seq, version); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	l.Notify()
	return seq, nil
}
