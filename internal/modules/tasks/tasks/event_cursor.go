package tasks

import (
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
	_, err := s.db.Exec(`INSERT INTO task_event_cursor(name, seq) VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET seq = excluded.seq`, name, seq)
	return err
}
