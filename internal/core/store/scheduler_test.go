package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSchedulerUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s := openBeforeMigration(t, path, "0096_scheduler_handover.sql")
	if _, err := s.DB.Exec(`INSERT INTO agents(name,image_ref,schedule_rrule) VALUES ('alice','img','FREQ=DAILY');
 INSERT INTO schedules(id,agent,kind,spec,recipient,enabled,next_fire_at,correlation_id) VALUES
 ('a','alice','oneshot','x','agent:bob',1,'x',NULL),
 ('b','alice','cron','0 * * * *','group:team',0,'y',''),
 ('c','alice','oneshot','x','agent:bob',1,'x','request');`); err != nil {
		t.Fatal(err)
	}
	var inc string
	if err := s.DB.QueryRow("SELECT incarnation FROM agent_identities").Scan(&inc); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, path)
	if _, err := s.DB.Exec("UPDATE schedules SET enabled=1; DELETE FROM agents; INSERT INTO agents(name,image_ref) VALUES ('alice','img')"); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s, path)
	defer s.Close()
	page, err := HandoverRows(s.DB, "scheduler_handover", 0, 10)
	if err != nil || len(page.Rows) != 3 {
		t.Fatalf("rows=%v err=%v", page.Rows, err)
	}
	for _, row := range page.Rows {
		if row["incarnation"] != inc || row["agent"] != "alice" || len(row) != 10 {
			t.Fatalf("owner or fields: %v", row)
		}
		switch row["id"] {
		case "a":
			if row["recipient"] != "agent:bob" {
				t.Fatal(row)
			}
		case "b":
			if row["enabled"] != int64(0) {
				t.Fatal(row)
			}
		case "":
			if row["kind"] != "rrule" || row["spec"] != "FREQ=DAILY" {
				t.Fatal(row)
			}
		default:
			t.Fatalf("unexpected schedule %v", row)
		}
	}
	files, err := filepath.Glob(path + ".pre-scheduler-*.db")
	if err != nil || len(files) != 1 {
		t.Fatalf("backups=%v err=%v", files, err)
	}
	if info, err := os.Stat(files[0]); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("backup not private")
	}
	db, err := sql.Open("sqlite", "file:"+files[0]+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var valid bool
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM schedules)=3 AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='scheduler_handover')`).Scan(&valid); err != nil || !valid {
		t.Fatalf("backup invalid: %v", err)
	}
}

func TestSchedulerUpgradeRequiresBackupForRuleAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s := openBeforeMigration(t, path, "0096_scheduler_handover.sql")
	defer s.Close()
	if _, err := s.DB.Exec("INSERT INTO agents(name,image_ref,schedule_rrule) VALUES ('alice','img','FREQ=DAILY')"); err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Join(path, "absent", "core.db")
	if err := s.migrate(); err == nil {
		t.Fatal("migrated despite failed backup")
	}
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM schema_migrations WHERE name='0096_scheduler_handover.sql'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("migration recorded after backup failure: %d %v", count, err)
	}
}

func TestSchedulerBackupRejectsEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifySchedulerBackup(path, "SELECT EXISTS(SELECT 1 FROM schedules)"); err == nil {
		t.Fatal("accepted empty backup")
	}
}
