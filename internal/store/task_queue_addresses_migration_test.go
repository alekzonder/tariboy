package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// TestMigrationSeedsTaskQueueAddresses pins 0084: every queue becomes an
// address of the module tasks, and the module's delivery cursor starts at the
// ingress cursor the task service kept, so a letter it polled already is not
// delivered again and one it had not polled yet is.
func TestMigrationSeedsTaskQueueAddresses(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0084_task_queue_addresses.sql")
	if _, err := s.DB.Exec(`INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES
		('OPS', 'Ops', '2026-01-01T00:00:00.000000000Z', 'x'), ('DEV', 'Dev', '2026-01-02T00:00:00.000000000Z', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE task_workflow_ingress_state SET last_message_sequence = 7 WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, dbPath)
	defer s.Close()
	rows, err := s.DB.Query(`SELECT address, module, created_at FROM mail_addresses ORDER BY address`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var address, module, created string
		if err := rows.Scan(&address, &module, &created); err != nil {
			t.Fatal(err)
		}
		got = append(got, address+" "+module+" "+created)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"queue:DEV tasks 2026-01-02T00:00:00.000000000Z",
		"queue:OPS tasks 2026-01-01T00:00:00.000000000Z",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("addresses = %q; want %q", got, want)
	}
	var cursor int64
	if err := s.DB.QueryRow(`SELECT delivered_seq FROM mail_address_cursors WHERE module = 'tasks'`).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	if cursor != 7 {
		t.Fatalf("tasks cursor = %d; want 7", cursor)
	}
}

// TestMigrationWithoutQueuesSeedsNoAddress: a database without queues has no
// address after 0084.
func TestMigrationWithoutQueuesSeedsNoAddress(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0084_task_queue_addresses.sql")
	s = reopen(t, s, dbPath)
	defer s.Close()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM mail_addresses`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d addresses; want none", n)
	}
}

// reopen closes s and opens dbPath again, which runs the pending migrations.
func reopen(t *testing.T, s *Store, dbPath string) *Store {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
