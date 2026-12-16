package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"github.com/coder/websocket"
)

// streamManifest is testManifest("demo") with a stream raw route
// GET /api/demo/ws beside its plain raw route.
func streamManifest() modulehost.Manifest {
	m := testManifest("demo")
	m.API.RawRoutes = append(m.API.RawRoutes, modproto.Route{Method: "GET", Path: "/api/demo/ws", Stream: true})
	return m
}

// echoModule is a module whose GET /api/demo/ws is a WebSocket that echoes
// every message. It records the identity headers and the query of the
// handshake it saw.
type echoModule struct {
	mu     sync.Mutex
	header http.Header
	query  string
}

func (m *echoModule) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/demo/ws" {
		http.NotFound(w, r)
		return
	}
	m.mu.Lock()
	m.header, m.query = r.Header.Clone(), r.URL.RawQuery
	m.mu.Unlock()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		typ, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		if err := ws.Write(r.Context(), typ, data); err != nil {
			return
		}
	}
}

func (m *echoModule) seen() (http.Header, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.header, m.query
}

// streamGateway serves mod on a unix socket and returns a gateway with the
// stream manifest active, served by an httptest server, and the function that
// stops the module and removes its socket.
func streamGateway(t *testing.T, mod http.Handler) (*Gateway, *httptest.Server, func()) {
	t.Helper()
	sock, stop := unixModule(t, mod)
	gw := New(dispatch.New(), NewSocketBackend(func(string) (string, bool) { return sock, true }),
		func() string { return testPrincipal }, nil, nil)
	must(t, gw.Activate(streamManifest()))
	ts := httptest.NewServer(gw)
	t.Cleanup(ts.Close)
	return gw, ts, stop
}

func wsURL(ts *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + path
}

func TestStreamRouteUpgradesThroughTheGateway(t *testing.T) {
	t.Parallel()
	mod := &echoModule{}
	_, ts, _ := streamGateway(t, mod)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, wsURL(ts, "/api/demo/ws?after=3&token=sekret"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer sekret"}, "X-Tariboy-Caller": {"agent"}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial through the gateway: %v (status %d)", err, status)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	typ, data, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageText || string(data) != "ping" {
		t.Fatalf("echo = %v %q %v, want text ping", typ, data, err)
	}
	header, query := mod.seen()
	if header.Get(modproto.HeaderCaller) != "operator" || header.Get(modproto.HeaderPrincipal) != testPrincipal {
		t.Fatalf("identity headers = %v", header)
	}
	if header.Get("Authorization") != "" {
		t.Fatalf("the module saw the daemon credentials: %v", header)
	}
	if strings.Contains(query, "token") || query != "after=3" {
		t.Fatalf("module query = %q, want after=3 without token", query)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
}

// A module that closes the stream after the upgrade closes it for the client
// with the module's close status.
func TestStreamRouteCloseFromTheModuleReachesTheClient(t *testing.T) {
	t.Parallel()
	_, ts, _ := streamGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = ws.Close(websocket.StatusGoingAway, "module stops")
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(ts, "/api/demo/ws"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("read after the module closed = %v, want close status %d", err, websocket.StatusGoingAway)
	}
}

func TestStreamRouteAnswers503WhenTheModuleIsGone(t *testing.T) {
	t.Parallel()
	_, ts, stop := streamGateway(t, &echoModule{})
	stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, wsURL(ts, "/api/demo/ws"), nil)
	if err == nil {
		ws.CloseNow()
		t.Fatal("handshake succeeded with the module gone")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("handshake answer = %v (%v), want 503", resp, err)
	}
	body, _ := io.ReadAll(resp.Body)
	if code := errorCode(t, body); code != modproto.CodeModuleUnavailable {
		t.Fatalf("code = %q, want %s", code, modproto.CodeModuleUnavailable)
	}
}

func TestStreamRouteReportsOnlyDeclaredStreamRoutes(t *testing.T) {
	t.Parallel()
	gw := New(dispatch.New(), NewHandlerBackend(func(string) (http.Handler, bool) { return nil, false }),
		func() string { return testPrincipal }, nil, nil)
	req := func(method, path string) *http.Request { return httptest.NewRequest(method, path, nil) }
	if gw.StreamRoute(req("GET", "/api/demo/ws")) {
		t.Fatal("StreamRoute true before any module is active")
	}
	must(t, gw.Activate(streamManifest()))
	cases := []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/demo/ws", true},
		{"GET", "/api/demo/ws?token=x", true},
		{"POST", "/api/demo/ws", false},
		{"HEAD", "/api/demo/ws", false}, // a GET pattern matches HEAD; streams are GET only
		{"GET", "/api/demo//ws", false}, // the mux redirects an unclean path
		{"GET", "/api/demo/./ws?token=x", false},
		{"GET", "/api/demo/bob/download", false}, // a raw route without stream
		{"GET", "/api/demo/bob/items", false},    // a command route
		{"GET", "/api/other/ws", false},
	}
	for _, c := range cases {
		if got := gw.StreamRoute(req(c.method, c.path)); got != c.want {
			t.Errorf("StreamRoute(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
	gw.Deactivate("demo")
	if gw.StreamRoute(req("GET", "/api/demo/ws")) {
		t.Fatal("StreamRoute true after Deactivate")
	}
}

// The origin decision and the serving of a request read one route table: the
// callback gets the stream flag of the route that is then served, even when a
// module is deactivated meanwhile.
func TestServeGuardedUsesOneRouteTable(t *testing.T) {
	t.Parallel()
	gw := New(dispatch.New(), NewHandlerBackend(func(string) (http.Handler, bool) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }), true
	}), func() string { return testPrincipal }, nil, nil)
	must(t, gw.Activate(streamManifest()))
	req := func(path string) *http.Request { return httptest.NewRequest("GET", path, nil) }

	var flags []bool
	rr := httptest.NewRecorder()
	handled := gw.ServeGuarded(rr, req("/api/demo/ws"), func(stream bool) bool {
		flags = append(flags, stream)
		gw.Deactivate("demo") // the table changes between the decision and the serving
		return true
	})
	if !handled || rr.Code != http.StatusTeapot || len(flags) != 1 || !flags[0] {
		t.Fatalf("handled %v, status %d, flags %v; want the stream route served once with true", handled, rr.Code, flags)
	}

	must(t, gw.Activate(streamManifest()))
	flags = nil
	rr = httptest.NewRecorder()
	if !gw.ServeGuarded(rr, req("/api/demo/bob/download"), func(stream bool) bool {
		flags = append(flags, stream)
		return true
	}) || len(flags) != 1 || flags[0] {
		t.Fatalf("raw route without stream: flags %v, want [false]", flags)
	}

	// before returning false stops the request: nothing is served, the callback wrote the answer.
	rr = httptest.NewRecorder()
	if !gw.ServeGuarded(rr, req("/api/demo/ws"), func(bool) bool { return false }) || rr.Code != http.StatusOK {
		t.Fatalf("stopped request: status %d, want nothing written by the gateway", rr.Code)
	}

	// An unknown route is not handled and the callback is not called.
	called := false
	if gw.ServeGuarded(httptest.NewRecorder(), req("/api/none"), func(bool) bool { called = true; return true }) || called {
		t.Fatalf("unknown route: handled or called (%v)", called)
	}
}

// The daemon token is accepted as ?token= only where the request is really
// served by the stream route: not for HEAD and not for an unclean path, which
// the mux answers with a redirect that repeats the query.
func TestQueryTokenOnlyForRequestsServedByTheStreamRoute(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, streamManifest())
	h := api.AuthMiddleware("sekret", hs.gw.StreamRoute, hs.h)
	cases := []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/demo/ws?token=sekret", http.StatusOK},
		{"GET", "/api/demo//ws?token=sekret", http.StatusUnauthorized},
		{"HEAD", "/api/demo/ws?token=sekret", http.StatusUnauthorized},
	}
	for _, c := range cases {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(c.method, c.path, nil))
		if rr.Code != c.want {
			t.Errorf("%s %s = %d, want %d (Location %q)", c.method, c.path, rr.Code, c.want, rr.Header().Get("Location"))
		}
	}
}

// tailManifest is testManifest("demo") with a stream route that matches a
// whole subtree: GET /api/demo/bob/ws/{rest...}.
func tailManifest() modulehost.Manifest {
	m := testManifest("demo")
	m.API.RawRoutes = append(m.API.RawRoutes, modproto.Route{Method: "GET", Path: "/api/demo/bob/ws/{rest...}", Stream: true})
	return m
}

// A request that the mux serves without a redirect gets the Origin check
// whether or not its path looks clean, and ?token= is accepted for it.
func TestStreamRouteWithWildcardTail(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, tailManifest())
	foreign := http.Header{"Origin": {"https://evil.example"}}
	for _, path := range []string{"/api/demo/bob/ws/a/b", "/api/demo/bob/ws/"} {
		rr := hs.do("GET", path, "", foreign)
		if rr.Code != http.StatusForbidden || errorCode(t, rr.Body.Bytes()) != "forbidden_origin" {
			t.Errorf("foreign origin GET %s = %d %s, want 403 forbidden_origin", path, rr.Code, rr.Body)
		}
	}
	if calls := mod.Calls(); len(calls) != 0 {
		t.Fatalf("the module was called: %+v", calls)
	}
	h := api.AuthMiddleware("sekret", hs.gw.StreamRoute, hs.h)
	for _, path := range []string{"/api/demo/bob/ws/a/b?token=sekret", "/api/demo/bob/ws/?token=sekret"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 (Location %q)", path, rr.Code, rr.Header().Get("Location"))
		}
	}
	// Encoded dot segments: the mux and URL.Path disagree about them. Whatever
	// the mux does, the module must not be reached from a foreign Origin.
	before := len(mod.Calls())
	for _, path := range []string{"/api/demo/bob/ws/%2e%2e/x", "/api/demo/bob/ws/%2e/x", "/api/demo/bob/ws/..%2fx"} {
		hs.do("GET", path, "", foreign)
		if calls := mod.Calls(); len(calls) != before {
			t.Errorf("GET %s with a foreign Origin reached the module: %+v", path, calls)
		}
	}
}

// A redirect of any kind never accepts ?token=: the Location repeats the query.
func TestQueryTokenNotAcceptedForRedirects(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, tailManifest())
	h := api.AuthMiddleware("sekret", hs.gw.StreamRoute, hs.h)
	for _, path := range []string{"/api/demo/bob/ws/a//b?token=sekret", "/api/demo/bob/ws/./x?token=sekret"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, want 401 (Location %q)", path, rr.Code, rr.Header().Get("Location"))
		}
	}
}
