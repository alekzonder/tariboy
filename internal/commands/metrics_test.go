package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/gateway"
	"github.com/alekzonder/tariboy/internal/metrics"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/version"
)

// metricsFixture stores one done task without a workflow and its AI request.
func metricsFixture(t *testing.T) *registry.Ctx {
	t.Helper()
	c, _, _ := ctxWithStore(t)
	db := c.Store.DB
	at := time.Now().UTC().Add(-2 * time.Hour)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('DEV', 'Dev', ?, ?)`, []any{fmtTime(at), fmtTime(at)}},
		{`INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, created_at, updated_at, started_at, completed_at)
			VALUES (1, 'DEV-1', 'DEV', 'one', 'done', 'user:customer', 'user:customer', ?, ?, ?, ?)`,
			[]any{fmtTime(at), fmtTime(at), fmtTime(at), fmtTime(at.Add(90 * time.Minute))}},
		{`INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
			VALUES ('it-1', 'alice', 'manual', 'done', ?, 'developer:latest', '1.0.0', 'sha1')`, []any{fmtTime(at)}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	aiproxy.NewStore(c.Store, nil).Insert(aiproxy.AIRequest{ID: "r1", TS: fmtTime(at.Add(time.Minute)), Agent: "alice",
		Iteration: "it-1", ImageName: "developer", InputTokens: 10, CostUSD: 0.25, Status: "ok", TaskID: "DEV-1"})
	svc := tasks.NewService(db, "customer", nil)
	svc.SetReader(c.Store.Reader())
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Metrics: svc})
	gw := tasksModuleGateway(t, registry.New(), tasksModuleManifest(t, m.FullManifest()), m.Handler())
	c.TaskServices = taskproto.Services{Call: gw.CallService}
	return c
}

func fmtTime(t time.Time) string { return t.Format("2006-01-02T15:04:05.000000000Z") }

func TestMetricsTaskCommand(t *testing.T) {
	t.Parallel()
	c := metricsFixture(t)
	if _, err := c.Store.DB.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('OLD-1', 1, ?)`, fmtTime(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DEV-1", "OLD-1"} {
		res, err := h(t, "metrics.task")(c, registry.Params{"key": key})
		if err != nil {
			t.Fatal(err)
		}
		m := res.(metrics.TaskMetrics)
		if m.Key != "DEV-1" || m.LeadTimeS.Value != 5400 || m.Usage.Iterations != 1 || m.Usage.CostUSD != 0.25 {
			t.Fatalf("%s: metrics = %+v", key, m)
		}
	}
	_, err := h(t, "metrics.task")(c, registry.Params{"key": "DEV-9"})
	if status, code, _, _, ok := api.ErrorResponse(err); !ok || status != 404 || code != "not_found" {
		t.Fatalf("unknown task: %v", err)
	}
}

func TestMetricsTaskCommandSnapshotFailures(t *testing.T) {
	t.Parallel()
	const fields = `"title":"","status":"open","customer":"","workflow_digest":"","started_at":"","completed_at":"","customer_questions":0,`
	const task = `{` + fields + `"id":1,"key":"DEV-1","aliases":[],"visits":[],"changes":[]}`
	for _, tt := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"unavailable", "", 503, "module_unavailable"},
		{"typed failure", `{"ok":false,"error":{"code":"snapshot_failed","message":"snapshot failed"}}`, 500, "snapshot_failed"},
		{"malformed envelope", `{"ok":true}`, 500, "internal"},
		{"missing tasks", `{"ok":true,"result":{"workflows":[]}}`, 500, "internal"},
		{"null tasks", `{"ok":true,"result":{"tasks":null,"workflows":[]}}`, 500, "internal"},
		{"missing workflows", `{"ok":true,"result":{"tasks":[]}}`, 500, "internal"},
		{"multiple tasks", `{"ok":true,"result":{"tasks":[` + task + `,` + task + `],"workflows":[]}}`, 500, "internal"},
		{"empty task", `{"ok":true,"result":{"tasks":[{}],"workflows":[]}}`, 500, "internal"},
		{"null task", `{"ok":true,"result":{"tasks":[null],"workflows":[]}}`, 500, "internal"},
		{"missing task id", `{"ok":true,"result":{"tasks":[{` + fields + `"key":"DEV-1","aliases":[],"visits":[],"changes":[]}],"workflows":[]}}`, 500, "internal"},
		{"missing task key", `{"ok":true,"result":{"tasks":[{` + fields + `"id":1,"aliases":["DEV-1"],"visits":[],"changes":[]}],"workflows":[]}}`, 500, "internal"},
		{"missing aliases", `{"ok":true,"result":{"tasks":[{` + fields + `"id":1,"key":"DEV-1","visits":[],"changes":[]}],"workflows":[]}}`, 500, "internal"},
		{"null visits", `{"ok":true,"result":{"tasks":[{` + fields + `"id":1,"key":"DEV-1","aliases":[],"visits":null,"changes":[]}],"workflows":[]}}`, 500, "internal"},
		{"missing changes", `{"ok":true,"result":{"tasks":[{` + fields + `"id":1,"key":"DEV-1","aliases":[],"visits":[]}],"workflows":[]}}`, 500, "internal"},
		{"unrelated task", `{"ok":true,"result":{"tasks":[{` + fields + `"id":2,"key":"DEV-2","aliases":["Dev-1"],"visits":[],"changes":[]}],"workflows":[]}}`, 500, "internal"},
		{"empty snapshot", `{"ok":true,"result":{"tasks":[],"workflows":[]}}`, 404, "not_found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _, _ := ctxWithStore(t)
			c.Log = slog.New(slog.DiscardHandler)
			gw := gateway.New(registry.New(), nil, nil, nil, nil)
			if tt.body != "" {
				m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Metrics: tasks.NewService(c.Store.DB, "customer", nil)})
				gw = tasksModuleGateway(t, registry.New(), tasksModuleManifest(t, m.FullManifest()), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tt.code == "snapshot_failed" {
						w.WriteHeader(tt.status)
					}
					fmt.Fprint(w, tt.body)
				}))
			}
			c.TaskServices = taskproto.Services{Call: gw.CallService}
			rec := httptest.NewRecorder()
			const path = "/api/metrics/tasks/DEV-1"
			api.NewServer(testRegistry(), c).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			_, err := decodeTaskAnswer(t, path, rec)
			if status, code, _, _, ok := api.ErrorResponse(err); !ok || status != tt.status || code != tt.code {
				t.Fatalf("snapshot failure = %d %v, want %d %s", status, err, tt.status, tt.code)
			}
		})
	}
}

func TestMetricsServerCommand(t *testing.T) {
	t.Parallel()
	c := metricsFixture(t)
	res, err := h(t, "metrics.server")(c, registry.Params{"image": "developer:1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	r := res.(metrics.MetricsReport)
	if r.Total.Tasks.Done != 1 || r.Total.Usage.Iterations != 1 || len(r.Images) != 1 {
		t.Fatalf("report = %+v", r)
	}
	for _, bad := range []registry.Params{{"image": "developer:"}, {"since": "yesterday"}, {"workflow": ":1"}} {
		_, err := h(t, "metrics.server")(c, bad)
		if status, _, _, _, ok := api.ErrorResponse(err); !ok || status != 400 {
			t.Fatalf("%v: err = %v", bad, err)
		}
	}
}

type metricsServiceBackend func() *http.Response

func (backend metricsServiceBackend) Do(string, *http.Request) (*http.Response, error) {
	return backend(), nil
}

func TestMetricsCommandsRejectIncompleteSnapshots(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, result string }{
		{"null workflow", `{"tasks":[],"workflows":[null]}`},
		{"incomplete task", `{"tasks":[{"id":1,"key":"DEV-1","aliases":[],"visits":[],"changes":[]}],"workflows":[]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _, _ := ctxWithStore(t)
			c.Log = slog.New(slog.DiscardHandler)
			m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Metrics: tasks.NewService(c.Store.DB, "customer", nil)})
			gw := tasksModuleGateway(t, registry.New(), tasksModuleManifest(t, m.FullManifest()), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"ok":true,"result":%s}`, tt.result)
			}))
			// Count every connection returned to the pool after snapshot B.
			db := c.Store.Reader()
			db.SetMaxIdleConns(0)
			var closed int64
			c.TaskServices = taskproto.Services{Call: func(ctx context.Context, module, name string, in, out any) error {
				err := gw.CallService(ctx, module, name, in, out)
				closed = db.Stats().MaxIdleClosed
				return err
			}}
			handler := api.NewServer(testRegistry(), c).Handler()
			for _, path := range []string{"/api/metrics/tasks/DEV-1", "/api/metrics"} {
				closed = -1
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				_, err := decodeTaskAnswer(t, path, rec)
				if status, code, _, _, ok := api.ErrorResponse(err); !ok || status != 500 || code != "internal" {
					t.Errorf("%s: got %d %v, want 500 internal", path, status, err)
				}
				if got := db.Stats().MaxIdleClosed; got != closed {
					t.Errorf("%s: core reads after failed snapshot, closed connections %d → %d", path, closed, got)
				}
			}
		})
	}
}

func TestMetricsServerReportSnapshotFailures(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, body, code, protocolError string
		status                          int
	}{
		{"unavailable", "", "", "", 0},
		{"typed failure", `{"ok":false,"error":{"code":"snapshot_failed","message":"snapshot failed"}}`, "snapshot_failed", "", 500},
		{"other 503", `{"ok":false,"error":{"code":"snapshot_failed","message":"snapshot failed"}}`, "snapshot_failed", "", 503},
		{"other status", `{"ok":false,"error":{"code":"module_unavailable","message":"snapshot failed"}}`, "module_unavailable", "", 500},
		{"malformed envelope", `{"ok":true}`, "", "invalid service success envelope", 200},
		{"malformed result", `{"ok":true,"result":{"workflows":[]}}`, "", "metrics snapshot requires tasks and workflows arrays", 200},
		{"oversized result", `{"ok":true,"result":{"tasks":[],"workflows":[]}}`, "", "service response exceeds", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := metricsFixture(t)
			c.Log = slog.New(slog.DiscardHandler)
			gw := gateway.New(registry.New(), nil, nil, nil, nil)
			if tt.body != "" {
				m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Metrics: tasks.NewService(c.Store.DB, "customer", nil)})
				backend := metricsServiceBackend(func() *http.Response {
					length := int64(len(tt.body))
					if tt.name == "oversized result" {
						length = (64 << 20) + 1
					}
					return &http.Response{StatusCode: tt.status, ContentLength: length, Body: io.NopCloser(strings.NewReader(tt.body))}
				})
				reg := registry.New()
				mustGroup(reg, "workflow", "Build and inspect workflow images")
				gw = gateway.New(reg, backend, nil, nil, nil)
				if err := gw.Activate(tasksModuleManifest(t, m.FullManifest())); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			c.TaskServices = taskproto.Services{Call: func(ctx context.Context, module, name string, in, out any) error {
				calls++
				// The core reader is no longer needed after a failed Tasks call.
				if err := c.Store.Reader().Close(); err != nil {
					t.Fatal(err)
				}
				return gw.CallService(ctx, module, name, in, out)
			}}
			res, err := h(t, "metrics.server")(c, registry.Params{})
			if calls != 1 {
				t.Fatalf("Tasks calls = %d, want 1", calls)
			}
			if tt.body == "" {
				rep, ok := res.(metrics.MetricsReport)
				if err != nil || !ok || rep.Total.Tasks.Done != 0 || rep.Total.Usage.CostUSD != 0.25 {
					t.Fatalf("core-only response = %+v, %v", res, err)
				}
				return
			}
			if tt.protocolError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.protocolError) {
					t.Fatalf("snapshot failure = %v, want %q", err, tt.protocolError)
				}
				return
			}
			if status, code, _, _, ok := api.ErrorResponse(err); !ok || status != tt.status || code != tt.code {
				t.Fatalf("snapshot failure = %d %v, want %d %s", status, err, tt.status, tt.code)
			}
		})
	}
}

func TestMetricsPrintsHoursAndMinutes(t *testing.T) {
	t.Parallel()
	c := metricsFixture(t)
	res, err := h(t, "metrics.task")(c, registry.Params{"key": "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printTaskMetrics(&out, res.(metrics.TaskMetrics)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"lead time", "1h 30m", "quality", "-", "alice", "developer:latest", "1.0.0"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("task output has no %q:\n%s", want, out.String())
		}
	}
	rep, err := h(t, "metrics.server")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := printReport(&out, rep.(metrics.MetricsReport)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"total", "alice", "developer", "1.0.0", "none", "1h 30m", "0.25"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report output has no %q:\n%s", want, out.String())
		}
	}
	if got := formatDuration(metrics.MetricsNullSeconds{Value: 12*3600 + 5*60 + 59, Valid: true}); got != "12h 05m" {
		t.Fatalf("duration = %q", got)
	}
	if got := formatDuration(metrics.MetricsNullSeconds{}); got != "-" {
		t.Fatalf("null duration = %q", got)
	}
}

func TestMetricsReportPrintsCostWithoutTask(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	rep := metrics.MetricsReport{Total: metrics.MetricsSlice{Usage: metrics.MetricsUsage{Iterations: 3, CostUSD: 2.5},
		UsageWithoutTask: metrics.MetricsUsage{Iterations: 1, CostUSD: 0.75}}}
	if err := printReport(&out, rep); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	header, total := strings.Fields(lines[1]), strings.Fields(lines[2])
	at := -1
	for i, h := range header {
		if h == "NO_TASK_COST_USD" {
			at = i
		}
	}
	if at < 1 || header[at-1] != "COST_USD" || len(total) != len(header) || total[at-1] != "2.5" || total[at] != "0.75" {
		t.Fatalf("report output:\n%s", out.String())
	}
}

func init() { typedCallSets["metrics"] = metricsTypedCalls }

func metricsTypedCalls(t *testing.T) (*registry.Ctx, []typedCall) {
	return metricsFixture(t), []typedCall{
		{"GET", "/api/metrics/tasks/{key}", "/api/metrics/tasks/DEV-1", nil},
		{"GET", "/api/metrics", "/api/metrics", nil},
		{"GET", "/api/metrics", "/api/metrics?agent=nobody", nil},
	}
}
