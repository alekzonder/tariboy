package store

import (
	"path/filepath"
	"testing"
)

// TestMigrationAddsIdleLastIteration pins 0088: a visit stored before it has
// an empty idle_last_iteration, the id of no iteration.
func TestMigrationAddsIdleLastIteration(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0088_task_idle_last_iteration.sql")
	if _, err := s.DB.Exec(`
		INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('T', 'T', 'c', 'c');
		INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, created_at, updated_at) VALUES
			(1, 'T-1', 'T', 'a task', 'open', 'user:u', 'user:u', 'c', 'u');
		INSERT INTO task_status_visits(task_id, sequence, status_id, entered_at, entered_by, idle_iterations) VALUES
			(1, 1, 'build', 'c', 'user:u', 2)`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, dbPath)
	defer s.Close()
	var last string
	var idle int
	if err := s.DB.QueryRow(`SELECT idle_last_iteration, idle_iterations FROM task_status_visits WHERE task_id = 1`).
		Scan(&last, &idle); err != nil {
		t.Fatal(err)
	}
	if last != "" || idle != 2 {
		t.Fatalf("visit after 0088: idle_last_iteration %q, idle_iterations %d; want empty and 2", last, idle)
	}
}
