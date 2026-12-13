package tasksmodule

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
)

func schemaRows(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func checkSchemaRows(t *testing.T, db *sql.DB, query string, want ...string) {
	t.Helper()
	got := schemaRows(t, db, query)
	if len(got) != len(want) {
		t.Fatalf("%s: got %d rows, want %d", query, len(got), len(want))
	}
	for i, row := range got {
		if row != want[i] {
			t.Errorf("%s row %d:\ngot %s\nwant %s", query, i, row, want[i])
		}
	}
}

var updateDatabaseSchema = flag.Bool("update-database-schema", false, "rewrite the private Tasks schema fixture")

func checkDatabaseSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	// Capture the complete initial schema, including implicit indexes from
	// PRIMARY KEY and UNIQUE constraints. Ignore SDK and SQLite bookkeeping.
	const objects = `WITH objects AS (
		SELECT * FROM sqlite_schema WHERE tbl_name NOT IN ('sqlite_sequence','schema_migrations')
	) `
	schema := map[string][]string{
		"tables":  schemaRows(t, db, objects+"SELECT sql FROM objects WHERE type='table' ORDER BY name"),
		"indexes": schemaRows(t, db, objects+"SELECT sql FROM objects WHERE type='index' AND sql IS NOT NULL ORDER BY name"),
		"indexColumns": schemaRows(t, db, objects+`SELECT printf('%s %d %d %s %d %s %d',o.name,x.seqno,x.cid,x.name,x.desc,x.coll,x.key)
			FROM objects o, pragma_index_xinfo(o.name) x WHERE o.type='index' ORDER BY o.name,x.seqno`),
		"foreignKeys": schemaRows(t, db, objects+`SELECT printf('%s.%s -> %s.%s %d %s %s %s',
			o.name,f."from",f."table",f."to",f.seq,f.on_update,f.on_delete,f.match)
			FROM objects o, pragma_foreign_key_list(o.name) f WHERE o.type='table' ORDER BY 1`),
		"autoincrement": schemaRows(t, db, objects+"SELECT name FROM objects WHERE type='table' AND sql LIKE '%AUTOINCREMENT%' ORDER BY name"),
		"triggers":      schemaRows(t, db, objects+"SELECT sql FROM objects WHERE type='trigger' ORDER BY name"),
	}
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(schema); err != nil {
		t.Fatal(err)
	}
	const path = "testdata/database-schema.json"
	if *updateDatabaseSchema {
		if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("private schema differs from %s; review the diff after running with -update-database-schema", path)
	}
}

func TestDatabaseSchema(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	checkSchemaRows(t, db.reader, "SELECT name FROM schema_migrations ORDER BY name", "0001_tasks.sql", "0002_triggers.sql", "0003_pool_identities.sql")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_sequence")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_*'")
	checkDatabaseSchema(t, db.reader)
	// Every parent table must already exist when its children are created.
	checkSchemaRows(t, db.reader, `SELECT child.name FROM sqlite_schema child,
		pragma_foreign_key_list(child.name) f
		LEFT JOIN sqlite_schema parent ON parent.type='table' AND parent.name=f."table"
		WHERE child.type='table' AND (parent.rowid IS NULL OR parent.rowid > child.rowid)`)
	names := schemaRows(t, db.reader, `SELECT name FROM sqlite_schema WHERE type='table'
		AND name NOT IN ('sqlite_sequence','schema_migrations') ORDER BY name`)
	for _, table := range names {
		if table == "goal_owner_epoch" {
			checkSchemaRows(t, db.reader, "SELECT json_array(singleton,generation) FROM goal_owner_epoch", "[1,0]")
			continue
		}
		if table == "task_legacy_keys_migrated" {
			checkSchemaRows(t, db.reader, "SELECT id FROM task_legacy_keys_migrated", "1")
			continue
		}
		checkSchemaRows(t, db.reader, "SELECT count(*) FROM "+table, "0")
	}
}

func TestDatabaseSchemaPoolIdentity(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	const valid = "0123456789abcdef0123456789abcdef"
	const insert = "INSERT INTO pool_member_identities VALUES('a',?)"
	for _, id := range []any{nil, "", valid[:31], valid + "a", strings.ToUpper(valid), valid + "\x00", valid[:31] + "g", []byte(valid)} {
		if _, err := db.writer.Exec(insert, id); err == nil {
			t.Fatalf("accepted invalid identity %q", id)
		}
	}
	if _, err := db.writer.Exec(insert, valid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.writer.Exec(insert, valid); err == nil {
		t.Fatal("accepted duplicate member identity")
	}
}

func TestDatabaseSchemaGoalOwners(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	checkSchemaRows(t, db.reader, `SELECT name FROM pragma_table_list WHERE name GLOB 'goal_*' AND strict ORDER BY name`, "goal_owner_epoch", "goal_owners")
	const insert = "INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES ('worker',?,0,1)"
	const id = "0123456789abcdef0123456789abcdef"
	for _, bad := range []any{nil, "", id[:31], id + "a", strings.ToUpper(id), id + "\x00", id[:31] + "g", []byte(id)} {
		if _, err := db.writer.Exec(insert, bad); err == nil {
			t.Fatalf("accepted invalid identity %q", bad)
		}
	}
	if _, err := db.writer.Exec(insert, id); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"UPDATE goal_owner_epoch SET singleton=2",
		"UPDATE goal_owner_epoch SET generation=-1",
		"UPDATE goal_owners SET event_after=-1",
		"UPDATE goal_owners SET applied_revision=-1",
		"UPDATE goal_owners SET completion_seq=-1,completion_id='i'",
		"UPDATE goal_owners SET completion_seq=1",
		"UPDATE goal_owners SET completion_id='i'",
		"UPDATE goal_owners SET completion_id=NULL",
		"INSERT INTO goal_owners SELECT 'other',incarnation,0,0,0,'' FROM goal_owners",
		"INSERT INTO goal_owners SELECT agent,'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',0,0,0,'' FROM goal_owners",
	} {
		if _, err := db.writer.Exec(stmt); err == nil {
			t.Errorf("accepted %s", stmt)
		}
	}
	checkSchemaRows(t, db.reader, "SELECT completion_seq||completion_id FROM goal_owners", "0")
	checkSchemaRows(t, db.reader, "SELECT agent FROM task_agent_goals")
}

func TestDatabaseSchemaTriggerDelivery(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	checkSchemaRows(t, db.reader, "SELECT strict FROM pragma_table_list WHERE name='trigger_delivery'", "1")
	checkSchemaRows(t, db.reader, `SELECT name||':'||type||':'||pk FROM pragma_table_info('trigger_delivery') ORDER BY cid`,
		"trigger_id:INTEGER:1", "last_applied_seq:INTEGER:0")
	checkSchemaRows(t, db.reader, `SELECT "from"||':'||"table"||':'||"to"||':'||on_delete FROM pragma_foreign_key_list('trigger_delivery')`,
		"trigger_id:task_queue_workflow_triggers:id:CASCADE")
	if _, err := db.writer.Exec(`
		INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('TEST','Test','then','now');
		INSERT INTO task_queue_workflow_triggers(queue_prefix,pattern,correlation_key,action,created_by,created_at,updated_at)
		VALUES ('TEST','system:*','','create_task','user:test','then','now')`); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []any{nil, -1, 0, 1.5, "invalid"} {
		if _, err := db.writer.Exec("INSERT INTO trigger_delivery VALUES(1,?)", seq); err == nil {
			t.Errorf("accepted sequence %v", seq)
		}
	}
	if _, err := db.writer.Exec("INSERT INTO trigger_delivery VALUES(2,1)"); err == nil {
		t.Fatal("accepted missing trigger")
	}
	if _, err := db.writer.Exec("INSERT INTO trigger_delivery VALUES(1,9007199254740993)"); err != nil {
		t.Fatal(err)
	}
	snapshot := privateDatabaseDir(t)
	if _, err := db.snapshot(t.Context(), snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, snapshot} {
		reopened := openTestDatabase(t, path)
		checkSchemaRows(t, reopened.reader, "SELECT last_applied_seq FROM trigger_delivery WHERE trigger_id=1", "9007199254740993")
	}
}

func TestDatabaseSchemaWorkflowConstraints(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.writer.Exec(query, args...); err != nil {
			t.Fatalf("%s %v: %v", query, args, err)
		}
	}
	reject := func(query string, args ...any) {
		t.Helper()
		if _, err := db.writer.Exec(query, args...); err == nil {
			t.Fatalf("accepted %s %v", query, args)
		}
	}
	const image = `INSERT INTO task_workflow_images(digest,name,version,manifest,built_at) VALUES (?,'demo','1.0.0','{}','now')`
	exec(image, "a")
	reject(image, "b")
	exec("INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DEV','Dev','now','now')")
	const task = `INSERT INTO tasks(task_key,queue_prefix,title,author,customer,priority,created_at,updated_at)
		VALUES (?,'DEV','Task','user:c','user:c',?,'now','now')`
	for _, priority := range []string{"P0", "P1", "P2", "P3"} {
		exec(task, "DEV-"+priority, priority)
	}
	reject(task, "DEV-X", "urgent")
	exec("INSERT INTO task_status_visits(task_id,sequence,status_id,entered_at,entered_by) VALUES (1,1,'draft','now','system')")
	checkSchemaRows(t, db.reader, "SELECT next_watch_at FROM task_status_visits", "")
	const request = `INSERT INTO task_transition_requests(task_id,visit_id,outcome,actor,state,created_at)
		VALUES (1,1,'done','agent:a',?,'now')`
	exec(request, "pending")
	reject(request, "pending")
	exec(request, "applied")
	reject(request, "bogus")
	const run = `INSERT INTO task_script_runs(task_id,visit_id,kind,script,run_as,state,created_at)
		VALUES (1,1,?,'w.sh',?,?,'now')`
	exec(run, "watch", "queue", "pending")
	reject(run, "watch", "queue", "running")
	exec(run, "watch", "queue", "finished")
	reject(run, "other", "queue", "finished")
	reject(run, "check", "shell", "finished")
	reject(run, "check", "queue", "bogus")
}
