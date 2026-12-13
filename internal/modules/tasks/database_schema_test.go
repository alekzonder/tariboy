package tasksmodule

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/store/storetest"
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

// Include the implicit indexes of UNIQUE and PRIMARY KEY constraints.
const taskSchema = `WITH objects AS (
	SELECT * FROM sqlite_schema WHERE tbl_name = 'tasks' OR tbl_name GLOB 'task_*'
) `

func TestDatabaseSchema(t *testing.T) {
	t.Parallel()
	core := storetest.Open(t).Reader()
	db := openTestDatabase(t, privateDatabaseDir(t))
	checkSchemaRows(t, db.reader, "SELECT name FROM schema_migrations ORDER BY name", "0001_tasks.sql", "0002_triggers.sql", "0003_pool_identities.sql")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_sequence")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_*'")
	names := schemaRows(t, core, taskSchema+"SELECT name FROM objects WHERE type='table'")
	names = append(names, "installation", "pool_member_identities", "goal_owners", "goal_owner_epoch", "trigger_delivery")
	slices.Sort(names)
	checkSchemaRows(t, db.reader, `SELECT name FROM sqlite_schema WHERE type='table'
		AND name NOT IN ('sqlite_sequence','schema_migrations') ORDER BY name`,
		names...)

	tables := taskSchema + "SELECT sql FROM objects WHERE type='table' ORDER BY name"
	want := schemaRows(t, core, tables)
	if len(want) != 30 {
		t.Fatalf("core Tasks tables = %d, want 30", len(want))
	}
	for i, ddl := range want {
		if strings.HasPrefix(ddl, "CREATE TABLE task_agent_pool_members (") {
			want[i] = strings.Replace(ddl, " REFERENCES agents(name) ON DELETE RESTRICT", "", 1)
		}
	}
	checkSchemaRows(t, db.reader, tables, want...)
	for _, tc := range []struct {
		query string
		count int
	}{
		{"SELECT sql FROM objects WHERE type='index' AND sql IS NOT NULL ORDER BY name", 33},
		{"SELECT name FROM objects WHERE type='table' AND sql LIKE '%AUTOINCREMENT%' ORDER BY name", 14},
	} {
		query := taskSchema + tc.query
		rows := schemaRows(t, core, query)
		if len(rows) != tc.count {
			t.Fatalf("%s: got %d core rows, want %d", query, len(rows), tc.count)
		}
		checkSchemaRows(t, db.reader, query, rows...)
	}
	indexes := taskSchema + `SELECT json_array(o.name,x.seqno,x.cid,x.name,x.desc,x.coll,x.key)
		FROM objects o, pragma_index_xinfo(o.name) x WHERE o.type='index' ORDER BY o.name,x.seqno`
	checkSchemaRows(t, db.reader, indexes, schemaRows(t, core, indexes)...)
	checkTaskForeignKeys(t, core, db.reader)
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

func checkTaskForeignKeys(t *testing.T, core, db *sql.DB) {
	t.Helper()
	// Removing a reference may renumber the remaining IDs. Compare the
	// relations by columns and actions, keeping the column order in each.
	query := taskSchema + `SELECT printf('%s.%s -> %s.%s %d %s %s %s',
		o.name,f."from",f."table",f."to",f.seq,f.on_update,f.on_delete,f.match)
		FROM objects o, pragma_foreign_key_list(o.name) f WHERE o.type='table' ORDER BY 1`
	want := schemaRows(t, core, query)
	agent := slices.Index(want, "task_agent_pool_members.agent -> agents.name 0 NO ACTION RESTRICT NONE")
	if agent < 0 || !slices.Contains(want, "task_agent_pool_members.pool_id -> task_agent_pools.id 0 NO ACTION RESTRICT NONE") {
		t.Fatalf("unexpected pool member references: %v", want)
	}
	checkSchemaRows(t, db, query, slices.Delete(want, agent, agent+1)...)
	// Every parent table must already exist when its children are created.
	checkSchemaRows(t, db, `SELECT child.name FROM sqlite_schema child,
		pragma_foreign_key_list(child.name) f
		LEFT JOIN sqlite_schema parent ON parent.type='table' AND parent.name=f."table"
		WHERE child.type='table' AND (parent.rowid IS NULL OR parent.rowid > child.rowid)`)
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
