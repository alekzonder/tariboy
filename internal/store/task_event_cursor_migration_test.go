package store

import (
	"path/filepath"
	"testing"
)

// TestMigrationCreatesTaskEventCursor pins 0087: a database migrated from
// before it has the empty table of the event cursors of Tasks, one row per
// cursor name.
func TestMigrationCreatesTaskEventCursor(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0087_task_event_cursor.sql")
	s = reopen(t, s, dbPath)
	defer s.Close()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM task_event_cursor`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("task_event_cursor after 0087: %d rows, %v", n, err)
	}
	if _, err := s.DB.Exec(`INSERT INTO task_event_cursor(name, seq) VALUES ('budget', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO task_event_cursor(name, seq) VALUES ('budget', 2)`); err == nil {
		t.Fatal("a second row of one cursor was stored")
	}
	if _, err := s.DB.Exec(`INSERT INTO task_event_cursor(name, seq) VALUES ('other', NULL)`); err == nil {
		t.Fatal("a cursor without a seq was stored")
	}
}
