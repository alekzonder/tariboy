package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestProxiedCommandReturnsModuleAnswer(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	mod.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-module")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"ok":true,"result":{"exact":1}}`)
	}
	rr := hs.do("GET", "/api/mod/bob/items?extra=1", "", nil)
	if rr.Code != http.StatusAccepted || rr.Header().Get("Content-Type") != "application/x-module" || rr.Body.String() != `{"ok":true,"result":{"exact":1}}` {
		t.Fatalf("answer = %d %q %q", rr.Code, rr.Header().Get("Content-Type"), rr.Body.String())
	}
	calls := mod.Calls()
	if len(calls) != 1 || calls[0].Method != "POST" || calls[0].Path != "/commands/mod.ls" {
		t.Fatalf("module calls = %+v", calls)
	}
	var body struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(calls[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body.Params, map[string]any{"name": "bob", "extra": "1"}) {
		t.Fatalf("params = %#v", body.Params)
	}

	// A POST body is bound too: the module gets typed values.
	rr = hs.do("POST", "/api/mod/items", `{"count":3}`, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s", rr.Code, rr.Body)
	}
	if got := mod.Calls()[1].Body; got != `{"params":{"count":3}}` {
		t.Fatalf("POST module body = %s", got)
	}
}

func TestBadParamsAnsweredByDaemon(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	cases := map[string]string{`{}`: "missing_param", `{"count":"many"}`: "invalid_param", `{bad`: "bad_json"}
	for body, code := range cases {
		rr := hs.do("POST", "/api/mod/items", body, nil)
		if rr.Code != http.StatusBadRequest || errorCode(t, rr.Body.Bytes()) != code {
			t.Errorf("body %s = %d %s, want 400 %s", body, rr.Code, rr.Body, code)
		}
	}
	if n := len(mod.Calls()); n != 0 {
		t.Fatalf("module called %d times for invalid params", n)
	}
}

func TestSpoofedIdentityHeadersReplaced(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	spoof := http.Header{
		"X-Tariboy-Caller":    {"module:evil"},
		"X-Tariboy-Principal": {"user:root"},
		"X-Tariboy-Agent":     {"evil"},
		"X-Tariboy-Iteration": {"7"},
		"X-Tariboy-Custom":    {"x"},
		"X-Other":             {"kept"},
		// The operator's daemon credentials never reach a module.
		"Authorization": {"Bearer daemon-secret"},
		"Cookie":        {"session=daemon-secret"},
	}
	hs.do("GET", "/api/mod/bob/items?token=daemon-secret&keep=1", "", spoof)
	rr := hs.do("GET", "/api/mod/bob/download?token=daemon-secret&keep=1", "", spoof)
	if rr.Code != 200 {
		t.Fatalf("raw route = %d %s", rr.Code, rr.Body)
	}
	calls := mod.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	for _, c := range calls {
		if strings.Contains(c.Body, "daemon-secret") || strings.Contains(c.Query, "daemon-secret") {
			t.Errorf("%s %s: the query token reached the module: query %q body %q", c.Method, c.Path, c.Query, c.Body)
		}
		for _, k := range []string{"Authorization", "Cookie"} {
			if c.Header.Get(k) != "" {
				t.Errorf("%s %s: %s reached the module", c.Method, c.Path, k)
			}
		}
		for k := range c.Header {
			if strings.HasPrefix(k, "X-Tariboy-") && k != modproto.HeaderCaller && k != modproto.HeaderPrincipal {
				t.Errorf("%s %s: spoofed header %s reached the module", c.Method, c.Path, k)
			}
		}
		if got := c.Header.Values(modproto.HeaderCaller); !reflect.DeepEqual(got, []string{"operator"}) {
			t.Errorf("%s: caller = %q", c.Path, got)
		}
		if got := c.Header.Values(modproto.HeaderPrincipal); !reflect.DeepEqual(got, []string{testPrincipal}) {
			t.Errorf("%s: principal = %q", c.Path, got)
		}
	}
	if calls[1].Path != "/api/mod/bob/download" || calls[1].Query != "keep=1" || calls[1].Header.Get("X-Other") != "kept" {
		t.Fatalf("raw route call = %+v", calls[1])
	}
	if calls[0].Body != `{"params":{"keep":"1","name":"bob"}}` {
		t.Fatalf("command body = %s", calls[0].Body)
	}
}

// A GET or DELETE command cannot declare an argument named token: the gateway
// drops that query parameter, which may carry the daemon's bearer token.
func TestActivateRejectsQueryTokenArgument(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m := testManifest("mod")
	m.API.Commands[0].Args = append(m.API.Commands[0].Args, modproto.Arg{Name: "token", Type: modproto.ArgString})
	hs.modules["mod"] = &testModule{}
	if err := hs.gw.Activate(m); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("Activate = %v, want a token argument error", err)
	}
	// In a POST body the name is harmless.
	m = testManifest("mod")
	m.API.Commands[1].Args = append(m.API.Commands[1].Args, modproto.Arg{Name: "token", Type: modproto.ArgString})
	must(t, hs.gw.Activate(m))
}

func TestDeadBackendAnswers503(t *testing.T) {
	t.Parallel()
	for _, m := range []modulehost.Manifest{testManifest("mod"), deadlineManifest()} {
		hs := newHarness(t)
		hs.activate(t, m)
		delete(hs.modules, "mod") // the process is gone
		for _, req := range [][2]string{{"GET", "/api/mod/bob/items"}, {"GET", "/api/mod/bob/download"}} {
			rr := hs.do(req[0], req[1], "", nil)
			if rr.Code != http.StatusServiceUnavailable || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
				t.Errorf("%s %s = %d %s, want 503 module_unavailable", req[0], req[1], rr.Code, rr.Body)
			}
		}
	}
}

func TestHungModuleAnswers503WithinTimeout(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.gw.CommandTimeout = 100 * time.Millisecond
	mod := hs.activate(t, testManifest("mod"))
	mod.answer = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	for _, req := range [][2]string{{"GET", "/api/mod/bob/items"}, {"GET", "/api/mod/bob/download"}} {
		start := time.Now()
		rr := hs.do(req[0], req[1], "", nil)
		if rr.Code != http.StatusServiceUnavailable || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
			t.Errorf("%s = %d %s, want 503 module_unavailable", req[1], rr.Code, rr.Body)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s answered after %s", req[1], d)
		}
	}
}

func TestOpenAPIAndHelpFollowActivation(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	openapi := hs.do("GET", "/api/openapi.json", "", nil).Body.String()
	help := hs.do("GET", "/api/help.json", "", nil).Body.String()
	if !strings.Contains(openapi, `"/api/mod/{name}/items"`) || !strings.Contains(openapi, `"operationId":"mod.ls"`) || !strings.Contains(openapi, `"modItems"`) {
		t.Fatalf("openapi lacks the module command: %s", openapi)
	}
	if !strings.Contains(help, `"mod":{`) || !strings.Contains(help, `"List items"`) {
		t.Fatalf("help lacks the module command: %s", help)
	}

	hs.gw.Deactivate("mod")
	openapi = hs.do("GET", "/api/openapi.json", "", nil).Body.String()
	help = hs.do("GET", "/api/help.json", "", nil).Body.String()
	if strings.Contains(openapi, "/api/mod/") || strings.Contains(help, `"List items"`) {
		t.Fatalf("module command still listed: %s %s", openapi, help)
	}
	if _, ok := hs.reg.Group("mod"); ok {
		t.Fatal("module group still registered")
	}
	for _, path := range []string{"/api/mod/bob/items", "/api/mod/bob/download"} {
		if rr := hs.do("GET", path, "", nil); rr.Code != 404 || errorCode(t, rr.Body.Bytes()) != "not_found" {
			t.Fatalf("after Deactivate %s = %d %s, want 404", path, rr.Code, rr.Body)
		}
	}
	hs.gw.Deactivate("mod")     // already gone: no-op
	hs.gw.Deactivate("unknown") // never active: no-op
}

// The daemon activates modules before its listeners bind, so the server
// handler is built with module commands in the registry. They are served
// through the gateway, and after Deactivate they are the ordinary 404.
func TestModuleActivatedBeforeHandlerBuilt(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	hs.h = hs.srv.Handler() // rebuilt with the module commands registered
	if rr := hs.do("POST", "/api/mod/items", `{"count":1}`, nil); rr.Code != 200 || len(mod.Calls()) != 1 {
		t.Fatalf("module command = %d %s, calls %d", rr.Code, rr.Body, len(mod.Calls()))
	}
	hs.gw.Deactivate("mod")
	for _, req := range [][2]string{{"POST", "/api/mod/items"}, {"GET", "/api/mod/bob/items"}, {"GET", "/api/mod/bob/download"}} {
		rr := hs.do(req[0], req[1], `{"count":1}`, nil)
		want := "unknown route " + req[0] + " " + req[1]
		if rr.Code != 404 || errorCode(t, rr.Body.Bytes()) != "not_found" || !strings.Contains(rr.Body.String(), want) {
			t.Errorf("after Deactivate %s %s = %d %s, want 404 %q", req[0], req[1], rr.Code, rr.Body, want)
		}
	}
}

func TestActivateReplacesActiveVersion(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	next := testManifest("mod")
	next.Version = "2.0.0"
	next.API.Commands = next.API.Commands[:1]
	must(t, hs.gw.Activate(next))
	if _, ok := hs.reg.Get("mod.add"); ok {
		t.Fatal("command of the old version still registered")
	}
	if rr := hs.do("GET", "/api/mod/bob/items", "", nil); rr.Code != 200 {
		t.Fatalf("new version route = %d %s", rr.Code, rr.Body)
	}
	if rr := hs.do("POST", "/api/mod/items", `{"count":1}`, nil); rr.Code != 404 {
		t.Fatalf("old version route = %d, want 404", rr.Code)
	}
}

func TestAgentRoutesRecorded(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	got := hs.gw.agentRoutes()
	want := []moduleAgentRoute{{Module: "mod", Route: modproto.AgentRoute{Method: "POST", Path: "/tools/mod/run", Capability: "mod"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agent routes = %+v", got)
	}
	hs.gw.Deactivate("mod")
	if got := hs.gw.agentRoutes(); len(got) != 0 {
		t.Fatalf("agent routes after Deactivate = %+v", got)
	}
}

func TestActivateConflictsChangeNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]func(m *modulehost.Manifest){
		"core command path":   func(m *modulehost.Manifest) { m.API.Commands[0].Path = "daemon.status" },
		"core command route":  func(m *modulehost.Manifest) { m.API.Commands[0].HTTP.Path = "/api/daemon/status" },
		"core route wildcard": func(m *modulehost.Manifest) { m.API.Commands[0].HTTP.Path = "/api/agents/{id}/x" },
		"core group": func(m *modulehost.Manifest) {
			m.API.Groups = append(m.API.Groups, modproto.Group{Path: "daemon", Summary: "Daemon"})
		},
		"group is core command": func(m *modulehost.Manifest) { m.API.Groups[0].Path = "daemon.status" },
		"core raw route":        func(m *modulehost.Manifest) { m.API.RawRoutes[0].Path = "/api/agents/{agent}/terminal" },
		"raw route on command":  func(m *modulehost.Manifest) { m.API.RawRoutes[0].Path = "/api/daemon/status" },
		"command on raw route":  func(m *modulehost.Manifest) { m.API.Commands[0].HTTP.Path = "/api/openapi.json" },
		"other module path":     func(m *modulehost.Manifest) { m.API.Commands[0].Path = "other.ls" },
		"other module route":    func(m *modulehost.Manifest) { m.API.Commands[0].HTTP.Path = "/api/other/{x}/items" },
		"other module group": func(m *modulehost.Manifest) {
			m.API.Groups = append(m.API.Groups, modproto.Group{Path: "other", Summary: "Module commands"})
		},
		"other module raw":      func(m *modulehost.Manifest) { m.API.RawRoutes[0].Path = "/api/other/{name}/download" },
		"raw on module command": func(m *modulehost.Manifest) { m.API.RawRoutes[0].Path = "/api/other/{name}/items" },
		"other module agent":    func(m *modulehost.Manifest) { m.API.AgentRoutes[0].Path = "/tools/other/run" },
		"overlapping patterns":  func(m *modulehost.Manifest) { m.API.RawRoutes[0].Path = "/api/other/x/{y}" },
		"missing parent group":  func(m *modulehost.Manifest) { m.API.Commands[0].Path = "nogroup.ls" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hs := newHarness(t)
			other := testManifest("other")
			other.API.RawRoutes = append(other.API.RawRoutes, modproto.Route{Method: "GET", Path: "/api/other/{x}/x"})
			hs.activate(t, other)
			beforeCmds, beforeGroups := hs.reg.Commands(), hs.reg.Groups()
			beforeAgent := hs.gw.agentRoutes()

			m := testManifest("mod")
			mutate(&m)
			hs.modules["mod"] = &testModule{}
			err := hs.gw.Activate(m)
			if err == nil {
				t.Fatal("conflicting manifest activated")
			}
			if !reflect.DeepEqual(paths(hs.reg.Commands()), paths(beforeCmds)) || !reflect.DeepEqual(hs.reg.Groups(), beforeGroups) {
				t.Fatalf("registry changed: %v %v", paths(hs.reg.Commands()), hs.reg.Groups())
			}
			if !reflect.DeepEqual(hs.gw.agentRoutes(), beforeAgent) {
				t.Fatalf("agent routes changed: %+v", hs.gw.agentRoutes())
			}
			// Untouched routes of the rejected manifest are not served.
			if rr := hs.do("POST", "/api/mod/items", `{"count":1}`, nil); rr.Code != 404 {
				t.Fatalf("rejected module served: %d", rr.Code)
			}
			// The core and the other module keep working.
			if rr := hs.do("GET", "/api/daemon/status", "", nil); rr.Code != 200 {
				t.Fatalf("core route = %d", rr.Code)
			}
			if rr := hs.do("GET", "/api/other/bob/items", "", nil); rr.Code != 200 {
				t.Fatalf("other module route = %d %s", rr.Code, rr.Body)
			}
			t.Log(err)
		})
	}
}

// A failed version switch keeps the active version.
func TestActivateConflictKeepsActiveVersion(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	next := testManifest("mod")
	next.API.Commands[0].Path = "daemon.status"
	if err := hs.gw.Activate(next); err == nil {
		t.Fatal("conflicting version activated")
	}
	if rr := hs.do("POST", "/api/mod/items", `{"count":1}`, nil); rr.Code != 200 {
		t.Fatalf("active version lost: %d %s", rr.Code, rr.Body)
	}
	if _, ok := hs.reg.Get("mod.ls"); !ok {
		t.Fatal("active version unregistered")
	}
}

func TestRawRouteStreams(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	const size = 1 << 20
	payload := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	release := make(chan struct{})
	mod.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload[:1024])
		w.(http.Flusher).Flush()
		select { // the rest only after the client saw the first chunk
		case <-release:
		case <-r.Context().Done():
			return
		}
		for off := 1024; off < size; off += 64 << 10 {
			_, _ = w.Write(payload[off:min(off+64<<10, size)])
		}
	}
	ts := httptest.NewServer(hs.h)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/mod/bob/download")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("raw route = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	br := bufio.NewReader(resp.Body)
	first := make([]byte, 1024)
	if _, err := io.ReadFull(br, first); err != nil {
		t.Fatalf("first chunk not streamed: %v", err)
	}
	close(release)
	rest, err := io.ReadAll(br)
	if err != nil {
		t.Fatal(err)
	}
	if got := append(first, rest...); !bytes.Equal(got, payload) {
		t.Fatalf("body = %d bytes, want %d identical bytes", len(got), size)
	}
}

func paths(cmds []dispatch.Command) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, c.Path)
	}
	return out
}

func deadlineManifest() modulehost.Manifest {
	m := testManifest("mod")
	m.Permissions = []string{modproto.PermOperationsWrite}
	add := &m.API.Commands[1]
	add.Args = append(add.Args, modproto.Arg{Name: "wait", Type: modproto.ArgBool})
	m.API.RawRoutes = append(m.API.RawRoutes, modproto.Route{Method: "POST", Path: "/api/mod/upload"})
	m.State.OperatorDeadlines = map[string]modproto.OperatorDeadline{
		"GET /api/mod/{name}/items":    modproto.DeadlineCaller,
		"POST /api/mod/items":          modproto.DeadlineWait,
		"GET /api/mod/{name}/download": modproto.DeadlineCaller,
		"POST /api/mod/upload":         modproto.DeadlineCaller,
	}
	return m
}

const slowAnswer = 35 * time.Second

type slowBody struct {
	ctx             context.Context
	started, closed bool
}

func (b *slowBody) Read(p []byte) (int, error) {
	if !b.started {
		b.started = true
		return copy(p, "start"), nil
	}
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-time.After(slowAnswer):
		return copy(p, "end"), io.EOF
	}
}

func (b *slowBody) Close() error { b.closed = true; return nil }

type slowBackend struct {
	slowHeaders bool
	called      bool
	body        *slowBody
}

func (b *slowBackend) Do(_ string, r *http.Request) (*http.Response, error) {
	b.called = true
	if r.Body != nil {
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
	}
	body := &slowBody{ctx: r.Context()}
	var response io.ReadCloser = body
	if b.slowHeaders {
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(slowAnswer):
		}
		response = io.NopCloser(strings.NewReader("startend"))
	} else {
		b.body = body
	}
	return &http.Response{StatusCode: 202, Header: http.Header{"Content-Type": {"application/x-module"}}, Body: response}, nil
}

func TestOperatorDeadlines(t *testing.T) {
	t.Parallel()
	const wait = `{"count":1,"wait":true}`
	const add = "POST /api/mod/items"
	const list = "GET /api/mod/bob/items"
	const download = "GET /api/mod/bob/download"
	const raw = "GET /api/mod/{name}/download"
	for _, tc := range []struct {
		name, request, body string
		change              func(*modulehost.Manifest)
		want                int
	}{
		{"caller", list, "", nil, 202},
		{"wait", add, wait, nil, 202},
		{"bound wait", add, `{"count":1,"wait":"true"}`, nil, 202},
		{"missing wait", add, `{"count":1}`, nil, 503},
		{"false wait", add, `{"count":1,"wait":false}`, nil, 503},
		{"bad wait", add, `{"count":1,"wait":"later"}`, nil, 400},
		{"no permission", add, wait, func(m *modulehost.Manifest) { m.Permissions = nil }, 503},
		{"undeclared", add, wait, func(m *modulehost.Manifest) { m.API.Commands[1].Args = m.API.Commands[1].Args[:1] }, 503},
		{"string", add, `{"count":1,"wait":"true"}`, func(m *modulehost.Manifest) { m.API.Commands[1].Args[1].Type = modproto.ArgString }, 503},
		{"schema", add, wait, func(m *modulehost.Manifest) { m.API.Commands[1].Args[1].Schema = map[string]any{"type": "boolean"} }, 503},
		{"unknown", add, wait, func(m *modulehost.Manifest) { m.State.OperatorDeadlines[add] = "other" }, 503},
		{"ordinary command body", add, wait, func(m *modulehost.Manifest) { delete(m.State.OperatorDeadlines, add) }, 503},
		{"staging", download, "", nil, 202},
		{"stream", download, "", func(m *modulehost.Manifest) { m.API.RawRoutes[0].Stream = true }, 503},
		{"ordinary raw headers", download, "", func(m *modulehost.Manifest) { delete(m.State.OperatorDeadlines, raw) }, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := deadlineManifest()
				if tc.change != nil {
					tc.change(&m)
				}
				hs := newHarness(t)
				hs.activate(t, m)
				checkSlowRequest(t, hs, tc.request, tc.body, tc.request == download, tc.want)
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		hs := newHarness(t)
		hs.activate(t, testManifest("mod"))
		checkSlowRequest(t, hs, download, "", false, 202)
		hs.activate(t, deadlineManifest())
		hs.gw.backend = &slowBackend{slowHeaders: true}
		req := httptest.NewRequest("POST", "/api/mod/upload", &slowBody{ctx: t.Context()})
		rr := httptest.NewRecorder()
		start := time.Now()
		hs.h.ServeHTTP(rr, req)
		if rr.Code != 202 || rr.Body.String() != "startend" || time.Since(start) != 2*slowAnswer {
			t.Fatalf("upload = %d %s after %s", rr.Code, rr.Body, time.Since(start))
		}

		for _, path := range []string{"/api/mod/bob/items", "/api/mod/bob/download"} {
			backend := &slowBackend{}
			hs.gw.backend = backend
			deadline := time.Now().Add(32 * time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			time.AfterFunc(time.Second, cancel)
			start = time.Now()
			hs.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", path, nil))
			if time.Since(start) != time.Second || backend.body == nil || !backend.body.closed || backend.body.ctx.Err() != context.Canceled {
				t.Fatalf("%s cancel after %s: body %+v", path, time.Since(start), backend.body)
			}
			if got, ok := backend.body.ctx.Deadline(); !ok || !got.Equal(deadline) {
				t.Fatalf("%s module deadline = %v, want caller's %v", path, got, deadline)
			}
		}
	})
}

func checkSlowRequest(t *testing.T, hs *harness, request, body string, headers bool, want int) {
	t.Helper()
	backend := &slowBackend{slowHeaders: headers}
	hs.gw.backend = backend
	method, path, _ := strings.Cut(request, " ")
	start := time.Now()
	rr := hs.do(method, path, body, nil)
	elapsed := time.Since(start)
	if rr.Code != want || (backend.body != nil && !backend.body.closed) {
		t.Fatalf("%s = %d %s after %s, body %+v", request, rr.Code, rr.Body, elapsed, backend.body)
	}
	switch want {
	case 400:
		if backend.called {
			t.Fatal("invalid wait dispatched")
		}
	case 503:
		if elapsed != 30*time.Second || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
			t.Fatalf("timeout after %s: %s", elapsed, rr.Body)
		}
	case 202:
		if elapsed != slowAnswer || rr.Body.String() != "startend" || rr.Header().Get("Content-Type") != "application/x-module" {
			t.Fatalf("answer after %s: %q %s", elapsed, rr.Header(), rr.Body)
		}
	}
}

func TestOperatorDeadlinesAreHostOnly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := deadlineManifest()
		raw, err := json.Marshal(m)
		must(t, err)
		if bytes.Contains(raw, []byte("OperatorDeadlines")) || bytes.Contains(raw, []byte("operator_deadlines")) {
			t.Fatal("host policy serialized")
		}
		policy, err := json.Marshal(m.State.OperatorDeadlines)
		must(t, err)
		for _, key := range []string{"", "OperatorDeadlines", "operator_deadlines"} {
			input := raw
			if key != "" {
				input = []byte(`{"` + key + `":` + string(policy) + `,` + string(raw[1:]))
			}
			parsed, err := modulehost.ParseManifest(input)
			must(t, err)
			if parsed.State.OperatorDeadlines != nil {
				t.Fatalf("%q accepted", key)
			}
			hs := newHarness(t)
			m := deadlineManifest()
			hs.activate(t, m)
			clear(m.State.OperatorDeadlines)
			hs.activate(t, testManifest("other")) // Force another table rebuild.
			checkSlowRequest(t, hs, "POST /api/mod/items", `{"count":1,"wait":true}`, false, 202)
			hs.activate(t, parsed)
			checkSlowRequest(t, hs, "POST /api/mod/items", `{"count":1,"wait":true}`, false, 503)
			checkSlowRequest(t, hs, "GET /api/mod/bob/download", "", true, 503)
		}
	})
}
