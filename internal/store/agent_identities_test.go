package store

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestIncarnationUpgradePreservesPendingEvents(t *testing.T) {
	t.Parallel()
	const migration = "0091_agent_identities.sql"
	path := filepath.Join(t.TempDir(), "upgrade.db")
	s := openBeforeMigration(t, path, migration)
	before, err := s.SchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
		INSERT INTO agents(name, image_ref, enabled, goal_enabled, goal_config_revision)
			VALUES ('alice','img:1',1,0,7), ('bob','img:1',0,1,1);
		INSERT INTO module_events(type, agent, ts, data) VALUES
			('agent.created','alice','t','{"name":"alice"}'),
			('agent.config_changed','alice','t','{"field":"goal_enabled","enabled":false,"goal_config_revision":7}'),
			('iteration.finished','bob','t','{"iteration_id":"bob-1","status":"done"}');
		INSERT INTO task_event_cursor(name,seq) VALUES ('iteration',1), ('budget',2);`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, path)
	defer func() { s.Close() }()

	// Count file names, including migrations that share a numeric prefix.
	// Later migrations must not change this assertion.
	var through int
	if err := s.DB.QueryRow(`SELECT count(*) FROM schema_migrations WHERE name <= ?`, migration).Scan(&through); err != nil || through != before+1 {
		t.Fatalf("applied through %s = %d, %v, want %d", migration, through, err, before+1)
	}
	check := func() [2]string {
		t.Helper()
		var ids [2]string
		for i, name := range []string{"alice", "bob"} {
			var after int64
			if err := s.DB.QueryRow(`SELECT incarnation, event_after FROM agent_identities WHERE name=?`, name).Scan(&ids[i], &after); err != nil {
				t.Fatal(err)
			}
			b, err := hex.DecodeString(ids[i])
			if err != nil || len(b) != 16 || ids[i] != strings.ToLower(ids[i]) || after != 0 {
				t.Fatalf("backfilled %s = %q after %d", name, ids[i], after)
			}
		}
		if ids[0] == ids[1] {
			t.Fatal("two agents share an incarnation")
		}
		var iteration, budget int64
		var pending string
		err := s.DB.QueryRow(`SELECT c.seq, (SELECT seq FROM task_event_cursor WHERE name='budget'),
			(SELECT group_concat(type, ',' ORDER BY e.seq) FROM module_events e
			 JOIN agent_identities i ON i.name=e.agent WHERE e.seq>c.seq AND e.seq>i.event_after)
			FROM task_event_cursor c WHERE c.name='iteration'`).Scan(&iteration, &budget, &pending)
		if err != nil || iteration != 1 || budget != 2 || pending != "agent.config_changed,iteration.finished" {
			t.Fatalf("iteration=%d budget=%d pending=%q err=%v", iteration, budget, pending, err)
		}
		return ids
	}
	ids := check()
	s = reopen(t, s, path)
	if got := check(); got != ids {
		t.Fatalf("reopen changed identities from %v to %v", ids, got)
	}
	for _, stmt := range []string{
		`UPDATE agent_identities SET event_after=-1`,
		`UPDATE agent_identities SET event_after=0.5`,
		`UPDATE agent_identities SET event_after=NULL`,
		`UPDATE agent_identities SET incarnation=NULL`,
		`UPDATE agent_identities SET incarnation='duplicate'`,
		`UPDATE agent_identities SET name=NULL WHERE name='alice'`,
		`UPDATE agent_identities SET name='ghost' WHERE name='alice'`,
	} {
		if _, err := s.DB.Exec(stmt); err == nil {
			t.Errorf("accepted invalid identity: %s", stmt)
		}
	}
	var integrity string
	if err := s.DB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v", integrity, err)
	}
	var broken int
	if err := s.DB.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken); err != nil || broken != 0 {
		t.Fatalf("broken foreign keys = %d, %v", broken, err)
	}
}
