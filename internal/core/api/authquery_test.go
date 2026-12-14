package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestAuthQueryTokenScopedToEvents(t *testing.T) {
	t.Parallel()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	h := AuthMiddleware("sekret", nil, next)

	// SSE path with a query token → allowed (EventSource cannot set a header).
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/agents/foo/events?types=iteration&token=sekret", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("events?token= = %d, want 200", rr.Code)
	}

	// SSE path with a WRONG query token → 401.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/agents/foo/events?token=nope", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("events wrong token = %d, want 401", rr.Code)
	}

	// A NON-events path with a query token → still 401 (query token is scoped).
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/daemon/status?token=sekret", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("non-events ?token= = %d, want 401 (query token must be scoped to /events)", rr.Code)
	}

	// The header path still works on any route.
	rr = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/daemon/status", nil)
	req.Header.Set("Authorization", "Bearer sekret")
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("header auth = %d, want 200", rr.Code)
	}

	// Terminal WS path with a query token → allowed (browser WebSocket cannot
	// set an Authorization header; mirrors the /events SSE carve-out).
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/agents/foo/terminal?cols=80&rows=24&token=sekret", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("terminal?token= = %d, want 200", rr.Code)
	}

	// Terminal WS path with a WRONG query token → 401.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/agents/foo/terminal?token=nope", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("terminal wrong token = %d, want 401", rr.Code)
	}

	// The Tasks socket route is a stream route of the tasks module: without
	// a gateway that serves it, it has no query-token carve-out of its own.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/tasks/ws?token=sekret", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("tasks ws?token= without a gateway = %d, want 401", rr.Code)
	}
}

// A stream raw route of an active module accepts the bearer as ?token= like
// the core's own stream routes; another gateway route does not.
func TestAuthQueryTokenOnGatewayStreamRoutes(t *testing.T) {
	t.Parallel()
	srv := gatewayTestServer(t, registry.New())
	srv.SetGateway(fakeGateway{
		paths:  map[string]bool{"/api/demo/ws": true, "/api/demo/other": true},
		stream: map[string]bool{"/api/demo/ws": true},
	})
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := AuthMiddleware("sekret", srv.gatewayStreamRoute, next)
	cases := []struct {
		path string
		want int
	}{
		{"/api/demo/ws?token=sekret", http.StatusOK},
		{"/api/demo/ws?token=nope", http.StatusUnauthorized},
		{"/api/demo/other?token=sekret", http.StatusUnauthorized},
	}
	for _, c := range cases {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", c.path, nil))
		if rr.Code != c.want {
			t.Errorf("GET %s = %d, want %d", c.path, rr.Code, c.want)
		}
	}
	srv.SetGateway(nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/demo/ws?token=sekret", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("without a gateway GET /api/demo/ws?token= = %d, want 401", rr.Code)
	}
}
