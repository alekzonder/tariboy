package tasks

import (
	"context"
	"database/sql"
	"errors"
)

// EventCursor returns the sequence number of the last event of the module
// event log the follower name handled; 0 when it handled none.
func (s *Service) EventCursor(name string) (int64, error) {
	var seq int64
	err := s.db.QueryRow(`SELECT seq FROM task_event_cursor WHERE name = ?`, name).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// SaveEventCursor records that the follower name handled the events up to
// seq.
func (s *Service) SaveEventCursor(name string, seq int64) error {
	_, err := s.db.Exec(saveCursor, name, seq)
	return err
}

// SaveEventCursorTx commits a validated resume point with a private owner sweep.
func SaveEventCursorTx(ctx context.Context, tx *sql.Tx, name string, seq int64) error {
	_, err := tx.ExecContext(ctx, saveCursor, name, seq)
	return err
}

const saveCursor = `INSERT INTO task_event_cursor(name, seq) VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET seq = excluded.seq`
