package aiproxy

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
)

// fakeLimits answers Check with hit while over is set, and counts the calls.
type fakeLimits struct {
	calls []string
	hit   ailimits.Hit
	over  bool
	err   error
}

func (f *fakeLimits) Check(label, value string) (ailimits.Hit, bool, error) {
	f.calls = append(f.calls, label+"="+value)
	if f.err != nil || !f.over {
		return ailimits.Hit{}, false, f.err
	}
	return f.hit, true, nil
}

// TestLimitsRefuseARequestOfAnExhaustedTask: a request whose lease has a
// task_id under an exhausted limit of the core is answered as a spent task
// budget was: 429 with the limit's message, the usage row budget_block, the
// audit event budget_block with the limit's scope. LimitExhausted is told of
// each refusal. An untagged lease skips the step; a failed check lets the
// request through and logs one warning.
func TestLimitsRefuseARequestOfAnExhaustedTask(t *testing.T) {
	t.Parallel()
	agentsDir := t.TempDir()
	mkIter(t, agentsDir, "dev", "dev-1")
	var forwarded atomic.Int32
	var rows []AIRequest
	var audits []string
	type exhaustedCall struct {
		agent, value string
		hit          ailimits.Hit
	}
	var exhausted []exhaustedCall
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", Message: "budget exceeded: task TASK-root",
		Scope: "task:TASK-root", LimitUSD: 1, SpentUSD: 1.5}
	limits := &fakeLimits{hit: hit, over: true}
	var logs bytes.Buffer
	p := New(Config{
		Tokens: NewTokenRegistry(nil), Pricing: &Pricing{table: DefaultPricing()}, Store: newStore(t),
		Router: NewRouter(), AgentsDir: agentsDir, Log: slog.New(slog.NewTextHandler(&logs, nil)),
		Ingest: func(r AIRequest) { rows = append(rows, r) },
		Audit:  func(agent, kind, data string) { audits = append(audits, agent+" "+kind+" "+data) },
		Limits: limits,
		LimitExhausted: func(agent, value string, hit ailimits.Hit) {
			exhausted = append(exhausted, exhaustedCall{agent, value, hit})
		},
	})
	p.forward = func(ex *Exchange) error {
		forwarded.Add(1)
		ex.W.WriteHeader(http.StatusTeapot)
		return nil
	}
	send := func(attr Attribution) *httptest.ResponseRecorder {
		t.Helper()
		tok, err := p.Mint(attr)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/_tariboy/"+tok+"/v1/messages", strings.NewReader(`{"model":"claude-x"}`))
		rr := httptest.NewRecorder()
		p.ServeHTTP(rr, req)
		return rr
	}

	rr := send(Attribution{Agent: "dev", Iteration: "dev-1", TaskID: "TASK-child", EpicID: "TASK-root"})
	wantBody := `{"type":"error","error":{"type":"rate_limit_error","message":"budget exceeded: task TASK-root"}}`
	if rr.Code != http.StatusTooManyRequests || strings.TrimSpace(rr.Body.String()) != wantBody {
		t.Fatalf("refusal = %d %s; want 429 %s", rr.Code, rr.Body.String(), wantBody)
	}
	if forwarded.Load() != 0 || len(rows) != 1 || rows[0].Status != "budget_block" || rows[0].TaskID != "TASK-child" {
		t.Fatalf("forwarded=%d rows=%#v", forwarded.Load(), rows)
	}
	if len(audits) != 1 || audits[0] != `dev budget_block {"scope":"task:TASK-root"}` {
		t.Fatalf("audits = %q", audits)
	}
	if len(limits.calls) != 1 || limits.calls[0] != "task_id=TASK-child" {
		t.Fatalf("checks = %v", limits.calls)
	}
	if len(exhausted) != 1 || exhausted[0] != (exhaustedCall{"dev", "TASK-child", hit}) {
		t.Fatalf("exhausted = %+v", exhausted)
	}
	// Each refusal is told: the throttle is the listener's.
	send(Attribution{Agent: "dev", Iteration: "dev-1", TaskID: "TASK-child"})
	if len(exhausted) != 2 {
		t.Fatalf("exhausted after a second refusal = %+v", exhausted)
	}

	// A request without a task is not checked.
	if rr := send(Attribution{Agent: "dev", Iteration: "dev-1"}); rr.Code != http.StatusTeapot || len(limits.calls) != 2 {
		t.Fatalf("untagged = %d checks=%v", rr.Code, limits.calls)
	}
	// A failed check lets the request through and logs one warning.
	limits.err = errors.New("db down")
	if rr := send(Attribution{Agent: "dev", Iteration: "dev-1", TaskID: "TASK-child"}); rr.Code != http.StatusTeapot || len(exhausted) != 2 {
		t.Fatalf("failed check = %d exhausted=%+v", rr.Code, exhausted)
	}
	if n := strings.Count(logs.String(), "task budget check failed"); n != 1 {
		t.Fatalf("warnings = %d in %q; want 1", n, logs.String())
	}
	// Under the limit: served.
	limits.err, limits.over = nil, false
	if rr := send(Attribution{Agent: "dev", Iteration: "dev-1", TaskID: "TASK-child"}); rr.Code != http.StatusTeapot {
		t.Fatalf("under the limit = %d", rr.Code)
	}
}
