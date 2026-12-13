package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestHandoverTables(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	if len(handoverTables) != 30 || len(handoverCounters) != 14 {
		t.Fatalf("got %d tables and %d counters", len(handoverTables), len(handoverCounters))
	}
	// The schema test separately verifies parent-before-child creation order.
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE type='table' AND (name='tasks' OR name GLOB 'task_*') ORDER BY rowid", handoverTables...)
	var counters []string
	for table, key := range handoverCounters {
		counters = append(counters, table+"."+key)
	}
	slices.Sort(counters)
	checkSchemaRows(t, db.reader, taskSchema+`SELECT o.name||'.'||c.name FROM objects o, pragma_table_info(o.name) c
		WHERE o.type='table' AND o.sql LIKE '%AUTOINCREMENT%' AND c.pk=1 AND c.type='INTEGER' ORDER BY 1`, counters...)
}

type tableStep struct {
	after  int64
	page   modproto.HandoverResponse
	err    error
	before func()
}

type tableSource struct {
	t     *testing.T
	db    *database
	table string
	steps []tableStep
}

func (s *tableSource) Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error) {
	s.t.Helper()
	if len(s.steps) == 0 || s.steps[0].after != after || table != s.table || limit != 4 {
		s.t.Fatalf("unexpected handover call for %q after %d limit %d", table, after, limit)
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.db.writer.PingContext(probe); err != nil || s.db.reader.Stats().InUse != 0 {
		s.t.Fatalf("connection held during handover: %v", err)
	}
	if step.before != nil {
		step.before()
	}
	return step.page, step.err
}

func (s *tableSource) HandoverDone(context.Context, string) error {
	s.t.Fatal("single-table import acknowledged the handover")
	return nil
}

func loadTableSteps(t *testing.T, ctx context.Context, db *database, table string, steps ...tableStep) error {
	t.Helper()
	source := &tableSource{t, db, table, steps}
	err := db.loadHandoverTable(ctx, source, table, 4)
	if len(source.steps) != 0 {
		t.Fatalf("%d steps left, err=%v", len(source.steps), err)
	}
	return err
}

func reopenHandoverDB(t *testing.T, db *database, dir string) *database {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return openTestDatabase(t, dir)
}

func handoverTask(id int64) map[string]any {
	key := strconv.FormatInt(id, 10)
	return map[string]any{
		"id": json.Number(key), "task_key": "Q-" + key, "queue_prefix": "Q", "parent_id": nil,
		"position": json.Number("-9223372036854775808"), "priority": "P2", "title": "A\x00B", "description": "",
		"status": "open", "pull_request": "", "author": "user:a", "customer": "user:a", "group_name": "",
		"assignee": "", "manual_block_reason": "", "workflow_version_id": nil, "workflow_status": "",
		"workflow_revision": nil, "revision": json.Number("1"), "created_at": "0001-01-01T00:00:00.000000000Z",
		"updated_at": "", "completed_at": "", "started_at": "", "workflow_digest": nil, "workflow_paused_reason": "",
		"workflow_owner_kind": "", "open_blockers": json.Number("0"), "budget_usd": json.Number("0.125"),
	}
}

func seedHandoverQueue(t *testing.T, db *database) {
	t.Helper()
	if _, err := db.writer.Exec("INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('Q','Q','','')"); err != nil {
		t.Fatal(err)
	}
}

func taskPage(next, seq int64, rows ...map[string]any) modproto.HandoverResponse {
	return modproto.HandoverResponse{Next: next, Sequence: &seq, Rows: rows}
}

func TestHandoverTableValues(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	seedHandoverQueue(t, db)
	const large = 9007199254740993
	child := handoverTask(1)
	child["parent_id"] = json.Number("9007199254740993")
	first := taskPage(1, math.MaxInt64, child)
	first.More = true
	parent, small, big := handoverTask(large), handoverTask(large+1), handoverTask(large+2)
	parent["budget_usd"] = json.Number("12")
	small["budget_usd"] = json.Number("5e-324")
	big["budget_usd"] = json.Number("1.7976931348623157e308")
	last := modproto.HandoverResponse{Next: large + 2, Rows: []map[string]any{parent, small, big}}
	if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: first}, tableStep{after: 1, page: last}); err != nil {
		t.Fatal(err)
	}
	db = reopenHandoverDB(t, db, dir)
	checkSchemaRows(t, db.reader, `SELECT id FROM tasks ORDER BY id`, "1", "9007199254740993", "9007199254740994", "9007199254740995")
	checkSchemaRows(t, db.reader, `SELECT title FROM tasks WHERE parent_id=9007199254740993
		AND position=-9223372036854775808 AND workflow_digest IS NULL AND workflow_status=''
		AND created_at='0001-01-01T00:00:00.000000000Z'`, "A\x00B")
	checkSchemaRows(t, db.reader, `SELECT budget_usd FROM tasks WHERE typeof(budget_usd)='real' ORDER BY id`, "0.125", "12", "5e-324", "1.7976931348623157e+308")
	checkSchemaRows(t, db.reader, "SELECT seq FROM sqlite_sequence WHERE name='tasks'", "9223372036854775807")
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=0", "tasks")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_stage_*'")
	checkSchemaRows(t, db.reader, "SELECT singleton FROM handover_ready")
}

func checkUnloadedTasks(t *testing.T, db *database) {
	t.Helper()
	checkSchemaRows(t, db.reader, "SELECT id FROM tasks")
	checkSchemaRows(t, db.reader, "SELECT seq FROM sqlite_sequence WHERE name='tasks'")
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables")
	checkSchemaRows(t, db.reader, "SELECT singleton FROM handover_ready")
}

func TestHandoverTableInvalidRows(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	seedHandoverQueue(t, db)
	for _, tc := range []struct {
		column string
		value  any
	}{
		{"id", nil}, {"id", json.Number("0")}, {"id", json.Number("-1")}, {"title", nil},
		{"revision", "1"}, {"revision", float64(1)}, {"revision", json.Number("1.0")},
		{"position", json.Number("9223372036854775808")}, {"parent_id", true},
		{"budget_usd", "1"}, {"budget_usd", float64(1)}, {"budget_usd", json.Number("NaN")},
		{"budget_usd", json.Number("1e400")}, {"budget_usd", json.Number("1e-500")}, {"title", json.Number("123")},
		{"title", []byte("private")}, {"title", "\xff"}, {"rowid", json.Number("42")},
		{"private); DROP TABLE tasks; --", "private"},
	} {
		row := handoverTask(1)
		row[tc.column] = tc.value
		err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(1, 1, row)})
		if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "9223372036854775808") {
			t.Fatalf("invalid %s %T: %v", tc.column, tc.value, err)
		}
	}
	for _, name := range []string{"id", "workflow_status", "workflow_version_id"} {
		row := handoverTask(1)
		delete(row, name)
		if name == "workflow_status" {
			row["WORKFLOW_STATUS"] = nil
		}
		if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(1, 1, row)}); err == nil {
			t.Errorf("missing %s accepted", name)
		}
	}
	for _, name := range []string{"tasks; DROP TABLE private", "handover_tables", "sqlite_sequence", "agents"} {
		if err := loadTableSteps(t, t.Context(), db, name); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected table: %v", err)
		}
	}
	db = reopenHandoverDB(t, db, dir)
	checkUnloadedTasks(t, db)
	checkSchemaRows(t, db.reader, "SELECT count(*) FROM handover_stage_tasks", "0")
}

func TestHandoverTableInvalidPages(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	seedHandoverQueue(t, db)
	row := handoverTask(1)
	first := taskPage(1, 10, row)
	first.More = true
	for _, tc := range []struct {
		name string
		step tableStep
	}{
		{"nil rows", tableStep{page: taskPage(0, 0)}},
		{"empty with more", tableStep{page: modproto.HandoverResponse{Rows: []map[string]any{}, Sequence: first.Sequence, More: true}}},
		{"oversized", tableStep{page: taskPage(5, 5, handoverTask(1), handoverTask(2), handoverTask(3), handoverTask(4), handoverTask(5))}},
		{"empty advances", tableStep{page: taskPage(1, 0, []map[string]any{}...)}},
		{"missing sequence", tableStep{page: modproto.HandoverResponse{Next: 1, Rows: first.Rows}}},
		{"missing empty sequence", tableStep{page: modproto.HandoverResponse{Rows: []map[string]any{}}}},
		{"negative sequence", tableStep{page: taskPage(0, -1, []map[string]any{}...)}},
		{"low sequence", tableStep{page: taskPage(1, 0, row)}},
		{"stalled first", tableStep{page: taskPage(0, 1, row)}},
		{"stalled last", tableStep{after: 1, page: modproto.HandoverResponse{Next: 1, Rows: []map[string]any{handoverTask(2)}}}},
		{"done", tableStep{page: modproto.HandoverResponse{Done: true, Rows: []map[string]any{}}}},
		{"empty continuation", tableStep{after: 1, page: modproto.HandoverResponse{Next: 1, Rows: []map[string]any{}}}},
		{"repeated sequence", tableStep{after: 1, page: taskPage(2, 2, handoverTask(2))}},
		{"remote failure", tableStep{after: 1, err: errors.New("private")}},
		{"other conflict", tableStep{err: &modkit.CoreError{Status: http.StatusConflict, Code: "other"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []tableStep{tc.step}
			if tc.step.after > 0 {
				steps = slices.Insert(steps, 0, tableStep{page: first})
			}
			if err := loadTableSteps(t, t.Context(), db, "tasks", steps...); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("invalid handover: %v", err)
			}
			checkUnloadedTasks(t, db)
		})
	}
}

func TestHandoverTableRestart(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	seedHandoverQueue(t, db)
	first := taskPage(1, 99, handoverTask(1))
	first.More = true
	conflict := &modkit.CoreError{Status: http.StatusConflict, Code: modproto.CodeHandoverRestarted}
	checkStaged := func() {
		checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks", "1")
		checkUnloadedTasks(t, db)
	}
	err := loadTableSteps(t, t.Context(), db, "tasks",
		tableStep{err: conflict},
		tableStep{page: first},
		tableStep{after: 1, err: conflict, before: checkStaged},
		tableStep{page: taskPage(2, 7, handoverTask(2)), before: func() {
			checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks")
		}})
	if err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, db.reader, "SELECT id FROM tasks", "2")
	checkSchemaRows(t, db.reader, "SELECT seq FROM sqlite_sequence WHERE name='tasks'", "7")
	if err := loadTableSteps(t, t.Context(), db, "task_event_cursor",
		tableStep{err: conflict}, tableStep{err: conflict}, tableStep{err: conflict}); err == nil {
		t.Fatal("accepted three failed attempts")
	}
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables", "tasks")
}

func TestHandoverTableInterrupted(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	seedHandoverQueue(t, db)
	first := taskPage(1, 99, handoverTask(1))
	first.More = true
	middle := modproto.HandoverResponse{Next: 2, Rows: []map[string]any{handoverTask(2)}, More: true}
	err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: first}, tableStep{after: 1, page: middle}, tableStep{after: 2, err: errors.New("interrupted")})
	if err == nil {
		t.Fatal("accepted interrupted pass")
	}
	db = reopenHandoverDB(t, db, dir)
	checkUnloadedTasks(t, db)
	checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks ORDER BY id", "1", "2")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = loadTableSteps(t, ctx, db, "tasks", tableStep{page: first}, tableStep{after: 1, page: middle, before: cancel})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pass: %v", err)
	}
	db = reopenHandoverDB(t, db, dir)
	if err := loadTableSteps(t, ctx, db, "tasks"); !errors.Is(err, context.Canceled) {
		t.Fatalf("already cancelled: %v", err)
	}
	checkUnloadedTasks(t, db)
	checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks", "1")
	if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(3, 3, handoverTask(3))}); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, db.reader, "SELECT id FROM tasks", "3")
	checkSchemaRows(t, db.reader, "SELECT seq FROM sqlite_sequence WHERE name='tasks'", "3")
}

func TestHandoverTableRollback(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	seedHandoverQueue(t, db)
	child := handoverTask(1)
	child["parent_id"] = json.Number("2")
	duplicate := handoverTask(2)
	duplicate["task_key"] = "Q-1"
	if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(2, 5, child, duplicate)}); err == nil {
		t.Fatal("accepted duplicate unique key")
	}
	db = reopenHandoverDB(t, db, dir)
	checkUnloadedTasks(t, db)
	checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks ORDER BY id", "1", "2")
	err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(1, 5, child)})
	if err == nil || !strings.Contains(err.Error(), "commit") {
		t.Fatalf("expected deferred parent failure at commit, got %v", err)
	}
	db = reopenHandoverDB(t, db, dir)
	checkUnloadedTasks(t, db)
	checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks", "1")
	if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: taskPage(2, 8, child, handoverTask(2))}); err != nil {
		t.Fatal(err)
	}
	db = reopenHandoverDB(t, db, dir)
	checkSchemaRows(t, db.reader, "SELECT id FROM tasks ORDER BY id", "1", "2")
	checkSchemaRows(t, db.reader, "SELECT seq FROM sqlite_sequence WHERE name='tasks'", "8")
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables", "tasks")
	checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_stage_*'")
}

func TestHandoverTableDestination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		table, seed string
	}{
		{"tasks", "INSERT INTO handover_tables(table_name) VALUES('tasks')"},
		{"task_event_cursor", "INSERT INTO task_event_cursor VALUES('customer', 1)"},
		{"tasks", "INSERT INTO sqlite_sequence(name,seq) VALUES('tasks',1)"},
		{"tasks", "INSERT INTO sqlite_sequence(name,seq) VALUES('tasks',0),('tasks',0)"},
	} {
		db := openTestDatabase(t, privateDatabaseDir(t))
		if _, err := db.writer.Exec(tc.seed); err != nil {
			t.Fatal(err)
		}
		if err := loadTableSteps(t, t.Context(), db, tc.table); err == nil {
			t.Fatal("accepted conflicting history")
		}
		checkSchemaRows(t, db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_stage_*'")
	}
}

func TestHandoverTableEmptyAndImplicitKeys(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	db := openTestDatabase(t, dir)
	empty := []map[string]any{}
	for table, seq := range map[string]int64{"tasks": 0, "task_events": 420} {
		if err := loadTableSteps(t, t.Context(), db, table, tableStep{page: taskPage(0, seq, empty...)}); err != nil {
			t.Fatal(err)
		}
	}
	row := map[string]any{"name": "customer", "seq": json.Number("7")}
	if err := loadTableSteps(t, t.Context(), db, "task_event_cursor", tableStep{page: taskPage(42, 1, row)}); err == nil {
		t.Fatal("nonzero counter on table without AUTOINCREMENT")
	}
	if err := loadTableSteps(t, t.Context(), db, "task_event_cursor", tableStep{page: taskPage(42, 0, row)}); err != nil {
		t.Fatal(err)
	}
	db = reopenHandoverDB(t, db, dir)
	checkSchemaRows(t, db.reader, "SELECT rowid FROM task_event_cursor WHERE name='customer' AND seq=7", "1")
	checkSchemaRows(t, db.reader, "SELECT name||'.'||seq FROM sqlite_sequence ORDER BY name", "task_events.420", "tasks.0")
	checkSchemaRows(t, db.reader, "SELECT table_name FROM handover_tables ORDER BY table_name", "task_event_cursor", "task_events", "tasks")
	if _, err := db.writer.Exec("INSERT INTO task_events(event_id,queue_prefix,kind,actor,created_at) VALUES('e','','','','')"); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, db.reader, "SELECT sequence FROM task_events", "421")
}

func TestHandoverTableExplicitCursors(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	seedHandoverQueue(t, db)
	for _, page := range []modproto.HandoverResponse{
		taskPage(2, 2, handoverTask(1)),
		taskPage(1, 2, handoverTask(2), handoverTask(1)),
		taskPage(2, 2, handoverTask(2), handoverTask(2)),
	} {
		if err := loadTableSteps(t, t.Context(), db, "tasks", tableStep{page: page}); err == nil {
			t.Fatal("accepted inconsistent explicit key")
		}
		checkSchemaRows(t, db.reader, "SELECT id FROM handover_stage_tasks")
	}
	for _, id := range []any{nil, json.Number("0"), json.Number("-1"), json.Number("2")} {
		row := map[string]any{"singleton": id, "last_message_sequence": json.Number("42")}
		if err := loadTableSteps(t, t.Context(), db, "task_workflow_ingress_state", tableStep{page: taskPage(1, 0, row)}); err == nil {
			t.Fatal("accepted invalid singleton")
		}
		checkSchemaRows(t, db.reader, "SELECT singleton FROM handover_stage_task_workflow_ingress_state")
	}
}
