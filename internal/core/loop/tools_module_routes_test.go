package loop

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// ModuleRoutes is asked per request for the agent name and the iteration id
// the facade resolves at that moment.
func TestToolsModuleRoutesGetAgentAndIteration(t *testing.T) {
	t.Parallel()
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	name, err := m.Run(registry.RunSpec{ImageRef: "basic:latest", Name: "worker", Harness: "stub"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := as.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	var gotAgent, gotIteration string
	m.cfg.ModuleRoutes = func(agent, iteration string) func(http.ResponseWriter, *http.Request, func(string) bool) bool {
		gotAgent, gotIteration = agent, iteration
		return func(w http.ResponseWriter, r *http.Request, has func(string) bool) bool {
			if r.URL.Path != "/tools/mod/run" {
				return false
			}
			w.WriteHeader(http.StatusTeapot)
			return true
		}
	}
	handler := m.newToolsAPIServer(ag, agentdir.New(agentsDir, name)).Handler()
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest("POST", "/tools/mod/run", nil))
	if rr.Code != http.StatusTeapot || gotAgent != name || gotIteration != m.currentIterationID(name) {
		t.Fatalf("%d agent=%q iteration=%q", rr.Code, gotAgent, gotIteration)
	}
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest("GET", "/tools/unknown", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", rr.Code)
	}
}
