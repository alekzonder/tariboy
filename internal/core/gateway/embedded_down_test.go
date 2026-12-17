package gateway

import (
	"bufio"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// embeddedHarness is a daemon API server whose gateway reaches the modules
// of a real module host over their sockets, as the daemon wires them.
type embeddedHarness struct {
	host   *modulehost.Host
	tokens *modulehost.TokenRegistry
	gw     *Gateway
	h      http.Handler
}

func newEmbeddedHarness(t *testing.T) *embeddedHarness {
	t.Helper()
	reg := dispatch.New()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := api.NewServer(reg, &dispatch.Ctx{Version: "test", Log: log})
	eh := &embeddedHarness{tokens: modulehost.NewTokenRegistry(nil)}
	eh.host = modulehost.NewHost(modulehost.HostConfig{
		Store: modulehost.NewStore(storetest.Open(t), nil), Tokens: eh.tokens,
		ModulesDir:        filepath.Join(testutil.ShortDir(t), "modules"),
		EmbeddedSocketDir: filepath.Join(testutil.ShortDir(t), "modules"),
		DaemonSocket:      "/tmp/d.sock", Log: log,
		OnModuleState: func(m modulehost.Manifest, running bool) error {
			if !running {
				eh.gw.Deactivate(m.Name)
				return nil
			}
			return eh.gw.Activate(m)
		},
	})
	t.Cleanup(eh.host.StopAll)
	eh.gw = New(reg, NewSocketBackend(eh.host.RunningSocket), func() string { return testPrincipal }, log, srv.RouteTaken)
	srv.SetGateway(eh.gw)
	eh.h = srv.Handler()
	return eh
}

func (eh *embeddedHarness) do(method, path string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	eh.h.ServeHTTP(rr, httptest.NewRequest(method, path, nil))
	return rr
}

func (eh *embeddedHarness) agent(method, path string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	if !eh.gw.ServeAgent("bob", "it-1")(rr, httptest.NewRequest(method, path, strings.NewReader("{}")), hasOnly("demo")) {
		rr.WriteHeader(http.StatusTeapot) // not a gateway route
	}
	return rr
}

// hijackProbe is a response recorder that offers http.Hijacker and records
// whether a handler took the connection.
type hijackProbe struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackProbe) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, errors.New("hijack refused by the test")
}

// serveModule answers every request on sock with an empty result until the
// test ends.
func serveModule(t *testing.T, sock string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// An embedded module whose server ended on its own is marked down: its
// manifest stays active, so its command, raw and agent routes answer 503
// module_unavailable rather than 404, the listing shows it stopped and its
// token no longer resolves. StopEmbedded then withdraws the routes.
func TestEmbeddedModuleMarkedDownAnswersUnavailable(t *testing.T) {
	t.Parallel()
	eh := newEmbeddedHarness(t)
	m := testManifest("demo")
	m.Exec = ""
	m.API.RawRoutes = append(m.API.RawRoutes, modproto.Route{Method: "GET", Path: "/api/demo/ws", Stream: true})
	env, err := eh.host.AddEmbedded(m)
	must(t, err)
	serveModule(t, env.Socket)
	must(t, eh.host.ServeEmbedded("demo"))
	routes := []struct {
		name string
		call func() *httptest.ResponseRecorder
	}{
		{"command", func() *httptest.ResponseRecorder { return eh.do("GET", "/api/demo/x/items") }},
		{"raw", func() *httptest.ResponseRecorder { return eh.do("GET", "/api/demo/x/download") }},
		{"agent", func() *httptest.ResponseRecorder { return eh.agent("POST", "/tools/demo/run") }},
	}
	for _, r := range routes {
		if rr := r.call(); rr.Code != http.StatusOK {
			t.Fatalf("%s route while serving = %d %s", r.name, rr.Code, rr.Body)
		}
	}

	eh.host.MarkEmbeddedDown("demo")
	for _, r := range routes {
		rr := r.call()
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"module_unavailable"`) {
			t.Errorf("%s route after MarkEmbeddedDown = %d %s, want 503 module_unavailable", r.name, rr.Code, rr.Body)
		}
	}
	probe := &hijackProbe{ResponseRecorder: httptest.NewRecorder()}
	upgrade := httptest.NewRequest("GET", "/api/demo/ws", nil)
	upgrade.Header.Set("Connection", "Upgrade")
	upgrade.Header.Set("Upgrade", "websocket")
	eh.h.ServeHTTP(probe, upgrade)
	if probe.Code != http.StatusServiceUnavailable || !strings.Contains(probe.Body.String(), `"code":"module_unavailable"`) {
		t.Errorf("stream route after MarkEmbeddedDown = %d %s, want 503 module_unavailable", probe.Code, probe.Body)
	}
	if probe.hijacked {
		t.Error("the stream route took the connection of an upgrade to a module that is down")
	}
	list, err := eh.host.List()
	if err != nil || len(list) != 1 || list[0]["name"] != "demo" || list[0]["state"] != "stopped" {
		t.Fatalf("List = %v %v, want demo stopped", list, err)
	}
	if _, ok := eh.tokens.Resolve(env.Token); ok {
		t.Fatal("the module token still resolves after MarkEmbeddedDown")
	}

	eh.host.StopEmbedded("demo")
	if rr := eh.do("GET", "/api/demo/x/items"); rr.Code != http.StatusNotFound {
		t.Fatalf("command route after StopEmbedded = %d %s, want 404", rr.Code, rr.Body)
	}
}
