package store

import (
	"path/filepath"
	"testing"
)

// TestTaskAgentGoalsMigrationBackfillsBothFields proves that upgrading keeps
// the selected Goal and its delivery cooldown together in Tasks-owned state.
func TestTaskAgentGoalsMigrationBackfillsBothFields(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s := openBeforeMigration(t, dbPath, "0090_task_agent_goals.sql")
	const delivered = "2026-12-11T10:11:12.123456789Z"
	if _, err := s.DB.Exec(`INSERT INTO agents(name, image_ref, current_goal_task_key, last_goal_delivery_at)
		VALUES ('worker', 'basic:latest', 'TASK-goal', ?)`, delivered); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO agents(name, image_ref) VALUES ('empty', 'basic:latest')`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, dbPath)
	defer s.Close()

	for _, tc := range []struct {
		agent, key, delivered string
	}{
		{agent: "worker", key: "TASK-goal", delivered: delivered},
		{agent: "empty"},
	} {
		var key, last string
		if err := s.DB.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = ?`, tc.agent).
			Scan(&key, &last); err != nil {
			t.Fatalf("read %s Goal state: %v", tc.agent, err)
		}
		if key != tc.key || last != tc.delivered {
			t.Errorf("%s Goal state = (%q, %q); want (%q, %q)", tc.agent, key, last, tc.key, tc.delivered)
		}
	}
}
