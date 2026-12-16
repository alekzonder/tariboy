package moduleapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var updateModuleOpenAPI = flag.Bool("update-module-openapi", false, "rewrite testdata/openapi.json")

// capDirectory knows agent alice with an inbox cap of 2, and the plugin echo.
type capDirectory struct{}

func (capDirectory) AgentExists(name string) (bool, error) { return name == "alice", nil }
func (capDirectory) InboxCap(string) (int, error)          { return 2, nil }
func (capDirectory) CustomerLogin() string                 { return "customer" }
func (capDirectory) PluginInstalled(name string) (bool, error) {
	return name == "echo", nil
}
func (d capDirectory) PluginReceivesMail(name string) (bool, error) { return d.PluginInstalled(name) }
func (capDirectory) GroupMembers(string) ([]string, bool, error)    { return nil, false, nil }

// recorder is a Sender that keeps the letters it is given.
type recorder struct{ letters []mail.Letter }

func (r *recorder) Send(l mail.Letter) ([]mail.Letter, error) {
	r.letters = append(r.letters, l)
	return []mail.Letter{l}, nil
}

func (r *recorder) CloseMatching(mail.Match, string) (int, error) { return 0, nil }

func (r *recorder) ListMatching(mail.Match) ([]mail.Letter, error) { return nil, nil }

type fakeAgents struct {
	views []modproto.AgentView
	err   error
}

func (f fakeAgents) ListAgents() ([]modproto.AgentView, error) { return f.views, f.err }
func (f fakeAgents) GetAgent(name string) (modproto.AgentView, bool, error) {
	for _, v := range f.views {
		if v.Name == name {
			return v, true, nil
		}
	}
	return modproto.AgentView{}, false, f.err
}
func (f fakeAgents) ListGroups() ([]modproto.GroupView, error) { return nil, f.err }
func (f fakeAgents) RecentIterations(string) ([]modproto.IterationView, error) {
	return nil, f.err
}
func (f fakeAgents) TerminalIterations(string) ([]modproto.IterationView, error) {
	return nil, f.err
}

func module(perms ...string) plugins.Identity {
	return plugins.Identity{Name: "scripts", Protocol: 2, Permissions: perms, Send: true,
		Senders: []string{"system:scripts"}, LegacyKeyPrefixes: []string{"script-run:"}}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func call(a *API, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	a.ServeHTTP(rr, req)
	return rr
}

func errCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("body %q: %v", rr.Body, err)
	}
	return env.Error.Code
}

func TestAuthMatrix(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	rec := &recorder{}
	a := New(Config{Tokens: reg, Mail: rec, Agents: fakeAgents{}, Log: quiet()})
	full, _ := reg.Mint(module(modproto.PermMailSend, modproto.PermAgentsRead))
	readOnly, _ := reg.Mint(module(modproto.PermAgentsRead))
	v1, _ := reg.Mint(plugins.Identity{Name: "echo", Send: true, Protocol: 1, Permissions: []string{modproto.PermMailSend}})
	sendBody := `{"to":"agent:alice","text":"x"}`
	tests := []struct {
		name, method, path, token, body string
		status                          int
		code                            string
	}{
		{"no token", "POST", "/api/module/v1/mail/send", "", sendBody, 401, "unauthorized"},
		{"unknown token", "POST", "/api/module/v1/mail/send", "plg-nope", sendBody, 401, "unauthorized"},
		{"protocol 1 token", "POST", "/api/module/v1/mail/send", v1, sendBody, 403, "forbidden"},
		{"missing permission", "POST", "/api/module/v1/mail/send", readOnly, sendBody, 403, "forbidden"},
		{"granted send", "POST", "/api/module/v1/mail/send", full, sendBody, 200, ""},
		{"granted agents", "GET", "/api/module/v1/agents", readOnly, "", 200, ""},
		{"unknown route", "GET", "/api/module/v1/nope", full, "", 404, "not_found"},
		{"wrong method", "GET", "/api/module/v1/mail/send", full, "", 404, "not_found"},
	}
	for _, tc := range tests {
		rr := call(a, tc.method, tc.path, tc.token, tc.body)
		if rr.Code != tc.status {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, rr.Code, tc.status, rr.Body)
			continue
		}
		if tc.code != "" && errCode(t, rr) != tc.code {
			t.Errorf("%s: code = %s, want %s", tc.name, errCode(t, rr), tc.code)
		}
	}
}

func TestPluginTokenHeader(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Agents: fakeAgents{}, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermAgentsRead))
	req := httptest.NewRequest("GET", "/api/module/v1/agents", nil)
	req.Header.Set("X-Plugin-Token", tok)
	rr := httptest.NewRecorder()
	a.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("X-Plugin-Token status = %d %s", rr.Code, rr.Body)
	}
}

func TestMissingDependencyAnswers503(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermMailSend, modproto.PermAgentsRead))
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/module/v1/mail/send"}, {"GET", "/api/module/v1/agents"}, {"GET", "/api/module/v1/agents/alice"},
	} {
		rr := call(a, c.method, c.path, tok, `{}`)
		if rr.Code != 503 || errCode(t, rr) != "unavailable" {
			t.Errorf("%s %s = %d %s", c.method, c.path, rr.Code, rr.Body)
		}
	}
}

func TestMailFromRules(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	rec := &recorder{}
	a := New(Config{Tokens: reg, Mail: rec, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermMailSend))
	cases := []struct {
		from   string
		status int
		want   string
	}{
		{"", 200, "plugin:scripts"},
		{"plugin:scripts", 200, "plugin:scripts"},
		{"system:scripts", 200, "system:scripts"},
		{"system:other", 403, ""},
		{"plugin:echo", 403, ""},
		{"agent:alice", 403, ""},
	}
	for _, c := range cases {
		rec.letters = nil
		body, _ := json.Marshal(modproto.MailSendRequest{From: c.from, To: "agent:alice", Text: "x"})
		rr := call(a, "POST", "/api/module/v1/mail/send", tok, string(body))
		if rr.Code != c.status {
			t.Errorf("from %q: status = %d, want %d (%s)", c.from, rr.Code, c.status, rr.Body)
			continue
		}
		if c.status == 200 && (len(rec.letters) != 1 || rec.letters[0].From != c.want) {
			t.Errorf("from %q: letters = %+v, want from %s", c.from, rec.letters, c.want)
		}
		if c.status == 403 && len(rec.letters) != 0 {
			t.Errorf("from %q: a letter was sent", c.from)
		}
	}
}

func TestMailKeyNamespacing(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	rec := &recorder{}
	a := New(Config{Tokens: reg, Mail: rec, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermMailSend))
	for key, want := range map[string]string{
		"":              "",
		"update-9":      "plugin:scripts:update-9",
		"script-run:42": "script-run:42",
	} {
		rec.letters = nil
		body, _ := json.Marshal(modproto.MailSendRequest{To: "agent:alice", Text: "x", IdempotencyKey: key, Notice: true, Kind: "k"})
		if rr := call(a, "POST", "/api/module/v1/mail/send", tok, string(body)); rr.Code != 200 {
			t.Fatalf("key %q: %d %s", key, rr.Code, rr.Body)
		}
		got := rec.letters[0]
		if got.IdempotencyKey != want || got.NeedsReply || got.Kind != "k" {
			t.Errorf("key %q: letter = %+v, want key %q", key, got, want)
		}
	}
	long, _ := json.Marshal(modproto.MailSendRequest{To: "agent:alice", IdempotencyKey: strings.Repeat("k", 257)})
	rr := call(a, "POST", "/api/module/v1/mail/send", tok, string(long))
	if rr.Code != 400 || errCode(t, rr) != "bad_idempotency_key" {
		t.Fatalf("long key = %d %s", rr.Code, rr.Body)
	}
}

func TestMailRepeatedKeyAndInboxFull(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	m := mail.New(s, func() time.Time { return time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC) }, capDirectory{})
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Mail: m, Log: quiet()})
	id := module(modproto.PermMailSend)
	id.Name = "echo"
	tok, _ := reg.Mint(id)
	send := func(text, key string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(modproto.MailSendRequest{To: "agent:alice", Text: text, IdempotencyKey: key})
		return call(a, "POST", "/api/module/v1/mail/send", tok, string(body))
	}
	first, second := send("hello", "k1"), send("again", "k1")
	if first.Code != 200 || second.Code != 200 {
		t.Fatalf("send = %d %d", first.Code, second.Code)
	}
	var f, s2 struct {
		Result mail.MailSendResult `json:"result"`
	}
	if json.Unmarshal(first.Body.Bytes(), &f) != nil || json.Unmarshal(second.Body.Bytes(), &s2) != nil ||
		len(f.Result.Letters) != 1 || len(s2.Result.Letters) != 1 || f.Result.Letters[0].ID != s2.Result.Letters[0].ID {
		t.Fatalf("repeated key: %s / %s", first.Body, second.Body)
	}
	if rr := send("fits", ""); rr.Code != 200 {
		t.Fatalf("second letter = %d %s", rr.Code, rr.Body)
	}
	rr := send("over", "")
	if rr.Code != 409 || errCode(t, rr) != "inbox_full" {
		t.Fatalf("over the cap = %d %s", rr.Code, rr.Body)
	}
	if rr := call(a, "POST", "/api/module/v1/mail/send", tok, `{`); rr.Code != 400 || errCode(t, rr) != "bad_json" {
		t.Fatalf("bad json = %d %s", rr.Code, rr.Body)
	}
}

func TestAgents(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	views := []modproto.AgentView{{Name: "alice", Enabled: true, Group: "team", Image: "base:1"}, {Name: "bob"}}
	a := New(Config{Tokens: reg, Agents: fakeAgents{views: views}, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermAgentsRead))
	var list struct {
		Result []modproto.AgentView `json:"result"`
	}
	rr := call(a, "GET", "/api/module/v1/agents", tok, "")
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list.Result) != 2 || list.Result[0] != views[0] {
		t.Fatalf("list = %s (%v)", rr.Body, err)
	}
	var one struct {
		Result modproto.AgentView `json:"result"`
	}
	rr = call(a, "GET", "/api/module/v1/agents/alice", tok, "")
	if err := json.Unmarshal(rr.Body.Bytes(), &one); err != nil || one.Result != views[0] {
		t.Fatalf("get = %s (%v)", rr.Body, err)
	}
	if rr = call(a, "GET", "/api/module/v1/agents/ghost", tok, ""); rr.Code != 404 || errCode(t, rr) != "not_found" {
		t.Fatalf("unknown agent = %d %s", rr.Code, rr.Body)
	}
	empty := New(Config{Tokens: reg, Agents: fakeAgents{}, Log: quiet()})
	if rr = call(empty, "GET", "/api/module/v1/agents", tok, ""); !strings.Contains(rr.Body.String(), `"result":[]`) {
		t.Fatalf("empty list = %s", rr.Body)
	}
	broken := New(Config{Tokens: reg, Agents: fakeAgents{err: errors.New("db down")}, Log: quiet()})
	if rr = call(broken, "GET", "/api/module/v1/agents", tok, ""); rr.Code != http.StatusInternalServerError {
		t.Fatalf("store error = %d %s", rr.Code, rr.Body)
	}
}

func TestAgentsIncludeIncarnationAndZeroBoundary(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	reg := plugins.NewTokenRegistry(nil)
	tok, err := reg.Mint(module(modproto.PermAgentsRead))
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{Tokens: reg, Agents: NewStoreReader(as, nil), Log: quiet()})
	get := func(path string) *httptest.ResponseRecorder {
		return call(a, "GET", "/api/module/v1/agents"+path, tok, "")
	}
	if rr := get(""); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"result":[]`) {
		t.Fatalf("empty registry = %d %s", rr.Code, rr.Body)
	}
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := st.DB.QueryRow(`SELECT incarnation FROM agent_identities WHERE name='alice'`).Scan(&id); err != nil || id == "" {
		t.Fatalf("stored incarnation = %q, %v", id, err)
	}

	// Check the wire keys independently of the SDK, including an explicit zero.
	type identity struct {
		Incarnation string `json:"incarnation"`
		EventAfter  *int64 `json:"event_after"`
	}
	var one struct{ Result identity }
	rr := get("/alice")
	if err := json.Unmarshal(rr.Body.Bytes(), &one); err != nil || rr.Code != 200 ||
		one.Result.Incarnation != id || one.Result.EventAfter == nil || *one.Result.EventAfter != 0 {
		t.Errorf("get = %d %s (%v)", rr.Code, rr.Body, err)
	}
	var list struct{ Result []identity }
	rr = get("")
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || rr.Code != 200 || len(list.Result) != 1 ||
		list.Result[0].Incarnation != id || list.Result[0].EventAfter == nil || *list.Result[0].EventAfter != 0 {
		t.Errorf("list = %d %s (%v)", rr.Code, rr.Body, err)
	}

	if _, err := st.DB.Exec(`DELETE FROM agent_identities WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/alice", ""} {
		if rr := get(path); rr.Code != 500 || errCode(t, rr) != "internal" {
			t.Errorf("missing identity at agents%s = %d %s", path, rr.Code, rr.Body)
		}
	}
	if rr := get("/ghost"); rr.Code != 404 || errCode(t, rr) != "not_found" {
		t.Fatalf("missing agent = %d %s", rr.Code, rr.Body)
	}
}

func TestModuleOpenAPISnapshot(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := json.Indent(&got, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	got.WriteByte('\n')
	const snapshot = "testdata/openapi.json"
	if *updateModuleOpenAPI {
		if err := os.WriteFile(snapshot, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("%v; create it with: go test ./internal/core/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi", err)
	}
	if !bytes.Equal(want, got.Bytes()) {
		t.Fatal("the module OpenAPI document differs from " + snapshot + "; update it with: go test ./internal/core/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi")
	}
}

func TestEveryRouteHasPermission(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"POST mail/send":                           modproto.PermMailSend,
		"POST mail/close":                          modproto.PermMailClose,
		"GET mail/letters":                         modproto.PermMailRead,
		"PUT mail/addresses":                       modproto.PermMailAddresses,
		"POST mail/addresses":                      modproto.PermMailAddresses,
		"DELETE mail/addresses/{address}":          modproto.PermMailAddresses,
		"GET mail/position":                        modproto.PermMailAddresses,
		"GET agents":                               modproto.PermAgentsRead,
		"GET groups":                               modproto.PermAgentsRead,
		"GET events":                               modproto.PermEventsRead,
		"GET agents/{name}":                        modproto.PermAgentsRead,
		"GET agents/{name}/iterations":             modproto.PermAgentsRead,
		"GET agents/{name}/iterations/terminal":    modproto.PermAgentsRead,
		"PUT ai/limits":                            modproto.PermAILimits,
		"POST ai/usage/sum":                        modproto.PermAIUsage,
		"GET ai/usage/by-label":                    modproto.PermAIUsage,
		"POST modules/{module}/services/{service}": "modules.call:{module}",
		"POST iterations/images":                   "iterations.images",
		"POST images/latest":                       "images.latest",
		"POST images/export":                       "images.portable",
		"POST images/validate":                     "images.portable",
		"POST images/apply":                        "images.portable",
		"POST images/agent-build":                  "stores.callbacks",
		"POST images/auto-build":                   "stores.callbacks",
		"POST stores/removed":                      "stores.callbacks",
		"POST compose/team/snapshot":               "compose.callbacks",
		"POST compose/team/images":                 "compose.callbacks",
		"POST compose/team/create-group":           "compose.callbacks",
		"POST compose/team/run-agent":              "compose.callbacks",
		"POST compose/setup/claim":                 "compose.callbacks",
		"POST compose/setup/facts":                 "compose.callbacks",
		"POST compose/setup/tools":                 "compose.callbacks",
		"POST compose/setup/catalog":               "compose.callbacks",
		"POST compose/setup/register":              "compose.callbacks",
		"POST compose/setup/build":                 "compose.callbacks",
		"POST ai/usage/by-iteration":               "ai.usage",
		"POST iterations/focus":                    modproto.PermIterationFocus,
		"POST runtime/environment":                 "runtime.environment",
		"POST stores/workflow-source":              modproto.PermStoresWorkflowsRead,
		"POST stores/workflow-source/{id}/check":   modproto.PermStoresWorkflowsRead,
		"POST operations":                          modproto.PermOperationsWrite,
		"POST operations/{id}/log":                 modproto.PermOperationsWrite,
		"POST operations/{id}/finish":              modproto.PermOperationsWrite,
	}
	for _, rt := range routes {
		if perm, ok := want[rt.method+" "+rt.path]; ok {
			if rt.permission != perm {
				t.Errorf("route %s %s needs %q; want %q", rt.method, rt.path, rt.permission, perm)
			}
			delete(want, rt.method+" "+rt.path)
		}
	}
	for r := range want {
		t.Errorf("route %s is missing", r)
	}
	for _, rt := range routes {
		// Only the handover routes have no permission: the token's legacy
		// tables decide.
		noPermissionOK := strings.HasPrefix(rt.path, "handover/")
		if (rt.permission == "" && !noPermissionOK) || rt.handler == nil || rt.result == nil {
			t.Errorf("route %s %s is incomplete", rt.method, rt.path)
		}
	}
}

func TestModuleOpenAPIImageTransfer(t *testing.T) {
	t.Parallel()
	paths := OpenAPI()["paths"].(map[string]any)
	for _, action := range []string{"export", "validate", "apply"} {
		path, ok := paths[modproto.APIPrefix+"images/"+action].(map[string]any)
		if !ok {
			t.Errorf("missing images/%s", action)
			continue
		}
		post := path["post"].(map[string]any)
		if len(path) != 1 || post["x-permission"] != "images.portable" {
			t.Errorf("bad images/%s operation: %v", action, post)
		}
		check := func(body any, binary bool) {
			t.Helper()
			media := "application/json"
			if binary {
				media = "application/octet-stream"
			}
			content := body.(map[string]any)["content"].(map[string]any)
			entry, ok := content[media].(map[string]any)
			if !ok || len(content) != 1 {
				t.Fatalf("images/%s: expected only %s, got %v", action, media, content)
			}
			if binary {
				schema := entry["schema"].(map[string]any)
				if schema["type"] != "string" || schema["format"] != "binary" {
					t.Errorf("images/%s: unexpected schema %v", action, schema)
				}
			}
		}
		check(post["requestBody"], action != "export")
		responses := post["responses"].(map[string]any)
		check(responses["200"], action == "export")
		check(responses["default"], false)
	}
}
