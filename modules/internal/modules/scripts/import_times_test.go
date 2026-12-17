package scripts

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// offsetTimeRows are rows of the three tables for agent bot whose time
// columns hold what an archive of a daemon before the canonical time format
// (0.88.0 and older) can carry: RFC 3339 with an offset or a short fraction.
// The outbox's published_at holds a value that is not a time.
func offsetTimeRows() map[string][]map[string]any {
	return map[string][]map[string]any{
		"scripts": {{"id": "bot-scr-1", "agent": "bot", "name": "poll", "description": "", "command": "true", "mode": "every",
			"interval_seconds": 60, "state": "active",
			"created_at": "2026-01-01T03:00:00+03:00", "next_run_at": "2026-01-01T00:00:05.5Z"}},
		"script_runs": {{"id": "bot-run-1", "script_id": "bot-scr-1", "agent": "bot", "status": "succeeded", "cancel_requested": 0,
			"exit_code": 0, "created_at": "2026-01-01T01:00:00+01:00", "started_at": "2025-12-31T23:00:01-01:00",
			"finished_at": "2026-01-01T00:00:02.123Z", "log_path": ""}},
		"script_result_outbox": {{"idempotency_key": "script-result:bot-run-1", "script_id": "bot-scr-1", "run_id": "bot-run-1",
			"agent": "bot", "payload": "{}", "attempts": 0,
			"next_attempt_at": "2026-01-01T05:30:02+05:30", "published_at": "not a time"}},
	}
}

// canonicalTimes is what offsetTimeRows' time columns must hold once stored.
var canonicalTimes = map[string]map[string]string{
	"scripts":              {"created_at": "2026-01-01T00:00:00.000000000Z", "next_run_at": "2026-01-01T00:00:05.500000000Z"},
	"script_runs":          {"created_at": "2026-01-01T00:00:00.000000000Z", "started_at": "2026-01-01T00:00:01.000000000Z", "finished_at": "2026-01-01T00:00:02.123000000Z"},
	"script_result_outbox": {"next_attempt_at": "2026-01-01T00:00:02.000000000Z", "published_at": "not a time"},
}

// jsonRows passes rows through JSON, as the core delivers them.
func jsonRows(t *testing.T, rows map[string][]map[string]any) map[string][]map[string]any {
	t.Helper()
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string][]map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// assertCanonicalTimes checks every time column of agent's rows against
// canonicalTimes: a time is stored in the canonical layout, a value that is
// not a time is kept as it was (as the daemon's backup restore did).
func assertCanonicalTimes(t *testing.T, st *Store, agent string) {
	t.Helper()
	for table, cols := range canonicalTimes {
		for col, want := range cols {
			var got string
			if err := st.db.QueryRow(`SELECT `+col+` FROM `+table+` WHERE agent=?`, agent).Scan(&got); err != nil {
				t.Fatalf("%s.%s: %v", table, col, err)
			}
			if got != want {
				t.Errorf("%s.%s = %q, want %q", table, col, got, want)
			}
		}
	}
}

// Old archives and old daemon rows can hold times with an offset or a short
// fraction. The module compares stored times as text (next_run_at<=?,
// next_attempt_at<=?), so every way rows enter the store writes the
// canonical layout: an archive's legacy_tables, an archive's module data
// section, and the one-time handover from the daemon.
func TestImportedRowsGetCanonicalTimes(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(exportData{Tables: offsetTimeRows()})
	if err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]modproto.ImportRequest{
		"legacy_tables": {LegacyTables: jsonRows(t, offsetTimeRows())},
		"data":          {Data: data},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newStore(t)
			req.Agent, req.AgentDir = "bot", filepath.Join(t.TempDir(), "agents", "bot")
			if status, env := callHook(t, storeModule(t, st), modproto.HookAgentImport, req); status != 200 {
				t.Fatalf("import = %d %+v", status, env.Error)
			}
			assertCanonicalTimes(t, st, "bot")
		})
	}
	t.Run("handover", func(t *testing.T) {
		t.Parallel()
		st := newImportStore(t)
		core := newFakeCore()
		for table, rows := range offsetTimeRows() {
			core.setRows(t, table, rows)
		}
		if err := st.ImportLegacy(context.Background(), core, ImportOptions{}); err != nil {
			t.Fatal(err)
		}
		assertCanonicalTimes(t, st, "bot")
	})
}

// timeColumns names every time column of the three tables: each column
// whose name ends in _at.
func TestTimeColumnsCoverTheSchema(t *testing.T) {
	t.Parallel()
	st := newStore(t)
	for _, table := range legacyTables {
		rows, err := st.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(name, "_at") {
				want = append(want, name)
			}
		}
		rows.Close()
		got := slices.Clone(timeColumns[table])
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("timeColumns[%s] = %v, schema has %v", table, got, want)
		}
	}
}
