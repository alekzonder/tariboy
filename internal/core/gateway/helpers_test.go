package gateway

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const testPrincipal = "user:customer"

// testManifest is a protocol 2 manifest whose surface lives under /api/<name>/.
func testManifest(name string) modulehost.Manifest {
	ref := map[string]any{"$ref": "#/components/schemas/" + name + "Items"}
	schemas := map[string]map[string]any{name + "Items": {"type": "object"}}
	return modulehost.Manifest{
		Name: name, Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "mod",
		Capabilities: []string{name},
		API: modproto.API{
			Commands: []modproto.Command{
				{
					Path: name + ".ls", Summary: "List items",
					Args:         []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
					HTTP:         &modproto.HTTPRoute{Method: "GET", Path: "/api/" + name + "/{name}/items"},
					ResultSchema: ref, Schemas: schemas,
				},
				{
					Path: name + ".add", Summary: "Add items",
					Args:         []modproto.Arg{{Name: "count", Type: modproto.ArgInt, Required: true}},
					HTTP:         &modproto.HTTPRoute{Method: "POST", Path: "/api/" + name + "/items"},
					ResultSchema: ref, Schemas: schemas,
				},
			},
			Groups:      []modproto.Group{{Path: name, Summary: "Module commands"}},
			RawRoutes:   []modproto.Route{{Method: "GET", Path: "/api/" + name + "/{name}/download"}},
			AgentRoutes: []modproto.AgentRoute{{Method: "POST", Path: "/tools/" + name + "/run", Capability: name}},
		},
	}
}

// moduleCall is one request a test module received.
type moduleCall struct {
	Method, Path string
	Query        string
	Header       http.Header
	Body         string
}

// testModule is the module side: it records calls and answers with answer.
type testModule struct {
	mu     sync.Mutex
	calls  []moduleCall
	answer http.HandlerFunc
}

func (m *testModule) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.calls = append(m.calls, moduleCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(body)})
	answer := m.answer
	m.mu.Unlock()
	if answer == nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		return
	}
	answer(w, r)
}

func (m *testModule) Calls() []moduleCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]moduleCall(nil), m.calls...)
}

// harness is a daemon API server with a core surface and a gateway.
type harness struct {
	reg     *dispatch.Registry
	srv     *api.Server
	gw      *Gateway
	h       http.Handler
	modules map[string]*testModule
}

func coreHandler(c *dispatch.Ctx, p registry.Request) (any, error) { return map[string]any{}, nil }

func newHarness(t *testing.T) *harness {
	t.Helper()
	reg := dispatch.New()
	must(t, reg.RegisterGroup("daemon", "Daemon"))
	must(t, reg.RegisterGroup("agents", "Agents"))
	must(t, reg.Register(dispatch.Command{Path: "daemon.status", Summary: "status",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/daemon/status"}, Handler: coreHandler}))
	must(t, reg.Register(dispatch.Command{Path: "agents.x", Summary: "x",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/x"}, Handler: coreHandler}))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := api.NewServer(reg, &dispatch.Ctx{Version: "test", Log: log})
	hs := &harness{reg: reg, srv: srv, modules: map[string]*testModule{}}
	backend := NewHandlerBackend(func(module string) (http.Handler, bool) {
		m, ok := hs.modules[module]
		return m, ok
	})
	hs.gw = New(reg, backend, func() string { return testPrincipal }, log, srv.RouteTaken)
	srv.SetGateway(hs.gw)
	hs.h = srv.Handler()
	return hs
}

// activate starts a test module named like m and activates its manifest.
func (hs *harness) activate(t *testing.T, m modulehost.Manifest) *testModule {
	t.Helper()
	mod := &testModule{}
	hs.modules[m.Name] = mod
	must(t, hs.gw.Activate(m))
	return mod
}

func (hs *harness) do(method, path, body string, header http.Header) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, rd)
	for k, vs := range header {
		r.Header[k] = vs
	}
	rr := httptest.NewRecorder()
	hs.h.ServeHTTP(rr, r)
	return rr
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func errorCode(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("error body %q: %v", body, err)
	}
	return env.Error.Code
}
