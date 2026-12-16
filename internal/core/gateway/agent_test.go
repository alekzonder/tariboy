package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func hasOnly(caps ...string) func(string) bool {
	return func(c string) bool {
		for _, x := range caps {
			if x == c {
				return true
			}
		}
		return false
	}
}

func serveAgent(hs *harness, agent, iteration string, has func(string) bool, r *http.Request) (*httptest.ResponseRecorder, bool) {
	rr := httptest.NewRecorder()
	ok := hs.gw.ServeAgent(agent, iteration)(rr, r, has)
	return rr, ok
}

func TestServeAgentProxiesWithIdentity(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	mod.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Custom", "yes")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "payload")
	}
	r := httptest.NewRequest("POST", "/tools/mod/run?a=1&b=2", strings.NewReader(`{"x":1}`))
	r.Header.Set("X-Tariboy-Agent", "intruder")
	r.Header.Set("X-Tariboy-Principal", "user:customer")
	r.Header.Set("Authorization", "Bearer secret")
	r.Header.Set("Cookie", "s=1")
	rr, ok := serveAgent(hs, "bob", "bob-7", hasOnly("mod"), r)
	if !ok || rr.Code != http.StatusAccepted || rr.Body.String() != "payload" || rr.Header().Get("X-Custom") != "yes" {
		t.Fatalf("ok=%v %d %q %v", ok, rr.Code, rr.Body, rr.Header())
	}
	calls := mod.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	c := calls[0]
	if c.Method != "POST" || c.Path != "/tools/mod/run" || c.Query != "a=1&b=2" || c.Body != `{"x":1}` {
		t.Fatalf("call = %+v", c)
	}
	want := map[string]string{
		modproto.HeaderCaller: "agent", modproto.HeaderPrincipal: "agent:bob",
		modproto.HeaderAgent: "bob", modproto.HeaderIteration: "bob-7",
	}
	for k, v := range want {
		if got := c.Header.Values(k); len(got) != 1 || got[0] != v {
			t.Errorf("%s = %v, want %s", k, got, v)
		}
	}
	if c.Header.Get("Authorization") != "" || c.Header.Get("Cookie") != "" {
		t.Errorf("credentials forwarded: %v", c.Header)
	}
}

func TestServeAgentOmitsEmptyIteration(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	r := httptest.NewRequest("POST", "/tools/mod/run", nil)
	r.Header.Set("X-Tariboy-Iteration", "forged")
	if _, ok := serveAgent(hs, "bob", "", hasOnly("mod"), r); !ok {
		t.Fatal("not served")
	}
	if got := mod.Calls()[0].Header.Values(modproto.HeaderIteration); len(got) != 0 {
		t.Fatalf("iteration header = %v", got)
	}
}

func TestServeAgentWithoutCapabilityIsGated(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	rr, ok := serveAgent(hs, "bob", "i", hasOnly(), httptest.NewRequest("POST", "/tools/mod/run", nil))
	if !ok {
		t.Fatal("not served")
	}
	want := httptest.NewRecorder()
	agentapi.WriteCapabilityDisabled(want, "mod")
	if rr.Code != 404 || rr.Body.String() != want.Body.String() {
		t.Fatalf("got %d %q, want %q", rr.Code, rr.Body, want.Body)
	}
	if len(mod.Calls()) != 0 {
		t.Fatal("module was called")
	}
}

func TestServeAgentUnknownPathIsNotMine(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	for _, c := range [][2]string{{"POST", "/tools/other/x"}, {"GET", "/tools/mod/run"}} {
		rr, ok := serveAgent(hs, "bob", "i", hasOnly("mod"), httptest.NewRequest(c[0], c[1], nil))
		if ok || rr.Body.Len() != 0 {
			t.Errorf("%s %s: ok=%v body=%q", c[0], c[1], ok, rr.Body)
		}
	}
}

func TestServeAgentAbsentModule(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	r := httptest.NewRequest("GET", "/tools/script/ls", nil)
	rr, ok := serveAgent(hs, "bob", "i", hasOnly("scripts"), r)
	if !ok || rr.Code != 503 || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
		t.Fatalf("ok=%v %d %s", ok, rr.Code, rr.Body)
	}
	if !strings.Contains(rr.Body.String(), "capability scripts is provided by module scripts, which is not installed or not running") {
		t.Fatalf("message: %s", rr.Body)
	}
	rr, ok = serveAgent(hs, "bob", "i", hasOnly(), r)
	want := httptest.NewRecorder()
	agentapi.WriteCapabilityDisabled(want, "scripts")
	if !ok || rr.Code != 404 || rr.Body.String() != want.Body.String() {
		t.Fatalf("no capability: ok=%v %d %s", ok, rr.Code, rr.Body)
	}
}

// The goal capability is the tasks module's: while no module serves it,
// POST /tools/goal/set is 503 module_unavailable naming the tasks module for
// an agent with the capability, and 404 capability_disabled for one without.
func TestServeAgentGoalSetWithoutTheTasksModule(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	r := httptest.NewRequest("POST", "/tools/goal/set", strings.NewReader(`{"key":"T-1"}`))
	rr, ok := serveAgent(hs, "bob", "bob-1", hasOnly("goal"), r)
	if !ok || rr.Code != 503 || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable ||
		!strings.Contains(rr.Body.String(), "capability goal is provided by module tasks, which is not installed or not running") {
		t.Fatalf("ok=%v %d %s", ok, rr.Code, rr.Body)
	}
	rr, ok = serveAgent(hs, "bob", "bob-1", hasOnly("tasks"), httptest.NewRequest("POST", "/tools/goal/set", nil))
	want := httptest.NewRecorder()
	agentapi.WriteCapabilityDisabled(want, "goal")
	if !ok || rr.Code != 404 || rr.Body.String() != want.Body.String() {
		t.Fatalf("no capability: ok=%v %d %s", ok, rr.Code, rr.Body)
	}
}

// While the module that owns a capability prefix is active, a path or method
// under the prefix that no declared route matches is the tools socket's 404
// not_found, not 503: the module is there, the route is not.
func TestServeAgentUnknownRouteOfAnActiveModuleIsNotFound(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m := testManifest("scripts")
	m.API.AgentRoutes = []modproto.AgentRoute{{Method: "GET", Path: "/tools/script/ls", Capability: "scripts"}}
	mod := hs.activate(t, m)
	for _, c := range [][2]string{{"GET", "/tools/script/nope"}, {"POST", "/tools/script/ls"}} {
		rr, ok := serveAgent(hs, "bob", "i", hasOnly("scripts"), httptest.NewRequest(c[0], c[1], nil))
		if !ok || rr.Code != 404 || errorCode(t, rr.Body.Bytes()) != "not_found" ||
			!strings.Contains(rr.Body.String(), "unknown agent route "+c[0]+" "+c[1]) {
			t.Errorf("%s %s: ok=%v %d %s, want the tools socket's 404 not_found", c[0], c[1], ok, rr.Code, rr.Body)
		}
	}
	// Without the capability the answer stays capability_disabled.
	rr, ok := serveAgent(hs, "bob", "i", hasOnly(), httptest.NewRequest("GET", "/tools/script/nope", nil))
	want := httptest.NewRecorder()
	agentapi.WriteCapabilityDisabled(want, "scripts")
	if !ok || rr.Code != 404 || rr.Body.String() != want.Body.String() {
		t.Fatalf("no capability: ok=%v %d %s", ok, rr.Code, rr.Body)
	}
	if len(mod.Calls()) != 0 {
		t.Fatal("module was called")
	}
}

func TestServeAgentModuleDownAndTimeout(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	mod := hs.activate(t, testManifest("mod"))
	hs.gw.AgentTimeout = 50 * time.Millisecond
	mod.answer = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	rr, ok := serveAgent(hs, "bob", "i", hasOnly("mod"), httptest.NewRequest("POST", "/tools/mod/run", nil))
	if !ok || rr.Code != 503 || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
		t.Fatalf("timeout: ok=%v %d %s", ok, rr.Code, rr.Body)
	}
	delete(hs.modules, "mod")
	rr, ok = serveAgent(hs, "bob", "i", hasOnly("mod"), httptest.NewRequest("POST", "/tools/mod/run", nil))
	if !ok || rr.Code != 503 {
		t.Fatalf("down: ok=%v %d %s", ok, rr.Code, rr.Body)
	}
}

func TestServeAgentAfterDeactivate(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.activate(t, testManifest("mod"))
	hs.gw.Deactivate("mod")
	if _, ok := serveAgent(hs, "bob", "i", hasOnly("mod"), httptest.NewRequest("POST", "/tools/mod/run", nil)); ok {
		t.Fatal("route still served")
	}
}

func TestActivateRejectsCoreAgentRoute(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.gw.AgentRouteTaken = agentapi.CoreRouteTaken
	m := testManifest("mod")
	m.API.AgentRoutes = []modproto.AgentRoute{{Method: "POST", Path: "/tools/mail/{verb}", Capability: "mod"}}
	err := hs.gw.Activate(m)
	if err == nil || !strings.Contains(err.Error(), "the core") {
		t.Fatalf("err = %v", err)
	}
	if got := hs.gw.agentRoutes(); len(got) != 0 {
		t.Fatalf("agent routes = %+v", got)
	}
	must(t, hs.gw.Activate(testManifest("mod")))
}

func TestAssessmentAbsent(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	for _, tc := range []struct {
		method, path string
		granted      bool
		want         int
	}{
		{"GET", "/tools/assessment/ls", false, 503},
		{"GET", "/tools/assessment/show/as-1", false, 503},
		{"GET", "/tools/assessment/show/", false, 404},
		{"GET", "/tools/assessment/show/%2e%2e", false, 404},
		{"GET", "/tools/assessment/show/a%2Fb", false, 404},
		{"HEAD", "/tools/assessment/show/as-1", false, 404},
		{"GET", "/tools/assessment/show/as-1/extra", false, 404},
		{"GET", "/tools/assessment/ls/extra", false, 404},
		{"HEAD", "/tools/assessment/ls", false, 404},
		{"POST", "/tools/assessment/add", false, 404},
		{"POST", "/tools/assessment/add", true, 503},
	} {
		has := func(c string) bool { return tc.granted && c == "assessments" }
		rr, ok := serveAgent(hs, "bob", "", has, httptest.NewRequest(tc.method, tc.path, nil))
		code := "capability_disabled"
		if tc.want == 503 {
			code = modproto.CodeModuleUnavailable
		}
		if !ok || rr.Code != tc.want || errorCode(t, rr.Body.Bytes()) != code {
			t.Errorf("%s %s granted=%v: served=%v %d %s, want %d %s", tc.method, tc.path, tc.granted, ok, rr.Code, rr.Body, tc.want, code)
		}
	}
}

func TestAssessmentReadGrantOnlyForPinnedProvider(t *testing.T) {
	t.Parallel()
	m, err := modulehost.AssessmentsManifest("1.0.0")
	must(t, err)
	raw, err := json.Marshal(m)
	must(t, err)
	copied, err := modulehost.ParseManifest(raw)
	must(t, err)
	hs := newHarness(t)
	check := func(method, path, code string, status int, caps ...string) {
		t.Helper()
		r := httptest.NewRequest(method, "/tools/assessment/"+path, nil)
		r.Header.Set(modproto.HeaderAgent, "forged")
		r.Header.Set(modproto.HeaderIteration, "forged")
		rr, ok := serveAgent(hs, "judge", "it-judge", hasOnly(caps...), r)
		if !ok || rr.Code != status || errorCode(t, rr.Body.Bytes()) != code {
			t.Errorf("%s %s: served=%v %d %s, want %d %s", method, path, ok, rr.Code, rr.Body, status, code)
		}
	}
	for _, variant := range []string{"renamed", "copied", "broader"} {
		candidate := copied
		switch variant {
		case "renamed":
			candidate = m
			candidate.Name = "other"
		case "broader":
			candidate = m
			candidate.API.AgentRoutes = []modproto.AgentRoute{{Method: "GET", Path: "/tools/assessment/{rest...}", Capability: "assessments"}}
		}
		mod := hs.activate(t, candidate)
		check("GET", "ls", "capability_disabled", 404)
		check("GET", "show/as-1", "capability_disabled", 404)
		if len(mod.Calls()) != 0 {
			t.Fatalf("%s declaration granted access", variant)
		}
		hs.gw.Deactivate(candidate.Name)
	}
	mod := hs.activate(t, m)
	check("GET", "ls?history=1", "", 200)
	check("GET", "show/as-1", "", 200)
	check("HEAD", "ls", "capability_disabled", 404)
	check("POST", "add", "capability_disabled", 404)
	check("POST", "add", "", 200, "assessments")
	check("GET", "unknown", "not_found", 404, "assessments")
	check("GET", "show/as-1/extra", "capability_disabled", 404)
	for _, path := range []string{"show/%2e%2e", "show/a%2Fb"} {
		r := httptest.NewRequest("GET", "/tools/assessment/"+path, nil)
		rr, ok := serveAgent(hs, "judge", "it-judge", hasOnly(), r)
		if !ok || rr.Code != 404 {
			t.Errorf("%s: served=%v %d %s", path, ok, rr.Code, rr.Body)
		}
	}
	calls := mod.Calls()
	if len(calls) != 3 || calls[2].Header.Get(modproto.HeaderAgent) != "judge" || calls[2].Header.Get(modproto.HeaderIteration) != "it-judge" {
		t.Fatalf("forwarded calls = %+v", calls)
	}
	delete(hs.modules, m.Name)
	check("GET", "ls", modproto.CodeModuleUnavailable, 503)
}
