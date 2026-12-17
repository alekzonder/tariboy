package store

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	return openFresh(t)
}

func TestOpenRejectsIncompatibleSchema(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"old catalog":          "UPDATE schema_migrations SET name='obsolete.sql' WHERE name GLOB '0005_*'",
		"missing catalog":      "ALTER TABLE modules RENAME TO obsolete",
		"missing installed_at": "ALTER TABLE modules DROP COLUMN installed_at",
		"missing ledger":       "DROP TABLE schema_migrations",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "core.db")
			s := openBeforeMigration(t, path, "0096_scheduler_handover.sql")
			if _, err := s.DB.Exec("INSERT INTO agents(name,image_ref,schedule_rrule) VALUES ('alice','img','FREQ=DAILY');" + change); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Open(path)
			if err == nil {
				got.Close()
				t.Error("opened incompatible database")
			} else if !strings.Contains(err.Error(), "incompatible") {
				t.Errorf("unexpected error: %v", err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
				t.Errorf("database changed: %v", err)
			}
			if files, err := filepath.Glob(path + ".pre-scheduler-*"); err != nil || len(files) != 0 {
				t.Errorf("backups=%v err=%v", files, err)
			}
		})
	}
}

func TestOpenMigrates(t *testing.T) {
	t.Parallel()
	s := open(t)
	v, err := s.SchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	if v < 1 {
		t.Fatalf("schema version = %d, want >= 1", v)
	}
}

func TestDropLoopEnabledMigrationTurnsOffAgentsWithoutLoop(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "drop-loop-enabled.db")
	legacy := openBeforeMigration(t, path, "0064_agent_drop_loop_enabled.sql")
	if _, err := legacy.DB.Exec(`
		INSERT INTO agents(name, image_ref, loop_enabled, enabled, error_reason) VALUES
			('running', 'basic:latest', 1, 1, ''),
			('terminal', 'basic:latest', 0, 1, ''),
			('halted', 'basic:latest', 0, 1, 'halted: timeout'),
			('bare', 'bare:latest', 0, 1, ''),
			('stopped', 'basic:latest', 1, 0, '');`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name = 'loop_enabled'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("loop_enabled columns = %d, %v; want 0", n, err)
	}
	// Only an agent that was on with its loop off would start iterating after
	// the upgrade, so only that one is turned off.
	want := map[string]int{"running": 1, "terminal": 0, "halted": 1, "bare": 1, "stopped": 0}
	for name, enabled := range want {
		var got int
		if err := s.DB.QueryRow(`SELECT enabled FROM agents WHERE name = ?`, name).Scan(&got); err != nil || got != enabled {
			t.Fatalf("%s enabled = %d, %v; want %d", name, got, err, enabled)
		}
	}
}

func TestOpenRemovesJudgeTables(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "remove-judge.db")
	db := createDatabaseBeforeMigration(t, path, "0043_remove_judge.sql")
	requireTable(t, db, "judge_runs")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"judge_runs", "judge_automation_revisions", "improvement_proposals", "image_releases"} {
		var count int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("removed table %q still exists", name)
		}
	}
}

func TestAgentGoalDefaults(t *testing.T) {
	t.Parallel()
	s := open(t)
	if _, err := s.DB.Exec(`INSERT INTO agents(name,image_ref) VALUES ('worker','basic:latest')`); err != nil {
		t.Fatal(err)
	}
	var goalEnabled, timeout int
	var currentKey string
	if err := s.DB.QueryRow(`
		SELECT goal_enabled,goal_wait_customer_timeout_s,current_goal_task_key
		FROM agents WHERE name='worker'`,
	).Scan(&goalEnabled, &timeout, &currentKey); err != nil || goalEnabled != 1 || timeout != 300 || currentKey != "" {
		t.Fatalf("agent goal defaults = %d %d %q, %v", goalEnabled, timeout, currentKey, err)
	}
}

func TestScriptRunsMigrationPreservesLegacyHistoryAndBusSchedules(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "script-runs-upgrade.db")
	db := createDatabaseBeforeMigration(t, path, "0034_script_runs_and_outbox.sql")
	if _, err := db.Exec(`
		INSERT INTO scripts(id,agent,name,description,command,mode,interval_seconds,status,pid,last_exit,created_at,last_started_at,last_finished_at,next_run_at,log_path) VALUES
		('once','alice','check','one shot','make check','once',NULL,'done',NULL,0,'2026-08-20T06:00:00Z','2026-08-20T06:01:00Z','2026-08-20T06:02:00Z',NULL,'/tmp/once.log'),
		('every','alice','watch','recurring','make watch','every',30,'waiting',NULL,2,'2026-08-20T06:03:00Z','2026-08-20T06:04:00Z','2026-08-20T06:05:00Z','2026-08-20T06:05:30Z','/tmp/every.log'),
		('running','alice','build','running','make build','once',NULL,'running',4242,NULL,'2026-08-20T06:06:00Z','2026-08-20T06:07:00Z',NULL,NULL,'/tmp/running.log');
		INSERT INTO schedules(id,agent,kind,spec,channel,message_template,next_fire_at,enabled,created_at,correlation_id)
		VALUES('schedule-1','alice','oneshot','2026-08-21T00:00:00Z','inbox:alice','{"text":"wake"}','2026-08-21T00:00:00Z',1,'2026-08-20T00:00:00Z','request-1');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()

	requireTable(t, upgraded.DB, "script_runs")
	requireTable(t, upgraded.DB, "script_result_outbox")
	var command, mode, state, nextRun string
	var interval int
	if err := upgraded.DB.QueryRow(`SELECT command,mode,interval_seconds,state,COALESCE(next_run_at,'') FROM scripts WHERE id='every'`).Scan(&command, &mode, &interval, &state, &nextRun); err != nil {
		t.Fatal(err)
	}
	if command != "make watch" || mode != "every" || interval != 30 || state != "active" || nextRun != "2026-08-20T06:05:30.000000000Z" {
		t.Fatalf("migrated recurring definition = %q %q %d %q %q", command, mode, interval, state, nextRun)
	}
	var status, startedAt, finishedAt, logPath string
	var exitCode int
	if err := upgraded.DB.QueryRow(`SELECT status,exit_code,COALESCE(started_at,''),COALESCE(finished_at,''),log_path FROM script_runs WHERE script_id='every'`).Scan(&status, &exitCode, &startedAt, &finishedAt, &logPath); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || exitCode != 2 || startedAt != "2026-08-20T06:04:00.000000000Z" || finishedAt != "2026-08-20T06:05:00.000000000Z" || logPath != "/tmp/every.log" {
		t.Fatalf("migrated recurring run = %q %d %q %q %q", status, exitCode, startedAt, finishedAt, logPath)
	}
	var runningState string
	if err := upgraded.DB.QueryRow(`SELECT state FROM scripts WHERE id='running'`).Scan(&runningState); err != nil || runningState != "completed" {
		t.Fatalf("running definition state=%q err=%v", runningState, err)
	}
	var migratedRunID string
	if err := upgraded.DB.QueryRow(`SELECT id,status,COALESCE(started_at,''),log_path FROM script_runs WHERE script_id='running'`).Scan(&migratedRunID, &status, &startedAt, &logPath); err != nil {
		t.Fatal(err)
	}
	if migratedRunID[:5] != "srun-" || status != "interrupted" || startedAt != "2026-08-20T06:07:00.000000000Z" || logPath != "/tmp/running.log" {
		t.Fatalf("migrated interrupted run = %q %q %q %q", migratedRunID, status, startedAt, logPath)
	}
	var outboxRunID, payload string
	if err := upgraded.DB.QueryRow(`SELECT run_id,payload FROM script_result_outbox WHERE script_id='running'`).Scan(&outboxRunID, &payload); err != nil {
		t.Fatalf("migrated running result was not queued: %v", err)
	}
	if outboxRunID != migratedRunID || !strings.Contains(payload, `"status":"interrupted"`) || !strings.Contains(payload, `"log_path":"/tmp/running.log"`) {
		t.Fatalf("migrated interruption outbox = run %q payload %q", outboxRunID, payload)
	}
	var scheduleSnapshot string
	if err := upgraded.DB.QueryRow(`SELECT id||'|'||agent||'|'||kind||'|'||spec||'|'||recipient||'|'||message_template||'|'||next_fire_at||'|'||enabled||'|'||created_at||'|'||correlation_id FROM schedules WHERE id='schedule-1'`).Scan(&scheduleSnapshot); err != nil {
		t.Fatal(err)
	}
	if want := `schedule-1|alice|oneshot|2026-08-21T00:00:00Z|agent:alice|{"text":"wake"}|2026-08-21T00:00:00.000000000Z|1|2026-08-20T00:00:00.000000000Z|request-1`; scheduleSnapshot != want {
		t.Fatalf("schedule changed: got %q want %q", scheduleSnapshot, want)
	}
}

func TestPricingMigrationAddsSourcesAndGroupSnapshot(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "pricing-upgrade.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= "0033_pricing_catalog_group_usage.sql" {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("apply %s: %v", entry.Name(), err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations(name) VALUES (?)`, entry.Name()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO ai_pricing(model, input_per_mtok, output_per_mtok, cache_write_per_mtok, cache_read_per_mtok) VALUES
		('operator-model', 7, 8, 9, 10),
		('claude-opus-4-8', 5, 25, 6.25, 0.5)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	requireColumn(t, s.DB, "ai_pricing", "source")
	requireColumn(t, s.DB, "ai_requests", "group_id")
	requireColumn(t, s.DB, "ai_requests", "group_name")
	var index string
	if err := s.DB.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_ai_requests_group_ts'`).Scan(&index); err != nil {
		t.Fatalf("group snapshot index missing: %v", err)
	}
	var source string
	if err := s.DB.QueryRow(`SELECT source FROM ai_pricing WHERE model='operator-model'`).Scan(&source); err != nil || source != "manual" {
		t.Fatalf("operator row source=%q err=%v, want manual", source, err)
	}
	if _, err := s.DB.Exec(`INSERT INTO ai_pricing(model) VALUES ('default-source-model')`); err != nil {
		t.Fatalf("insert default-source row: %v", err)
	}
	if err := s.DB.QueryRow(`SELECT source FROM ai_pricing WHERE model='default-source-model'`).Scan(&source); err != nil || source != "manual" {
		t.Fatalf("default row source=%q err=%v, want manual", source, err)
	}
	var count int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM ai_pricing WHERE model='claude-opus-4-8'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("built-in seed rows retained=%d err=%v, want 0", count, err)
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := filepath.Join(dir, "x.db")
	s1, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()
	s2, err := Open(db) // re-running migrations must be a no-op
	if err != nil {
		t.Fatal(err)
	}
	s2.Close()
}

func TestConfigGetSet(t *testing.T) {
	t.Parallel()
	s := open(t)
	if _, ok, _ := s.ConfigGet("k"); ok {
		t.Fatal("unset key reported ok")
	}
	if err := s.ConfigSet("k", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigSet("k", "v2"); err != nil { // upsert
		t.Fatal(err)
	}
	v, ok, err := s.ConfigGet("k")
	if err != nil || !ok || v != "v2" {
		t.Fatalf("got %q ok=%v err=%v", v, ok, err)
	}
}

func TestAddEvent(t *testing.T) {
	t.Parallel()
	s := open(t)
	if err := s.AddEvent("", "daemon_start", `{"pid":1}`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
}

func TestOpenEscapesPathAndLimitsConns(t *testing.T) {
	t.Parallel()
	// A base dir containing spaces and shell-special characters must still open:
	// SQLite URI filenames are percent-decoded, so url.PathEscape makes them safe.
	dir := filepath.Join(t.TempDir(), "a b & c")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatalf("open in tricky path: %v", err)
	}
	defer s.Close()
	if got := s.DB.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}
	if err := s.ConfigSet("k", "v"); err != nil {
		t.Fatal(err)
	}
}

func TestMigration0011DropsState(t *testing.T) {
	t.Parallel()
	s := open(t)
	rows, err := s.DB.Query(`SELECT name FROM pragma_table_info('agents')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			t.Fatal(err)
		}
		cols[col] = true
	}
	if cols["state"] {
		t.Fatal("state column should be dropped by migration 0011")
	}
	if !cols["error_reason"] {
		t.Fatal("error_reason column should exist")
	}
}

// openBeforeMigration applies every migration ordered before first, so a test
// can seed legacy rows and then let Open run first and everything after it.
func openBeforeMigration(t *testing.T, path, first string) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')))`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() < first {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			t.Fatalf("apply legacy migration %s: %v", name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(name) VALUES (?)`, name); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(fmt.Errorf("commit legacy migration %s: %w", name, err))
		}
	}
	return s
}

func createDatabaseBeforeMigration(t *testing.T, path, stopBefore string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() < stopBefore {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations(name) VALUES (?)`, name); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func requireTable(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	var name string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
		t.Fatalf("table %s is missing: %v", table, err)
	}
}

func requireColumn(t *testing.T, db *sql.DB, table, column string) {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if name == column {
			return
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("column %s.%s is missing", table, column)
}

func TestScriptQuietExitMigrationWrapsLegacyDefinitions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "quiet-exit.db")
	s := openBeforeMigration(t, path, "0052_script_quiet_exit_constant.sql")
	if _, err := s.DB.Exec(`INSERT INTO scripts(id, agent, name, description, command, mode, interval_seconds, quiet_exit, state, created_at, next_run_at) VALUES
		('scr-legacy', 'worker', 'legacy', 'd', 'poll --state ''a b''', 'every', 60, 2, 'active', '2026-09-01T00:00:00Z', '2026-09-01T00:01:00Z'),
		('scr-zero', 'worker', 'zero', 'd', 'poll', 'every', 60, 0, 'active', '2026-09-01T00:00:00Z', NULL),
		('scr-current', 'worker', 'current', 'd', 'poll', 'every', 60, 111, 'active', '2026-09-01T00:00:00Z', NULL),
		('scr-plain', 'worker', 'plain', 'd', 'poll', 'every', 60, NULL, 'completed', '2026-09-01T00:00:00Z', NULL),
		('scr-once', 'worker', 'once', 'd', 'make check', 'once', NULL, NULL, 'completed', '2026-09-01T00:00:00Z', NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	wrapped := func(command string, code string) string {
		return "sh -c '" + command + "'\n" +
			"__tariboy_rc=$?\n" +
			"[ \"$__tariboy_rc\" -eq " + code + " ] && exit 111\n" +
			"exit \"$__tariboy_rc\""
	}
	want := map[string]string{
		"scr-legacy":  wrapped(`poll --state '\''a b'\''`, "2"),
		"scr-zero":    wrapped("poll", "0"),
		"scr-current": "poll",
		"scr-plain":   "poll",
		"scr-once":    "make check",
	}
	for id, command := range want {
		var got string
		var quiet *int
		if err := s.DB.QueryRow(`SELECT command, quiet_exit FROM scripts WHERE id = ?`, id).Scan(&got, &quiet); err != nil {
			t.Fatal(err)
		}
		if got != command {
			t.Errorf("%s command:\n%s\nwant:\n%s", id, got, command)
		}
		if quiet != nil {
			t.Errorf("%s quiet_exit = %d, want NULL", id, *quiet)
		}
	}
	var state, next string
	if err := s.DB.QueryRow(`SELECT state, COALESCE(next_run_at, '') FROM scripts WHERE id = 'scr-legacy'`).Scan(&state, &next); err != nil {
		t.Fatal(err)
	}
	if state != "active" || next != "2026-09-01T00:01:00.000000000Z" {
		t.Fatalf("legacy schedule state=%q next_run_at=%q, want it untouched", state, next)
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
