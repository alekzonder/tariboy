package store

import (
	"path/filepath"
	"testing"
)

// TestMigrationCreatesAILimits pins 0086: a database migrated from before it
// has the empty tables of the AI limits modules register, the index that
// finds the limits of a value, and the primary keys that keep one row per
// limit and per value of a limit.
func TestMigrationCreatesAILimits(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0086_ai_limits.sql")
	s = reopen(t, s, dbPath)
	defer s.Close()
	for _, name := range []string{"ai_limits", "ai_limit_values", "idx_ai_limit_values_value"} {
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s missing after 0086", name)
		}
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_limits(module, id, label, limit_usd, message, scope, n_values, digest)
		VALUES ('tasks', 'task:A-1', 'task_id', 5, 'm', 's', 1, 'd')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_limits(module, id, label, limit_usd, message, scope, n_values, digest)
		VALUES ('tasks', 'task:A-1', 'task_id', 6, 'm', 's', 1, 'd')`); err == nil {
		t.Fatal("a second row of one limit was stored")
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_limit_values(module, limit_id, value) VALUES ('tasks', 'task:A-1', 'A-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_limit_values(module, limit_id, value) VALUES ('tasks', 'task:A-1', 'A-1')`); err == nil {
		t.Fatal("a value was stored twice in one limit")
	}
}
