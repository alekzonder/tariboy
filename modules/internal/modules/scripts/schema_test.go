package scripts

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

// Documented differences from the daemon tables, per table: columns the
// module does not have.
var schemaDroppedColumns = map[string][]string{
	"scripts": {"quiet_exit"}, // dead since daemon migration 0052
}

var schemaTables = []string{"scripts", "script_runs", "script_result_outbox"}

func tableShape(t *testing.T, db *sql.DB, table string, skip []string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name, type, "notnull", COALESCE(dflt_value,'<none>'), pk FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name, typ, def string
		var notNull, pk int
		if err := rows.Scan(&name, &typ, &notNull, &def, &pk); err != nil {
			t.Fatal(err)
		}
		if contains(skip, name) {
			continue
		}
		out = append(out, fmt.Sprintf("%s %s notnull=%d default=%s pk=%d", name, typ, notNull, def, pk))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func normalizeSQL(s string) string {
	s = strings.NewReplacer(`"`, "", "`", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func indexSQL(t *testing.T, db *sql.DB, table string) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name=? AND sql IS NOT NULL`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, stmt string
		if err := rows.Scan(&name, &stmt); err != nil {
			t.Fatal(err)
		}
		out[name] = normalizeSQL(stmt)
	}
	return out
}

func foreignKeys(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT "from", "table", "to", on_delete FROM pragma_foreign_key_list(?) ORDER BY id`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var from, ref, to, onDelete string
		if err := rows.Scan(&from, &ref, &to, &onDelete); err != nil {
			t.Fatal(err)
		}
		out = append(out, from+"->"+ref+"."+to+" "+onDelete)
	}
	return out
}

// The module's tables must keep the shape of the daemon's, so rows imported
// from the daemon fit and a later change to the daemon's legacy tables cannot
// silently diverge. The only differences are the documented ones.
func TestSchemaMatchesDaemonLegacyTables(t *testing.T) {
	t.Parallel()
	daemon := storetest.Open(t).DB
	st := newContractStore(t, importNow)
	for _, table := range schemaTables {
		want := tableShape(t, daemon, table, schemaDroppedColumns[table])
		got := tableShape(t, st.db, table, nil)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s columns differ:\nmodule: %q\ndaemon: %q", table, got, want)
		}
		if g, w := indexSQL(t, st.db, table), indexSQL(t, daemon, table); !reflect.DeepEqual(g, w) {
			t.Errorf("%s indexes differ:\nmodule: %q\ndaemon: %q", table, g, w)
		}
		if g, w := foreignKeys(t, st.db, table), foreignKeys(t, daemon, table); !reflect.DeepEqual(g, w) {
			t.Errorf("%s foreign keys differ:\nmodule: %q\ndaemon: %q", table, g, w)
		}
	}
	// Table constraints (CHECK) of the tables that lost nothing are identical.
	for _, table := range []string{"script_runs", "script_result_outbox"} {
		var g, w string
		if err := st.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&g); err != nil {
			t.Fatal(err)
		}
		if err := daemon.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&w); err != nil {
			t.Fatal(err)
		}
		if normalizeSQL(g) != normalizeSQL(w) {
			t.Errorf("%s definition differs:\nmodule: %s\ndaemon: %s", table, normalizeSQL(g), normalizeSQL(w))
		}
	}
}

func TestSchemaHasMetaAndNoDaemonForeignKeys(t *testing.T) {
	t.Parallel()
	st := newContractStore(t, importNow)
	if got := tableShape(t, st.db, "meta", nil); !reflect.DeepEqual(got, []string{
		"key TEXT notnull=0 default=<none> pk=1",
		"value TEXT notnull=1 default=<none> pk=0",
	}) {
		t.Fatalf("meta = %q", got)
	}
	for _, table := range schemaTables {
		for _, fk := range foreignKeys(t, st.db, table) {
			if !strings.Contains(fk, "->scripts.id") {
				t.Errorf("%s has a foreign key outside the module: %s", table, fk)
			}
		}
	}
}
