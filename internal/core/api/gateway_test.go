package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// fakeGateway claims the requests whose path is in paths; the paths in stream
// are its stream routes. served, when set, counts the requests it serves.
type fakeGateway struct {
	paths  map[string]bool
	stream map[string]bool
	served *atomic.Int32
}

func (g fakeGateway) ServeGuarded(w http.ResponseWriter, r *http.Request, before func(stream bool) bool) bool {
	if !g.paths[r.URL.Path] {
		return false
	}
	if !before(g.stream[r.URL.Path]) {
		return true
	}
	if g.served != nil {
		g.served.Add(1)
	}
	w.WriteHeader(http.StatusTeapot)
	_, _ = io.WriteString(w, "gateway "+r.URL.Path)
	return true
}

func (g fakeGateway) StreamRoute(r *http.Request) bool { return g.stream[r.URL.Path] }

// An unauthenticated request from a foreign browser page to a module's stream
// route is refused before the gateway sees it, as for the core's own
// WebSocket routes; other gateway routes are passed on.
func TestGatewayStreamRouteRejectsForeignOrigin(t *testing.T) {
	t.Parallel()
	srv := gatewayTestServer(t, dispatch.New())
	var served atomic.Int32
	srv.SetGateway(fakeGateway{
		paths:  map[string]bool{"/api/demo/ws": true, "/api/demo/other": true},
		stream: map[string]bool{"/api/demo/ws": true},
		served: &served,
	})
	h := srv.Handler()
	call := func(path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Origin", origin)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}
	rr := call("/api/demo/ws", "https://evil.example")
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), `"forbidden_origin"`) {
		t.Fatalf("foreign origin to a stream route = %d %s, want 403 forbidden_origin", rr.Code, rr.Body)
	}
	if n := served.Load(); n != 0 {
		t.Fatalf("gateway served %d requests that were refused", n)
	}
	if rr := call("/api/demo/other", "https://evil.example"); rr.Code != http.StatusTeapot {
		t.Fatalf("foreign origin to a non-stream route = %d %s, want the gateway's answer", rr.Code, rr.Body)
	}
	if rr := call("/api/demo/ws", "http://localhost:5173"); rr.Code != http.StatusTeapot {
		t.Fatalf("allowed origin to a stream route = %d %s, want the gateway's answer", rr.Code, rr.Body)
	}
}

func gatewayTestServer(t *testing.T, reg *dispatch.Registry) *Server {
	t.Helper()
	return NewServer(reg, &dispatch.Ctx{Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func serve(h http.Handler, method, path string) (int, string) {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, path, nil))
	return rr.Code, rr.Body.String()
}

func TestCatchAllAsksGatewayAtRequestTime(t *testing.T) {
	t.Parallel()
	srv := gatewayTestServer(t, dispatch.New())
	h := srv.Handler()
	if code, body := serve(h, "GET", "/api/mod/x"); code != 404 || !strings.Contains(body, `"not_found"`) {
		t.Fatalf("before SetGateway = %d %q, want 404", code, body)
	}
	// Installed after the handler was built: the catch-all must still see it.
	srv.SetGateway(fakeGateway{paths: map[string]bool{"/api/mod/x": true}})
	if code, body := serve(h, "GET", "/api/mod/x"); code != http.StatusTeapot || body != "gateway /api/mod/x" {
		t.Fatalf("gateway route = %d %q", code, body)
	}
	if code, body := serve(h, "GET", "/api/other"); code != 404 || !strings.Contains(body, "unknown route GET /api/other") {
		t.Fatalf("not the gateway's = %d %q, want the usual 404", code, body)
	}
	srv.SetGateway(nil)
	if code, _ := serve(h, "GET", "/api/mod/x"); code != 404 {
		t.Fatalf("after SetGateway(nil) = %d, want 404", code)
	}
}

// A module command never enters the server mux, even when it was registered
// before the handler was built: only the gateway serves it, and once the
// gateway declines it the route is the ordinary 404.
func TestModuleCommandStaysOutOfServerMux(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	stub := func(c *dispatch.Ctx, p registry.Request) (any, error) {
		return nil, UserError{Code: "module_unavailable", Status: 503, Msg: "stub"}
	}
	if err := reg.Register(dispatch.Command{Path: "mod.x", Summary: "s", Module: "mod",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/mod/x"}, Handler: stub}); err != nil {
		t.Fatal(err)
	}
	srv := gatewayTestServer(t, reg)
	srv.SetGateway(fakeGateway{paths: map[string]bool{"/api/mod/x": true}})
	h := srv.Handler()
	if code, _ := serve(h, "GET", "/api/mod/x"); code != http.StatusTeapot {
		t.Fatalf("module route = %d, want the gateway's answer", code)
	}
	srv.SetGateway(fakeGateway{})
	if code, body := serve(h, "GET", "/api/mod/x"); code != 404 || !strings.Contains(body, "unknown route GET /api/mod/x") {
		t.Fatalf("module route the gateway declines = %d %q, want the usual 404", code, body)
	}
	// The registry still lists it in openapi and help.
	if _, body := serve(h, "GET", "/api/openapi.json"); !strings.Contains(body, `"/api/mod/x"`) {
		t.Fatalf("openapi lacks the module command: %s", body)
	}
}

func TestRouteTakenSeesRawRoutesOnly(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	if err := reg.Register(dispatch.Command{
		Path: "daemon.status", Summary: "s", HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/daemon/status"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) { return nil, nil },
	}); err != nil {
		t.Fatal(err)
	}
	srv := gatewayTestServer(t, reg)
	cases := []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/agents/{name}/terminal", true},
		{"GET", "/api/agents/{agent}/terminal", true},
		{"GET", "/api/openapi.json", true},
		{"POST", "/api/agents/{name}/terminal", false},
		{"GET", "/api/agents/{name}/scripts", false},
		{"GET", "/api/daemon/status", false}, // a command: the registry owns that check
		{"GET", "/api/{rest...}", false},
	}
	for _, c := range cases {
		if got := srv.RouteTaken(c.method, c.path); got != c.want {
			t.Errorf("RouteTaken(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

// The core reserves every route it can serve, whether or not the setter that
// wires it has run, and whatever Handler was built last.
func TestRouteTakenReservesSetterRoutes(t *testing.T) {
	t.Parallel()
	srv := gatewayTestServer(t, dispatch.New()) // no setter has run
	routes := [][2]string{
		{"GET", "/api/agents/{name}/events"},
		{"GET", "/api/mail/ws"},
		{"GET", "/api/agent-states/ws"},
		{"GET", "/api/operations/ws"},
		{"GET", "/api/operations/{id}/log/download"},
		{"POST", "/api/module/mail"},
		{"POST", "/api/module/v1/mail/send"},
		{"GET", "/api/module/v1/agents/{name}"},
		{"GET", "/api/daemon/support-bundle"},
	}
	for _, r := range routes {
		if !srv.RouteTaken(r[0], r[1]) {
			t.Errorf("RouteTaken(%s %s) = false before its setter ran", r[0], r[1])
		}
	}
	// The Tasks socket route belongs to the tasks module.
	if srv.RouteTaken("GET", "/api/tasks/ws") {
		t.Error("RouteTaken(GET /api/tasks/ws) = true, want the route free for the tasks module")
	}
	srv.SetModuleMailAPI(http.NotFoundHandler())
	srv.SetEventSource(nil)
	if !srv.RouteTaken("POST", "/api/module/mail") || !srv.RouteTaken("GET", "/api/mail/ws") {
		t.Error("RouteTaken lost a route after its setter ran")
	}
}

func TestRequestParamsMergesQueryAndPath(t *testing.T) {
	t.Parallel()
	cmd := dispatch.Command{Path: "a.b", HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/a/{name}"}}
	mux := http.NewServeMux()
	var got map[string]any
	mux.HandleFunc("GET /api/a/{name}", func(w http.ResponseWriter, r *http.Request) {
		got, _ = RequestParams(cmd, w, r)
	})
	serve(mux, "GET", "/api/a/bob?name=eve&limit=3")
	if got["name"] != "bob" || got["limit"] != "3" {
		t.Fatalf("params = %#v", got)
	}
}

// staleStreamGateway reports no stream route through StreamRoute (as if its
// table changed after that call) but serves /api/demo/ws as a stream route.
type staleStreamGateway struct{ fakeGateway }

func (staleStreamGateway) StreamRoute(*http.Request) bool { return false }

// The Origin decision comes from the table the gateway serves with, not from
// a separate StreamRoute call.
func TestGatewayOriginDecisionUsesTheServingTable(t *testing.T) {
	t.Parallel()
	srv := gatewayTestServer(t, dispatch.New())
	var served atomic.Int32
	srv.SetGateway(staleStreamGateway{fakeGateway{
		paths:  map[string]bool{"/api/demo/ws": true},
		stream: map[string]bool{"/api/demo/ws": true},
		served: &served,
	}})
	r := httptest.NewRequest("GET", "/api/demo/ws", nil)
	r.Header.Set("Origin", "https://evil.example")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, r)
	if rr.Code != http.StatusForbidden || served.Load() != 0 {
		t.Fatalf("foreign origin = %d, served %d; want 403 and nothing served", rr.Code, served.Load())
	}
}
