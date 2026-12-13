package tasksmodule

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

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
	checkSchemaRows(t, db.reader, "SELECT name FROM schema_migrations ORDER BY name", "0001_tasks.sql", "0002_handover.sql", "0003_pool_identities.sql")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_sequence")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE type='trigger'")
	names := schemaRows(t, core, taskSchema+"SELECT name FROM objects WHERE type='table'")
	names = append(names, "handover_tables", "handover_ready", "pool_member_identities")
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
	for _, table := range schemaRows(t, db.reader, taskSchema+"SELECT name FROM objects WHERE type='table'") {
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

func TestDatabaseHandoverMigration(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	const first = "migrations/0001_tasks.sql"
	body, err := databaseMigrations.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	old, err := openDatabaseWithMigrations(dir, fstest.MapFS{first: {Data: body}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.writer.Exec("INSERT INTO task_event_cursor VALUES('customer', 42)")
	if closeErr := old.Close(); closeErr != nil || err != nil {
		t.Fatalf("seed: %v, close: %v", err, closeErr)
	}
	db := openTestDatabase(t, dir)
	checkSchemaRows(t, db.reader, "SELECT seq FROM task_event_cursor WHERE name='customer'", "42")
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables")
	checkSchemaRows(t, db.reader, "SELECT singleton FROM handover_ready")
}
