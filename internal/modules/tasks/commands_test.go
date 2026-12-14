package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
)

// call posts one command to h as the gateway does and returns the status and
// the decoded envelope.
func call(t *testing.T, h http.Handler, principal, path string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"params": params})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/commands/"+path, bytes.NewReader(body))
	req.Header.Set(modproto.HeaderCaller, "operator")
	if principal != "" {
		req.Header.Set(modproto.HeaderPrincipal, principal)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v in %s", path, err, rec.Body)
	}
	return rec.Code, out
}

// mustCall is call that requires a 200 and returns the result.
func mustCall(t *testing.T, h http.Handler, path string, params map[string]any) map[string]any {
	t.Helper()
	code, out := call(t, h, "user:customer", path, params)
	if code != http.StatusOK {
		t.Fatalf("%s = %d %v", path, code, out)
	}
	result, _ := out["result"].(map[string]any)
	return result
}

func newService(t *testing.T) *tasks.Service {
	t.Helper()
	return testService(taskstest.Open(t), storetest.Open(t), nil)
}

func testService(private *taskstest.Store, core *store.Store, clock func() time.Time) *tasks.Service {
	svc := tasks.NewService(private.DB, "customer", clock)
	svc.SetReader(private.Reader())
	svc.SetAgentSource(storetest.AgentSource(core.Reader()))
	return svc
}

func TestCommandsRunAsTheCustomerOfThePrincipalHeader(t *testing.T) {
	t.Parallel()
	h := New(Config{Version: "0.200.0", Control: newService(t)}).Handler()
	mustCall(t, h, "tasks.queue.create", map[string]any{"prefix": "ABC", "name": "Alpha"})
	task := mustCall(t, h, "tasks.create", map[string]any{"queue": "ABC", "title": "First"})
	key, _ := task["key"].(string)
	if key == "" {
		t.Fatalf("created task = %v", task)
	}
	detail := mustCall(t, h, "tasks.get", map[string]any{"key": key})
	got, _ := detail["task"].(map[string]any)
	if got["key"] != key || got["title"] != "First" || got["author"] != "user:customer" {
		t.Fatalf("tasks.get = %v", detail)
	}

	// An agent principal acts as that agent: an agent may not create a queue.
	code, out := call(t, h, "agent:alice", "tasks.queue.create", map[string]any{"prefix": "DEF", "name": "Delta"})
	if code != http.StatusForbidden {
		t.Fatalf("agent tasks.queue.create = %d %v", code, out)
	}
}

func TestCommandsRefuseAnUnknownPrincipal(t *testing.T) {
	t.Parallel()
	h := New(Config{Version: "0.200.0", Control: newService(t)}).Handler()
	for _, principal := range []string{"", "operator", "user:", "agent:", "system:tasks"} {
		code, out := call(t, h, principal, "tasks.queue.list", nil)
		e, _ := out["error"].(map[string]any)
		if code != http.StatusForbidden || e["code"] != "forbidden" || e["message"] != "unknown principal" {
			t.Errorf("principal %q: %d %v", principal, code, out)
		}
	}
}

func TestCommandsWithoutControlAreUnavailable(t *testing.T) {
	t.Parallel()
	code, out := call(t, New(Config{Version: "0.200.0"}).Handler(), "user:customer", "tasks.queue.list", nil)
	e, _ := out["error"].(map[string]any)
	if code != http.StatusServiceUnavailable || e["code"] != modproto.CodeModuleUnavailable || e["message"] != "module tasks is unavailable" {
		t.Fatalf("nil control: %d %v", code, out)
	}
}

func TestCommandsReadNumbersAfterTheJSONHop(t *testing.T) {
	t.Parallel()
	h := New(Config{Version: "0.200.0", Control: newService(t)}).Handler()
	// The owners arrive as comma-separated text and as a JSON array.
	for prefix, owners := range map[string]any{"QS": "bob, alice", "QA": []any{"bob", "alice"}} {
		q := mustCall(t, h, "tasks.queue.create", map[string]any{"prefix": prefix, "name": "Queue", "owners": owners})
		if !reflect.DeepEqual(q["owners"], []any{"bob", "alice"}) {
			t.Fatalf("owners %v: queue = %v", owners, q)
		}
	}
	// The revision arrives as a JSON number and as numeric text.
	q := mustCall(t, h, "tasks.queue.update", map[string]any{"prefix": "QS", "name": "Renamed", "revision": float64(1)})
	if q["name"] != "Renamed" || q["revision"] != float64(2) {
		t.Fatalf("update with a number = %v", q)
	}
	q = mustCall(t, h, "tasks.queue.update", map[string]any{"prefix": "QS", "description": "text", "revision": "2"})
	if q["description"] != "text" || q["revision"] != float64(3) {
		t.Fatalf("update with text = %v", q)
	}
	task := mustCall(t, h, "tasks.create", map[string]any{"queue": "QS", "title": "T"})
	key := task["key"].(string)
	mustCall(t, h, "tasks.comments.add", map[string]any{"key": key, "body": "one"})
	all := mustCall(t, h, "tasks.events", map[string]any{"key": key})
	one := mustCall(t, h, "tasks.events", map[string]any{"key": key, "limit": float64(1)})
	if all["count"].(float64) < 2 || one["count"] != float64(1) {
		t.Fatalf("events: all %v, limit 1 %v", all["count"], one["count"])
	}
}

// usageLedger is a Ledger whose AIUsageByLabel answers rows (or err) and
// records the query; its other calls are not used by tasks.activity.
type usageLedger struct {
	tasks.Ledger
	rows  []modproto.AIUsageRow
	err   error
	query modproto.AIUsageQuery
	calls int
}

func (l *usageLedger) AIUsageByLabel(_ context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	l.calls++
	l.query = q
	return l.rows, l.err
}

// TestActivityPassesStoredTimeBoundsToUsage checks that the usage query
// carries the stored-format strings the core hands the AI usage filter: an
// absent bound is "" and the zero instant is a bound, not an open one.
func TestActivityPassesStoredTimeBoundsToUsage(t *testing.T) {
	t.Parallel()
	ledger := &usageLedger{}
	h := New(Config{Version: "0.200.0", Control: newService(t), Ledger: ledger}).Handler()

	mustCall(t, h, "tasks.activity", map[string]any{})
	if ledger.query != (modproto.AIUsageQuery{Label: "task_id"}) {
		t.Fatalf("absent bounds reached the usage query as %+v, want empty bounds", ledger.query)
	}
	mustCall(t, h, "tasks.activity", map[string]any{"until": "0001-01-01T00:00:00Z"})
	want := store.FormatTime(time.Time{})
	if want == "" || ledger.query != (modproto.AIUsageQuery{Label: "task_id", Until: want}) {
		t.Fatalf("zero until reached the usage query as %+v, want until %q", ledger.query, want)
	}
}

// TestActivityFailsWithAnUnreachableLedger: tasks.activity reads its usage
// once through the ledger; when the call fails, the command fails.
func TestActivityFailsWithAnUnreachableLedger(t *testing.T) {
	t.Parallel()
	ledger := &usageLedger{err: modkit.ErrCoreNotReady}
	h := New(Config{Version: "0.200.0", Control: newService(t), Ledger: ledger}).Handler()
	if code, out := call(t, h, "user:customer", "tasks.activity", map[string]any{}); code != http.StatusInternalServerError {
		t.Fatalf("activity with the core unreachable = %d %v", code, out)
	}
	if ledger.calls != 1 {
		t.Fatalf("usage calls = %d; want 1", ledger.calls)
	}
}

func TestActivityMergesUsageRows(t *testing.T) {
	t.Parallel()
	svc := newService(t)
	cfg := Config{Version: "0.200.0", Control: svc}
	h := New(cfg).Handler()
	mustCall(t, h, "tasks.queue.create", map[string]any{"prefix": "ACT", "name": "Activity"})
	key := mustCall(t, h, "tasks.create", map[string]any{"queue": "ACT", "title": "First"})["key"].(string)

	since := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	until := since.Add(2 * time.Hour)
	params := map[string]any{"since": since.Format(time.RFC3339), "until": until.Format(time.RFC3339)}

	// Without a usage function the report has the task events and no usage.
	report := mustCall(t, h, "tasks.activity", params)
	rows, _ := report["tasks"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["requests"] != float64(0) {
		t.Fatalf("report without usage = %v", report)
	}

	ledger := &usageLedger{rows: []modproto.AIUsageRow{{Value: key, Agent: "alice", Iterations: 2, Requests: 3, Tokens: 40, CostUSD: 0.25,
		FirstTS: "2026-01-01T00:00:00.000000000Z", LastTS: "2026-01-01T00:01:00.000000000Z"}}}
	cfg.Ledger = ledger
	h = New(cfg).Handler()
	report = mustCall(t, h, "tasks.activity", params)
	rows, _ = report["tasks"].([]any)
	if len(rows) != 1 {
		t.Fatalf("report = %v", report)
	}
	row := rows[0].(map[string]any)
	if row["requests"] != float64(3) || row["iterations"] != float64(2) || row["tokens"] != float64(40) || row["cost_usd"] != 0.25 {
		t.Fatalf("row = %v", row)
	}
	if !reflect.DeepEqual(row["agents"], []any{"alice"}) {
		t.Fatalf("row agents = %v", row["agents"])
	}
	agents, _ := report["agents"].([]any)
	if len(agents) != 1 || agents[0].(map[string]any)["agent"] != "alice" || agents[0].(map[string]any)["requests"] != float64(3) {
		t.Fatalf("agents = %v", report["agents"])
	}
	if want := (modproto.AIUsageQuery{Label: "task_id", Since: store.FormatTime(since), Until: store.FormatTime(until)}); ledger.query != want {
		t.Fatalf("usage asked for %+v; want %+v", ledger.query, want)
	}
	if report["since"] != since.Format("2006-01-02T15:04:05.000000000Z") {
		t.Fatalf("since = %v", report["since"])
	}

	code, out := call(t, h, "user:customer", "tasks.activity", map[string]any{"since": "yesterday"})
	e, _ := out["error"].(map[string]any)
	if code != http.StatusBadRequest || e["code"] != "bad_time" || e["message"] != "since and until must be RFC 3339 times" {
		t.Fatalf("bad since = %d %v", code, out)
	}
}
