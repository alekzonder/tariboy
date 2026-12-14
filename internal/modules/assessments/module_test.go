package assessments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/modules/assessments/metrics"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

var updateManifest = flag.Bool("update-assessments-manifest", false, "refresh the daemon's trusted assessments declaration")

func TestAssessmentsManifestHostContract(t *testing.T) {
	t.Parallel()
	live := startModule(t, t.TempDir(), &testCore{}).FullManifest()
	if !reflect.DeepEqual(live, Manifest("1.2.3")) {
		t.Fatal("live handlers differ from the module declaration")
	}
	if live.Name != "assessments" || live.Exec != "tariboy-module-assessments" || live.ProtocolVersion != 2 ||
		len(live.Requires.Modules) != 0 || len(live.AgentData) != 0 || len(live.LegacyTables) != 0 ||
		!slices.Equal(live.Permissions, []string{"iterations.images", "ai.usage", "modules.call:tasks"}) ||
		!slices.Equal(live.Hooks, []string{"data.snapshot", "maintenance.nightly"}) ||
		!slices.Equal(live.Capabilities, []string{"assessments"}) {
		t.Fatal("unexpected assessments module grants or dependencies")
	}
	routes := map[string]string{
		"assessment.ls": "/api/assessments", "assessment.show": "/api/assessments/{id}",
		"metrics.task": "/api/metrics/tasks/{key}", "metrics.server": "/api/metrics",
	}
	for _, c := range live.API.Commands {
		if c.HTTP == nil || c.HTTP.Method != "GET" || c.HTTP.Path != routes[c.Path] || c.ResultSchema["$ref"] == nil ||
			c.CLIHidden != strings.HasPrefix(c.Path, "assessment.") {
			t.Fatalf("unexpected command %s", c.Path)
		}
		delete(routes, c.Path)
	}
	if len(routes) != 0 || len(live.API.AgentRoutes) != 3 {
		t.Fatalf("missing commands %v or unexpected agent routes %v", routes, live.API.AgentRoutes)
	}
	// The daemon supplies its own release version to the pinned declaration.
	live.Version = ""
	data, err := json.MarshalIndent(live, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	const path = "../../core/plugins/assessments-manifest.json"
	if *updateManifest {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, data) {
		t.Fatal("Assessments declaration changed. Review it, then run go test ./internal/modules/assessments -run TestAssessmentsManifestHostContract -update-assessments-manifest")
	}
}

type testCore struct {
	modkit.Core
	serviceErr error
}

func (c *testCore) IterationImages(_ context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
	if !slices.Equal(req.IDs, []string{"review", "it"}) {
		return modproto.IterationImagesResponse{}, fmt.Errorf("unexpected iterations %v", req.IDs)
	}
	return modproto.IterationImagesResponse{Rows: []modproto.IterationImage{
		{ID: "review", Agent: "judge", ImageRef: "judge:latest", ImageVersion: "2", ImageDigest: "a"},
		{ID: "it", Agent: "developer", ImageRef: "dev:latest", ImageVersion: "1", ImageDigest: "b"},
	}}, nil
}

func (c *testCore) AIUsageByIteration(context.Context, modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
	return modproto.AIUsageByIterationResponse{
		Rows:             []modproto.AIUsageByIterationRow{{Iteration: "it", Agent: "developer", TaskKey: "OLD-1", ImageRef: "dev:latest", ImageVersion: "1", InputTokens: 5, CostUSD: 0.25, StartedAt: "2026-03-02T00:00:00.000000000Z"}},
		FallbackVersions: map[string]string{},
	}, nil
}

func (c *testCore) CallService(_ context.Context, module, name string, in, out any) error {
	if module != "tasks" {
		return errors.New("wrong provider")
	}
	if c.serviceErr != nil {
		return fmt.Errorf("service: %w", c.serviceErr)
	}
	switch name {
	case taskproto.AssessmentSubjectService:
		*out.(*taskproto.AssessmentSubjectResponse) = taskproto.AssessmentSubjectResponse{Found: true, Linked: true, TaskKey: "DEV-1"}
	case taskproto.MetricsSnapshotService:
		snapshot := taskproto.MetricsSnapshotResponse{Tasks: []taskproto.MetricsTaskSnapshot{}, Workflows: []taskproto.MetricsWorkflowVersion{}}
		if in.(taskproto.MetricsSnapshotRequest).Key != "missing" {
			snapshot.Tasks = append(snapshot.Tasks, taskproto.MetricsTaskSnapshot{
				ID: 1, Key: "DEV-1", Aliases: []string{"OLD-1"}, Status: "done", CompletedAt: "2026-03-02T01:00:00.000000000Z",
				Visits: []taskproto.MetricsVisit{}, Changes: []taskproto.MetricsStatusChange{},
			})
		}
		*out.(*taskproto.MetricsSnapshotResponse) = snapshot
	default:
		return fmt.Errorf("unexpected service %s", name)
	}
	return nil
}

func startModule(t *testing.T, dir string, core modkit.Core) *Module {
	t.Helper()
	m := New("1.2.3")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, modkit.Env{Workdir: dir, Core: core}) }()
	select {
	case err := <-done:
		cancel()
		t.Fatalf("module stopped before readiness: %v", err)
	case <-m.Ready():
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return m
}

const addBody = `{"iteration_id":"it","summary":"ok","rubric_version":"v1",
 "axes":[{"axis":"image_process","verdict":"scored","score":93},{"axis":"role","verdict":"not_applicable"},{"axis":"task_fit","verdict":"scored","score":0}],
 "violations":[{"axis":"task_fit","description":"wrong","quote":"q","evidence":{"kind":"script_run","run_id":"srun-1"}}],
 "id":123,"created_at":"x","assessor_agent":"other","assessor_image_ref":"x","assessor_image_version":"x","assessor_image_digest":"x",
 "subject_agent":"x","image_ref":"x","image_version":123,"image_digest":"x","workflow_digest":"x","workflow_version":"x"}`

func call(h http.Handler, path, body, iteration string) *httptest.ResponseRecorder {
	method := http.MethodPost
	if strings.HasPrefix(path, "/tools/assessment/") && path != "/tools/assessment/add" {
		method = http.MethodGet
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/tools/") {
		r.Header.Set(modproto.HeaderCaller, "agent")
		r.Header.Set(modproto.HeaderAgent, "judge")
		r.Header.Set(modproto.HeaderIteration, iteration)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func result[T any](t *testing.T, h http.Handler, path, body string) T {
	t.Helper()
	rec := call(h, path, body, "review")
	var res T
	if err := modproto.DecodeServiceResult(rec.Body.Bytes(), &res); rec.Code != 200 || err != nil {
		t.Fatalf("%s = %d %s, %v", path, rec.Code, rec.Body.String(), err)
	}
	return res
}

func checkError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, message string) *modproto.ServiceError {
	t.Helper()
	err := modproto.DecodeServiceError(rec.Body.Bytes(), rec.Code)
	var public *modproto.ServiceError
	if !errors.As(err, &public) || rec.Code != status || public.Code != code || public.Msg != message {
		t.Fatalf("got %d %s, want %d %s %s", rec.Code, rec.Body.String(), status, code, message)
	}
	return public
}

func TestAssessmentAgentAndOperator(t *testing.T) {
	t.Parallel()
	h := startModule(t, t.TempDir(), &testCore{}).Handler()
	first := result[assessment.AssessmentShowResult](t, h, "/tools/assessment/add", addBody).Assessment
	if first.AssessorAgent != "judge" || first.AssessorImageRef != "judge:latest" || first.AssessorImageVersion != "2" || first.AssessorImageDigest != "a" ||
		first.SubjectAgent != "developer" || first.ImageRef != "dev:latest" || first.ImageVersion != "1" || first.ImageDigest != "b" ||
		first.WorkflowDigest != "" || first.WorkflowVersion != "" || !strings.HasPrefix(first.ID, "as-") || first.CreatedAt == "x" {
		t.Fatalf("forged identity or snapshots: %+v", first)
	}
	second := result[assessment.AssessmentShowResult](t, h, "/tools/assessment/add", addBody).Assessment
	for query, want := range map[string]int{"": 1, "?history=true": 2, "?history=1": 2, "?history=false": 1, "?history=1&limit=1": 1, "?iteration=other": 0, "?agent=other": 0} {
		rows := result[assessment.AssessmentList](t, h, "/tools/assessment/ls"+query, "").Assessments
		if len(rows) != want || want > 0 && rows[0].ID != second.ID {
			t.Errorf("ls%s = %+v", query, rows)
		}
	}
	rows := result[assessment.AssessmentList](t, h, "/commands/assessment.ls", `{"params":{"iteration":" it ","agent":"developer","assessor":"judge","image_version":"1","history":true,"limit":5}}`).Assessments
	if len(rows) != 2 || rows[1].ID != first.ID || rows[1].ViolationCount != 1 {
		t.Fatalf("ls = %+v", rows)
	}
	for path, body := range map[string]string{"/tools/assessment/show/" + first.ID: "", "/commands/assessment.show": fmt.Sprintf(`{"params":{"id":%q}}`, first.ID)} {
		shown := result[assessment.AssessmentShowResult](t, h, path, body)
		if !reflect.DeepEqual(shown.Assessment, first) {
			t.Fatalf("%s = %+v", path, shown)
		}
	}
}

func TestAssessmentAndMetricsErrors(t *testing.T) {
	t.Parallel()
	h := startModule(t, t.TempDir(), &testCore{}).Handler()
	checkError(t, call(h, "/tools/assessment/add", addBody, ""), 409, "no_iteration", "no iteration is currently running")
	for _, tt := range []struct {
		path, body string
		status     int
		code, msg  string
	}{
		{"/tools/assessment/add", "{", 400, "bad_json", "request body is not valid JSON"},
		{"/tools/assessment/add", strings.Repeat(" ", 1<<20) + addBody, 413, "too_large", "request body exceeds the size limit"},
		{"/tools/assessment/add", `{"iteration_id":"it","rubric_version":"v"}`, 400, "invalid_assessment", "summary is required"},
		{"/tools/assessment/ls?limit=x", "", 400, "invalid_assessment", "limit must be a number"},
		{"/tools/assessment/ls?history=yes", "", 400, "invalid_assessment", "history must be true or false"},
		{"/tools/assessment/show/missing", "", 404, "not_found", `assessment "missing" not found`},
		{"/commands/assessment.show", `{"params":{"id":"missing"}}`, 404, "not_found", `assessment "missing" not found`},
		{"/commands/assessment.ls", `{"params":{"limit":1001}}`, 400, "invalid_assessment", "limit must be from 1 to 1000"},
		{"/commands/assessment.ls", `{"params":{"limit":9007199254740994}}`, 400, "invalid_assessment", "limit must be from 1 to 1000"},
		{"/commands/metrics.task", `{"params":{"key":"missing"}}`, 404, "not_found", `task "missing" not found`},
		{"/commands/metrics.server", `{"params":{"since":"yesterday"}}`, 400, "bad_time", "since and until must be RFC 3339 times"},
		{"/commands/metrics.server", `{"params":{"until":" "}}`, 400, "bad_time", "since and until must be RFC 3339 times"},
		{"/commands/metrics.server", `{"params":{"workflow":"bad:"}}`, 400, "invalid_param", `"bad:" is not NAME[:VERSION]`},
		{"/commands/metrics.server", `{"params":{"since":"2026-01-01T00:00:00Z","until":"2026-01-01T00:00:00Z"}}`, 400, "invalid_param", "since must be before until"},
	} {
		t.Run(tt.path, func(t *testing.T) { checkError(t, call(h, tt.path, tt.body, "review"), tt.status, tt.code, tt.msg) })
	}
}

func TestMetricsTaskAndServer(t *testing.T) {
	t.Parallel()
	core := &testCore{}
	h := startModule(t, t.TempDir(), core).Handler()
	const params = `{"params":{"key":" OLD-1 "}}`
	task := result[metrics.TaskMetrics](t, h, "/commands/metrics.task", params)
	if task.Key != "DEV-1" || task.Usage.CostUSD != 0.25 {
		t.Fatalf("metrics task = %+v", task)
	}
	const period = `{"params":{"image":"dev:1","agent":"developer","since":"2026-03-01T01:00:00+01:00","until":"2026-03-03T00:00:00Z"}}`
	report := result[metrics.MetricsReport](t, h, "/commands/metrics.server", period)
	if report.Since != "2026-03-01T00:00:00.000000000Z" || report.Total.Tasks.Done != 1 || report.Total.Usage.Iterations != 1 {
		t.Fatalf("report = %+v", report)
	}
	taskBody := strings.Replace(addBody, `"iteration_id"`, `"task_key":"OLD-1","iteration_id"`, 1)
	added := result[assessment.AssessmentShowResult](t, h, "/tools/assessment/add", taskBody)
	if added.Assessment.TaskKey != "DEV-1" {
		t.Fatalf("task snapshot: %+v", added.Assessment)
	}
	core.serviceErr = modproto.ModuleUnavailable("tasks")
	report = result[metrics.MetricsReport](t, h, "/commands/metrics.server", period)
	if report.Total.Tasks.Done != 0 || report.Total.Usage.CostUSD != 0.25 {
		t.Fatalf("report without tasks = %+v", report)
	}
	checkError(t, call(h, "/commands/metrics.task", params, ""), 503, "module_unavailable", "module tasks is unavailable")
	checkError(t, call(h, "/tools/assessment/add", taskBody, "review"), 503, "module_unavailable", "module tasks is unavailable")
	core.serviceErr = &modproto.ServiceError{Status: 503, Code: "snapshot_failed", Msg: "snapshot failed", Data: map[string]any{"seq": int64(9007199254740993)}}
	e := checkError(t, call(h, "/commands/metrics.server", period, ""), 503, "snapshot_failed", "snapshot failed")
	if e.Data["seq"] != json.Number("9007199254740993") {
		t.Fatalf("service error details = %v", e.Data)
	}
	core.serviceErr = errors.New("private diagnostics")
	checkError(t, call(h, "/commands/metrics.server", period, ""), 500, "internal", "internal error, see daemon log")
}
