package moduleapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func newAgentFieldAPI(t *testing.T) (*API, *agent.Store, map[string]string) {
	t.Helper()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	tokens := plugins.NewTokenRegistry(nil)
	ids := map[string]plugins.Identity{
		"full": {
			Name: "tasks", Protocol: modproto.ProtocolV2,
			Permissions: []string{modproto.PermAgentsFields},
			AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey},
		},
		"read_only": {
			Name: "reader", Protocol: modproto.ProtocolV2,
			Permissions: []string{modproto.PermAgentsRead},
			AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey},
		},
		"undeclared": {
			Name: "other", Protocol: modproto.ProtocolV2,
			Permissions: []string{modproto.PermAgentsFields},
		},
	}
	tokensByName := make(map[string]string, len(ids))
	for name, id := range ids {
		tok, err := tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		tokensByName[name] = tok
	}
	a := New(Config{
		Tokens: tokens,
		Agents: NewStoreReader(as, groups.NewStore(st, time.Now)),
		Fields: as,
		Log:    quiet(),
	})
	return a, as, tokensByName
}

func agentFieldBody(t *testing.T, req modproto.AgentFieldProjectionRequest) string {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func projectField(a *API, token, name, field string, body string) *httptest.ResponseRecorder {
	return call(a, http.MethodPut, "/api/module/v1/agents/"+url.PathEscape(name)+"/fields/"+url.PathEscape(field), token, body)
}

func TestAgentFieldProjectionRequiresPermissionAndDeclaredField(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	alice, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	body := agentFieldBody(t, modproto.AgentFieldProjectionRequest{Incarnation: alice.ModuleView().Incarnation})
	for _, tc := range []struct {
		name, token, field string
		status             int
		code               string
	}{
		{name: "agents read only", token: tokens["read_only"], field: modproto.AgentFieldCurrentGoalTaskKey, status: http.StatusForbidden, code: "forbidden"},
		{name: "field not declared", token: tokens["undeclared"], field: modproto.AgentFieldCurrentGoalTaskKey, status: http.StatusForbidden, code: "forbidden"},
		{name: "unknown field", token: tokens["full"], field: "goal_enabled", status: http.StatusNotFound, code: "not_found"},
		{name: "hostile field", token: tokens["full"], field: "current_goal_task_key=?, goal_enabled=0", status: http.StatusNotFound, code: "not_found"},
		{name: "missing agent", token: tokens["full"], field: modproto.AgentFieldCurrentGoalTaskKey, status: http.StatusNotFound, code: "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentName := "alice"
			if tc.name == "missing agent" {
				agentName = "ghost"
			}
			rr := projectField(a, tc.token, agentName, tc.field, body)
			if rr.Code != tc.status || errCode(t, rr) != tc.code {
				t.Fatalf("PUT = %d %s; want %d %s", rr.Code, rr.Body, tc.status, tc.code)
			}
			if agentName == "alice" {
				rr = projectField(a, tc.token, agentName, tc.field, `{"incarnation":null}`)
				if rr.Code != tc.status || errCode(t, rr) != tc.code {
					t.Fatalf("incarnation validation took precedence: %d %s", rr.Code, rr.Body)
				}
			}
		})
	}
	got, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	if !got.GoalEnabled || got.CurrentGoalTaskKey != "" || got.LastGoalDeliveryAt != "" {
		t.Fatalf("refused or hostile request changed agent: %+v", got)
	}
}

func TestAgentFieldProjectionRevisionValidationAndPairRoundTrip(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	const (
		firstDelivery  = "2026-12-11T10:00:00.123456789Z"
		secondDelivery = "2026-12-11T11:00:00.987654321Z"
	)
	initial := modproto.AgentFieldProjectionRequest{
		Value: "TASK-old", LastDeliveryAt: firstDelivery, GoalConfigRevision: 0,
	}
	rr := projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, initial))
	if rr.Code != http.StatusOK {
		t.Fatalf("initial projection = %d %s", rr.Code, rr.Body)
	}
	var out struct {
		Result modproto.AgentView `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Result.CurrentGoalTaskKey != "TASK-old" || out.Result.LastGoalDeliveryAt != firstDelivery || out.Result.GoalConfigRevision != 0 {
		t.Fatalf("initial response = %+v", out.Result)
	}

	initial.Incarnation = out.Result.Incarnation
	badTime := initial
	badTime.LastDeliveryAt = "2026-12-11T10:00:00Z"
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, badTime))
	if rr.Code != http.StatusBadRequest || errCode(t, rr) != "bad_request" {
		t.Fatalf("malformed delivery time = %d %s; want 400 bad_request", rr.Code, rr.Body)
	}
	stale := initial
	stale.GoalConfigRevision = 1
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, stale))
	if rr.Code != http.StatusConflict || errCode(t, rr) != "projection_conflict" {
		t.Fatalf("stale revision = %d %s; want 409 projection_conflict", rr.Code, rr.Body)
	}

	current, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	current.GoalEnabled = false
	if err := as.Update(current); err != nil {
		t.Fatal(err)
	}
	disabled := initial
	disabled.GoalConfigRevision = 1
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, disabled))
	if rr.Code != http.StatusConflict || errCode(t, rr) != "goal_disabled" {
		t.Fatalf("non-empty value while disabled = %d %s; want 409 goal_disabled", rr.Code, rr.Body)
	}
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, initial))
	if rr.Code != http.StatusConflict || errCode(t, rr) != "projection_conflict" {
		t.Fatalf("old revision after disable = %d %s; want 409 projection_conflict", rr.Code, rr.Body)
	}

	clear := modproto.AgentFieldProjectionRequest{
		Value: "", LastDeliveryAt: secondDelivery, GoalConfigRevision: 1, Incarnation: disabled.Incarnation,
	}
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, clear))
	if rr.Code != http.StatusOK {
		t.Fatalf("current empty clear = %d %s", rr.Code, rr.Body)
	}
	current, err = as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	if current.CurrentGoalTaskKey != "" || current.LastGoalDeliveryAt != secondDelivery || current.GoalConfigRevision != 1 {
		t.Fatalf("stored empty clear = %+v", current)
	}

	current.GoalEnabled = true
	if err := as.Update(current); err != nil {
		t.Fatal(err)
	}
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, initial))
	if rr.Code != http.StatusConflict || errCode(t, rr) != "projection_conflict" {
		t.Fatalf("old revision after re-enable = %d %s; want 409 projection_conflict", rr.Code, rr.Body)
	}
	latest := modproto.AgentFieldProjectionRequest{
		Value: "TASK-new", LastDeliveryAt: firstDelivery, GoalConfigRevision: 2,
	}
	rr = projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, agentFieldBody(t, latest))
	if rr.Code != http.StatusOK {
		t.Fatalf("current pair projection = %d %s", rr.Code, rr.Body)
	}
	current, err = as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	if current.CurrentGoalTaskKey != "TASK-new" || current.LastGoalDeliveryAt != firstDelivery || current.GoalConfigRevision != 2 {
		t.Fatalf("round-trip projection = %+v", current)
	}
	view, err := as.ModuleAgent("alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := view.ModuleView(); got.CurrentGoalTaskKey != "TASK-new" || got.LastGoalDeliveryAt != firstDelivery || got.GoalConfigRevision != 2 {
		t.Fatalf("module view after projection = %+v", got)
	}
}

func TestAgentFieldProjectionRejectsMalformedJSON(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`[]`, `""`, `1`, `false`,
		"", "{", `{}{"incarnation":null}`, `{"value":7}`, `{"last_delivery_at":7}`,
		`{"goal_config_revision":""}`, `{"incarnation":1}`,
	} {
		rr := projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, body)
		if rr.Code != http.StatusBadRequest || errCode(t, rr) != "bad_json" || !strings.Contains(rr.Body.String(), "request body is not valid JSON") {
			t.Errorf("malformed JSON %q = %d %s", body, rr.Code, rr.Body)
		}
	}
	rr := projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, strings.Repeat(" ", maxBodyBytes)+"{}")
	if rr.Code != http.StatusRequestEntityTooLarge || errCode(t, rr) != "too_large" {
		t.Fatalf("oversized = %d %s", rr.Code, rr.Body)
	}
}

func TestAgentFieldProjectionValidatesIncarnation(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	const (
		field = modproto.AgentFieldCurrentGoalTaskKey
		start = `{"value":"TASK-bad","last_delivery_at":"","goal_config_revision":0,`
	)
	cur, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	id := `"` + cur.ModuleView().Incarnation + `"`
	for _, tc := range []struct {
		name, suffix string
	}{
		{"null", `"incarnation":null}`},
		{"empty", `"incarnation":""}`},
		{"space", `"incarnation":" "}`},
		{"short", `"incarnation":"abcd"}`},
		{"uppercase", `"incarnation":"ABCDEF0123456789ABCDEF0123456789"}`},
		{"wrong case", `"Incarnation":` + id + `}`},
		{"duplicate", `"incarnation":` + id + `,"incarnation":` + id + `}`},
		{"alias", `"INCARNATION":null,"incarnation":` + id + `}`},
		{"escaped duplicate", `"incarnation":null,"incarnati\u006fn":` + id + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := projectField(a, tokens["full"], "alice", field, start+tc.suffix)
			if rr.Code != http.StatusBadRequest || errCode(t, rr) != "bad_request" {
				t.Errorf("PUT = %d %s, want 400 bad_request", rr.Code, rr.Body)
			}
		})
	}
	got, err := as.Get("alice")
	if err != nil || got.ModuleView() != cur.ModuleView() {
		t.Fatalf("invalid requests changed agent: %+v, %v", got.ModuleView(), err)
	}
}

func TestAgentFieldProjectionStaleIncarnationPrecedence(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	first, err := as.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.Delete("alice"); err != nil {
		t.Fatal(err)
	}
	body := agentFieldBody(t, modproto.AgentFieldProjectionRequest{
		Incarnation: first.ModuleView().Incarnation, GoalConfigRevision: first.GoalConfigRevision, Value: "TASK-old",
	})
	put := func(status int, code string) {
		t.Helper()
		rr := projectField(a, tokens["full"], "alice", modproto.AgentFieldCurrentGoalTaskKey, body)
		if rr.Code != status || errCode(t, rr) != code {
			t.Errorf("PUT = %d %s, want %d %s", rr.Code, rr.Body, status, code)
		}
	}
	put(http.StatusNotFound, "not_found")
	if err := as.Create(agent.Agent{Name: "alice", GoalEnabled: false, GoalWaitCustomerTimeoutS: 300}); err != nil {
		t.Fatal(err)
	}
	put(http.StatusConflict, "projection_conflict")
}

func TestAgentFieldProjectionIncarnationRequiresCompletePairAndRevision(t *testing.T) {
	t.Parallel()
	a, as, tokens := newAgentFieldAPI(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	const field = modproto.AgentFieldCurrentGoalTaskKey
	before, err := as.ProjectAgentField("alice", field, modproto.AgentFieldProjectionRequest{
		Value: "TASK-current", LastDeliveryAt: "2026-12-11T11:00:00.987654321Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	start := `{"incarnation":"` + before.Incarnation + `",`
	for _, rest := range []string{
		`"last_delivery_at":"","goal_config_revision":0}`,
		`"value":"","goal_config_revision":0}`,
		`"value":"","last_delivery_at":""}`,
	} {
		rr := projectField(a, tokens["full"], "alice", field, start+rest)
		if rr.Code != http.StatusBadRequest || errCode(t, rr) != "bad_request" {
			t.Errorf("incomplete projection %s = %d %s", rest, rr.Code, rr.Body)
		}
	}
	got, err := as.Get("alice")
	if err != nil || got.ModuleView() != before {
		t.Fatalf("incomplete projection changed agent: %+v, %v", got.ModuleView(), err)
	}
}

func TestAgentFieldEmbeddedWriterRequiresIncarnation(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	reg := plugins.NewTokenRegistry(nil)
	host := plugins.NewHost(plugins.HostConfig{
		Tokens: reg, Store: plugins.NewStore(st, time.Now),
		PluginsDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t),
	})
	t.Cleanup(host.StopAll)
	const field = modproto.AgentFieldCurrentGoalTaskKey
	env, err := host.AddEmbedded(plugins.Manifest{
		Name: "writer", Version: "1", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermAgentsFields}, AgentFields: []string{field},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(env.Name) })
	id, ok := reg.Resolve(env.Token)
	if !ok {
		t.Fatal("embedded token does not resolve")
	}
	process, err := reg.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{Tokens: reg, Fields: as, Log: quiet()})
	legacy := agentFieldBody(t, modproto.AgentFieldProjectionRequest{Value: "TASK-old"})
	rr := projectField(a, env.Token, "alice", field, legacy)
	if rr.Code != 400 || errCode(t, rr) != "bad_request" {
		t.Errorf("embedded omission = %d %s, want 400 bad_request", rr.Code, rr.Body)
	}
	cur, err := as.Get("alice")
	if err != nil || cur.CurrentGoalTaskKey != "" {
		t.Fatalf("embedded omission wrote %q, err=%v", cur.CurrentGoalTaskKey, err)
	}
	guarded := agentFieldBody(t, modproto.AgentFieldProjectionRequest{Value: "TASK-current", Incarnation: cur.ModuleView().Incarnation})
	if rr := projectField(a, env.Token, "alice", field, guarded); rr.Code != 200 {
		t.Fatalf("guarded = %d %s", rr.Code, rr.Body)
	}
	host.StopEmbedded(env.Name)
	if rr := projectField(a, env.Token, "alice", field, guarded); rr.Code != 401 || errCode(t, rr) != "unauthorized" {
		t.Fatalf("revoked = %d %s", rr.Code, rr.Body)
	}
	if rr := projectField(a, process, "alice", field, legacy); rr.Code != 200 {
		t.Fatalf("process with identical manifest = %d %s", rr.Code, rr.Body)
	}
}
