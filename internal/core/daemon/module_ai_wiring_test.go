package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TestModuleAPIServesTheDaemonsAILimitsAndUsage: the module API the daemon
// builds writes the limits of the calling module into the daemon's limits
// store and reads the AI usage of the daemon's database.
func TestModuleAPIServesTheDaemonsAILimitsAndUsage(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	c := &coreParts{st: st, mail: mail.New(st, time.Now, nil), limits: ailimits.New(st)}
	pl := &moduleHostParts{tokens: modulehost.NewTokenRegistry(nil)}
	h := newModuleAPI(t.Context(), c, pl, &moduleParts{}, nil, nil, nil, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tok, err := pl.tokens.Mint(modulehost.Identity{Name: "tasks", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermAILimits, modproto.PermAIUsage}})
	if err != nil {
		t.Fatal(err)
	}
	if err := aiproxy.NewStore(st, nil).Insert(aiproxy.AIRequest{ID: "r1", TS: "2026-12-01T10:00:00.000000000Z",
		Agent: "alice", Iteration: "it-1", TaskID: "T-1", CostUSD: 0.5, InputTokens: 3, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	serve := func(method, path, body string) string {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != 200 {
			t.Fatalf("%s %s = %d %s", method, path, rr.Code, rr.Body)
		}
		return rr.Body.String()
	}

	serve("PUT", "/api/module/v1/ai/limits",
		`{"limits":[{"id":"t1","label":"task_id","values":["T-1"],"limit_usd":0.5,"message":"spent","scope":"task T-1"}]}`)
	hit, found, err := c.limits.Check("task_id", "T-1")
	if err != nil || !found || hit.Module != "tasks" || hit.ID != "t1" {
		t.Fatalf("daemon limits after PUT = %+v %v %v", hit, found, err)
	}

	var byLabel struct {
		Result modproto.AIUsageByLabelResponse `json:"result"`
	}
	if err := json.Unmarshal([]byte(serve("GET", "/api/module/v1/ai/usage/by-label?label=task_id", "")), &byLabel); err != nil {
		t.Fatal(err)
	}
	want := []modproto.AIUsageRow{{Value: "T-1", Agent: "alice", Iterations: 1, Requests: 1, Tokens: 3, CostUSD: 0.5,
		FirstTS: "2026-12-01T10:00:00.000000000Z", LastTS: "2026-12-01T10:00:00.000000000Z"}}
	if len(byLabel.Result.Rows) != 1 || byLabel.Result.Rows[0] != want[0] {
		t.Fatalf("by-label = %+v; want %+v", byLabel.Result.Rows, want)
	}
	if body := serve("POST", "/api/module/v1/ai/usage/sum", `{"label":"task_id","sets":[{"id":"a","values":["T-1"]}]}`); !strings.Contains(body, `"cost_usd":0.5`) {
		t.Fatalf("sum = %s", body)
	}
}

// focusRecorder is a moduleapi.Focus that records the agent of each set.
type focusRecorder struct{ agents []string }

func (f *focusRecorder) SetIterationFocus(agent, _, _, _, _ string) (int, modproto.IterationFocusParts) {
	f.agents = append(f.agents, agent)
	return 1, modproto.IterationFocusParts{Labels: true}
}

func (f *focusRecorder) ClearIterationFocus(string, string, modproto.IterationFocusParts) modproto.IterationFocusParts {
	return modproto.IterationFocusParts{}
}

// TestModuleAPIServesTheIterationFocusOfTheManager: the module API the daemon
// builds answers POST iterations/focus with the focus it is given (the loop
// manager in the daemon).
func TestModuleAPIServesTheIterationFocusOfTheManager(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	c := &coreParts{st: st, mail: mail.New(st, time.Now, nil), limits: ailimits.New(st)}
	pl := &moduleHostParts{tokens: modulehost.NewTokenRegistry(nil)}
	focus := &focusRecorder{}
	h := newModuleAPI(t.Context(), c, pl, &moduleParts{}, nil, nil, focus, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tok, err := pl.tokens.Mint(modulehost.Identity{Name: "tasks", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermIterationFocus}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/module/v1/iterations/focus",
		strings.NewReader(`{"agent":"alice","iteration":"alice-1","labels":{"task_id":"DEV-2"}}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"leases":1`) || len(focus.agents) != 1 || focus.agents[0] != "alice" {
		t.Fatalf("iterations/focus = %d %s; focus calls %v", rr.Code, rr.Body, focus.agents)
	}
}
