package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/ailimits"
	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// TestModuleAPIServesTheDaemonsAILimitsAndUsage: the module API the daemon
// builds writes the limits of the calling module into the daemon's limits
// store and reads the AI usage of the daemon's database.
func TestModuleAPIServesTheDaemonsAILimitsAndUsage(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	c := &coreParts{st: st, mail: mail.New(st, time.Now, nil), limits: ailimits.New(st)}
	pl := &pluginParts{tokens: plugins.NewTokenRegistry(nil)}
	h := newModuleAPI(c, pl, &moduleParts{}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tok, err := pl.tokens.Mint(plugins.Identity{Name: "tasks", Protocol: modproto.ProtocolV2,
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
