package commands

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/assessments/metrics"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/version"
)

// metricsFixture stores one done task without a workflow and its AI request.
func metricsFixture(t *testing.T) (*store.Store, *gateway.Gateway) {
	t.Helper()
	st := storetest.Open(t)
	private := taskstest.Open(t)
	at := time.Now().UTC().Add(-2 * time.Hour)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('DEV', 'Dev', ?, ?)`, []any{fmtTime(at), fmtTime(at)}},
		{`INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, created_at, updated_at, started_at, completed_at)
			VALUES (1, 'DEV-1', 'DEV', 'one', 'done', 'user:customer', 'user:customer', ?, ?, ?, ?)`,
			[]any{fmtTime(at), fmtTime(at), fmtTime(at), fmtTime(at.Add(90 * time.Minute))}},
		{`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('OLD-1', 1, ?)`, []any{fmtTime(at)}},
	} {
		if _, err := private.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
		VALUES ('it-1', 'alice', 'manual', 'done', ?, 'developer:latest', '1.0.0', 'sha1')`, fmtTime(at)); err != nil {
		t.Fatal(err)
	}
	aiproxy.NewStore(st, nil).Insert(aiproxy.AIRequest{ID: "r1", TS: fmtTime(at.Add(time.Minute)), Agent: "alice",
		Iteration: "it-1", ImageName: "developer", InputTokens: 10, CostUSD: 0.25, Status: "ok", TaskID: "DEV-1"})
	svc := commandTasks(private, nil)
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Metrics: svc})
	gw := tasksModuleGateway(t, dispatch.New(), tasksModuleManifest(t, m.FullManifest()), m.Handler())
	return st, gw
}

func metricsServer(t *testing.T) http.Handler {
	t.Helper()
	st, gw := metricsFixture(t)
	return newAssessmentServer(t, st, gw.CallModuleService)
}

func fmtTime(t time.Time) string { return t.Format("2006-01-02T15:04:05.000000000Z") }

func TestMetricsTaskCommand(t *testing.T) {
	t.Parallel()
	server := metricsServer(t)
	for _, key := range []string{"DEV-1", "OLD-1"} {
		m := assessmentGet[metrics.TaskMetrics](t, server, "/api/metrics/tasks/"+key)
		if m.Key != "DEV-1" || m.LeadTimeS.Value != 5400 || m.Usage.Iterations != 1 || m.Usage.CostUSD != 0.25 {
			t.Fatalf("%s: metrics = %+v", key, m)
		}
	}
	assessmentError(t, server, "/api/metrics/tasks/DEV-9", 404, "not_found")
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
			st := storetest.Open(t)
			gw := gateway.New(dispatch.New(), nil, nil, nil, nil)
			if tt.body != "" {
				gw = tasksModuleGateway(t, dispatch.New(), tasksManifest(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tt.code == "snapshot_failed" {
						w.WriteHeader(tt.status)
					}
					fmt.Fprint(w, tt.body)
				}))
			}
			server := newAssessmentServer(t, st, gw.CallModuleService)
			assessmentError(t, server, "/api/metrics/tasks/DEV-1", tt.status, tt.code)
		})
	}
}

func TestMetricsServerCommand(t *testing.T) {
	t.Parallel()
	server := metricsServer(t)
	r := assessmentGet[metrics.MetricsReport](t, server, "/api/metrics?image=developer:1.0.0")
	if r.Total.Tasks.Done != 1 || r.Total.Usage.Iterations != 1 || len(r.Images) != 1 {
		t.Fatalf("report = %+v", r)
	}
	assessmentError(t, server, "/api/metrics?image=developer:", 400, "invalid_param")
	assessmentError(t, server, "/api/metrics?since=yesterday", 400, "bad_time")
	assessmentError(t, server, "/api/metrics?workflow=:1", 400, "invalid_param")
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
			st := storetest.Open(t)
			gw := tasksModuleGateway(t, dispatch.New(), tasksManifest(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"ok":true,"result":%s}`, tt.result)
			}))
			// Count every connection returned to the pool after snapshot B.
			db := st.Reader()
			db.SetMaxIdleConns(0)
			var closed int64
			server := newAssessmentServer(t, st, func(ctx context.Context, caller, module, name string, in, out any) error {
				err := gw.CallModuleService(ctx, caller, module, name, in, out)
				closed = db.Stats().MaxIdleClosed
				return err
			})
			for _, path := range []string{"/api/metrics/tasks/DEV-1", "/api/metrics"} {
				closed = -1
				assessmentError(t, server, path, 500, "internal")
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
		{"malformed result", `{"ok":true,"result":{"workflows":[]}}`, "internal", "", 200},
		{"oversized result", `{"ok":true,"result":{"tasks":[],"workflows":[]}}`, "", "service response exceeds", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, _ := metricsFixture(t)
			gw := gateway.New(dispatch.New(), nil, nil, nil, nil)
			if tt.body != "" {
				backend := metricsServiceBackend(func() *http.Response {
					length := int64(len(tt.body))
					if tt.name == "oversized result" {
						length = (64 << 20) + 1
					}
					return &http.Response{StatusCode: tt.status, ContentLength: length, Body: io.NopCloser(strings.NewReader(tt.body))}
				})
				reg := dispatch.New()
				mustGroup(reg, "workflow", "Build and inspect workflow images")
				gw = gateway.New(reg, backend, nil, nil, nil)
				if err := gw.Activate(tasksManifest(t)); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			var snapshotErr error
			server := newAssessmentServer(t, st, func(ctx context.Context, caller, module, name string, in, out any) error {
				calls++
				// The core reader is no longer needed after a failed Tasks call.
				if err := st.Reader().Close(); err != nil {
					t.Error(err)
				}
				snapshotErr = gw.CallModuleService(ctx, caller, module, name, in, out)
				return snapshotErr
			})
			switch {
			case tt.body == "":
				rep := assessmentGet[metrics.MetricsReport](t, server, "/api/metrics")
				if rep.Total.Tasks.Done != 0 || rep.Total.Usage.CostUSD != 0.25 {
					t.Fatalf("core-only response = %+v", rep)
				}
			case tt.status == http.StatusOK:
				// Protocol failures and a malformed snapshot are private errors.
				assessmentError(t, server, "/api/metrics", 500, "internal")
				if tt.protocolError != "" && (snapshotErr == nil || !strings.Contains(snapshotErr.Error(), tt.protocolError)) {
					t.Fatalf("snapshot failure = %v, want %q", snapshotErr, tt.protocolError)
				}
			default:
				assessmentError(t, server, "/api/metrics", tt.status, tt.code)
			}
			if calls != 1 {
				t.Fatalf("Tasks calls = %d, want 1", calls)
			}
		})
	}
}

func init() { typedModuleCallSets["metrics"] = metricsTypedCalls }

func metricsTypedCalls(t *testing.T) (http.Handler, []typedCall) {
	return metricsServer(t), []typedCall{
		{"GET", "/api/metrics/tasks/{key}", "/api/metrics/tasks/DEV-1", nil},
		{"GET", "/api/metrics", "/api/metrics", nil},
		{"GET", "/api/metrics", "/api/metrics?agent=nobody", nil},
	}
}
