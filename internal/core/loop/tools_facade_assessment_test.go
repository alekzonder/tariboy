package loop

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
)

type fixedIteration string

func (f fixedIteration) currentIterationID(string) string { return string(f) }

func TestAssessmentToolsForwardSocketIdentity(t *testing.T) {
	t.Parallel()
	cfg := ManagerConfig{ModuleRoutes: func(name, iteration string) func(http.ResponseWriter, *http.Request, func(string) bool) bool {
		if name != "judge" || iteration != "it-judge" {
			t.Fatalf("socket identity = %q %q", name, iteration)
		}
		return func(w http.ResponseWriter, _ *http.Request, _ func(string) bool) bool {
			w.WriteHeader(http.StatusAccepted)
			return true
		}
	}}
	f := toolsFacade{agent: "judge", cfg: &cfg, iterations: fixedIteration("it-judge")}
	h := agentapi.NewServer(f.deps(agent.Agent{Name: "judge"}, agentdir.Layout{})).Handler()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/tools/assessment/add", nil)
	r.Header.Set("X-Tariboy-Agent", "forged")
	r.Header.Set("X-Tariboy-Iteration", "forged")
	h.ServeHTTP(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("module route = %d %s", w.Code, w.Body)
	}
}
