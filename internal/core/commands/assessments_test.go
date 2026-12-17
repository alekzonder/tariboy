package commands

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/assessments"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func assessmentsManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	m, err := modulehost.ManifestOf(assessments.Manifest(version.Version))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	return m
}

type assessmentServiceCall func(ctx context.Context, caller, module, name string, in, out any) error

// assessmentReads supplies the three private API reads to the in-process
// module. Its own database lives in a separate temporary workdir.
type assessmentReads struct {
	modkit.Core
	reader *sql.DB
	call   assessmentServiceCall
}

func (c assessmentReads) IterationImages(ctx context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
	tx, err := c.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return modproto.IterationImagesResponse{}, err
	}
	defer tx.Rollback()
	return store.IterationImages(ctx, tx, req)
}

func (c assessmentReads) AIUsageByIteration(ctx context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
	tx, err := c.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return modproto.AIUsageByIterationResponse{}, err
	}
	defer tx.Rollback()
	return store.AIUsageByIteration(ctx, tx, req)
}

func (c assessmentReads) CallService(ctx context.Context, module, name string, in, out any) error {
	if c.call == nil {
		return modproto.ModuleUnavailable(module)
	}
	return c.call(ctx, assessments.Name, module, name, in, out)
}

type assessmentServer struct {
	http.Handler
	gw *gateway.Gateway
}

func newAssessmentServer(t *testing.T, st *store.Store, call assessmentServiceCall) assessmentServer {
	t.Helper()
	m := assessments.New(version.Version)
	env := modkit.Env{Workdir: t.TempDir(), Core: assessmentReads{reader: st.Reader(), call: call}}
	done := make(chan error, 1)
	go func() { done <- m.Start(t.Context(), env) }()
	select {
	case err := <-done:
		t.Fatalf("assessments stopped before readiness: %v", err)
	case <-m.Ready():
	}
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	reg := BuildRegistry()
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		return m.Handler(), name == assessments.Name
	})
	log := slog.New(slog.DiscardHandler)
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, log, nil)
	if err := gw.Activate(assessmentsManifest(t)); err != nil {
		t.Fatal(err)
	}
	server := api.NewServer(reg, &dispatch.Ctx{Log: log})
	server.SetGateway(gw)
	return assessmentServer{server.Handler(), gw}
}

func (s assessmentServer) add(t *testing.T) string {
	t.Helper()
	const body = `{"iteration_id":"it-dev","rubric_version":"rubric-1","summary":"ok",
		"axes":[{"axis":"image_process","verdict":"scored","score":5},{"axis":"role","verdict":"not_applicable"},{"axis":"task_fit","verdict":"scored","score":0,"note":"n"}],
		"violations":[{"axis":"task_fit","description":"d","quote":"q","evidence":{"kind":"script_run","run_id":"srun-1"}}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tools/assessment/add", strings.NewReader(body))
	s.gw.ServeAgent("judge", "it-judge")(rec, req, func(capability string) bool { return capability == assessments.Name })
	var res assessment.AssessmentShowResult
	if err := modproto.DecodeServiceResult(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Assessment.ID == "" {
		t.Fatalf("add = %d %s, %v", rec.Code, rec.Body, err)
	}
	return res.Assessment.ID
}

func assessmentGet[T any](t *testing.T, h http.Handler, path string) T {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var result T
	if err := modproto.DecodeServiceResult(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 {
		t.Fatalf("%s = %d %s, %v", path, rec.Code, rec.Body, err)
	}
	return result
}

func assessmentError(t *testing.T, h http.Handler, path string, status int, code string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	_, err := decodeTaskAnswer(t, path, rec)
	if got, name, _, _, ok := api.ErrorResponse(err); !ok || got != status || name != code {
		t.Fatalf("%s = %d %s, want %d %s", path, rec.Code, rec.Body, status, code)
	}
}

func assessmentFixture(t *testing.T) (assessmentServer, string) {
	t.Helper()
	s := storetest.Open(t)
	for _, it := range [][]string{{"it-dev", "dev", "developer:latest"}, {"it-judge", "judge", "judge:latest"}} {
		if _, err := s.DB.Exec(`INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
			VALUES (?, ?, 'manual', 'running', '2026-11-02T07:00:00.000000000Z', ?, '1.0.0', 'sha')`, it[0], it[1], it[2]); err != nil {
			t.Fatal(err)
		}
	}
	server := newAssessmentServer(t, s, nil)
	return server, server.add(t)
}

func init() { typedModuleCallSets["assessments"] = assessmentTypedCalls }

func assessmentTypedCalls(t *testing.T) (http.Handler, []typedCall) {
	server, id := assessmentFixture(t)
	return server, []typedCall{
		{"GET", "/api/assessments", "/api/assessments", nil},
		{"GET", "/api/assessments", "/api/assessments?iteration=it-dev&agent=dev&assessor=judge&image=developer:latest&image_version=1.0.0&limit=5", nil},
		{"GET", "/api/assessments", "/api/assessments?history=true", nil},
		{"GET", "/api/assessments/{id}", "/api/assessments/" + id, nil},
	}
}

func TestAssessmentCommandsReadOnly(t *testing.T) {
	t.Parallel()
	server, id := assessmentFixture(t)
	list := assessmentGet[assessment.AssessmentList](t, server, "/api/assessments?task=&agent=dev")
	if got := list.Assessments; len(got) != 1 || got[0].ID != id || got[0].ViolationCount != 1 {
		t.Fatalf("ls = %+v", got)
	}
	shown := assessmentGet[assessment.AssessmentShowResult](t, server, "/api/assessments/"+id)
	if a := shown.Assessment; a.ID != id || len(a.Violations) != 1 || len(a.Axes) != 3 {
		t.Fatalf("show = %+v", a)
	}
	assessmentError(t, server, "/api/assessments/as-none", 404, "not_found")
	// The operator API cannot write an assessment: every assessment command
	// is a GET, and none other than ls and show exists.
	n := 0
	for _, cmd := range defaultRegistry(t).Commands() {
		if !strings.HasPrefix(cmd.Path, "assessment.") {
			continue
		}
		n++
		if cmd.Path != "assessment.ls" && cmd.Path != "assessment.show" {
			t.Errorf("unexpected operator command %s", cmd.Path)
		}
		if cmd.HTTP == nil || cmd.HTTP.Method != "GET" || !cmd.CLIHidden {
			t.Errorf("%s: HTTP=%+v CLIHidden=%v; want an HTTP-only GET", cmd.Path, cmd.HTTP, cmd.CLIHidden)
		}
	}
	if n != 2 {
		t.Fatalf("%d assessment commands; want ls and show", n)
	}
}

func TestAssessmentLsHistory(t *testing.T) {
	t.Parallel()
	server, first := assessmentFixture(t)
	again := server.add(t)
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"", []string{again}},
		{"?history=false", []string{again}},
		{"?history=true", []string{again, first}},
	} {
		list := assessmentGet[assessment.AssessmentList](t, server, "/api/assessments"+tc.query)
		var got []string
		for _, a := range list.Assessments {
			got = append(got, a.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("ls %v = %v; want %v", tc.query, got, tc.want)
		}
	}
}
