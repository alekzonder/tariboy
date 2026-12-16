package compose

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLifecycleAllMembers(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team"}
	fc.agents["writer"] = map[string]any{"name": "writer", "state": "running", "group": "research-team"}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Lifecycle(f, "stop", nil); err != nil {
		t.Fatal(err)
	}
	if countCalls(fc, "POST /api/agents/scout/stop") != 1 || countCalls(fc, "POST /api/agents/writer/stop") != 1 {
		t.Fatalf("stop not applied to all members: %v", fc.calls)
	}
}

func TestLifecycleNamedMember(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team"}
	fc.agents["writer"] = map[string]any{"name": "writer", "state": "running", "group": "research-team"}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Lifecycle(f, "kill", []string{"scout"}); err != nil {
		t.Fatal(err)
	}
	if countCalls(fc, "POST /api/agents/scout/kill") != 1 || countCalls(fc, "POST /api/agents/writer/kill") != 0 {
		t.Fatalf("kill scoping wrong: %v", fc.calls)
	}
	// An agent not in the file is rejected.
	if err := r.Lifecycle(f, "kill", []string{"ghost"}); err == nil {
		t.Fatal("kill of an unknown member should error")
	}
}

func TestPsAndStatusRun(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team"}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Ps(f); err != nil {
		t.Fatalf("ps: %v", err)
	}
	if err := r.Status(f); err != nil {
		t.Fatalf("status: %v", err)
	}
	// writer is desired-but-missing → status must still succeed and note it.
	if countCalls(fc, "GET /api/agents") < 2 {
		t.Fatalf("ps/status should each read live agents: %v", fc.calls)
	}
}

// TestStatusReportsFieldDriftWithConvergedGroupAndBudget pins the status drift
// model: group membership/lead and budgets are shown as OK when they already
// match, and an agent's image drift is reported (up converges it as the
// pending image).
func TestStatusReportsFieldDriftWithConvergedGroupAndBudget(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team", "image": "analyst:old", "harness": "claude"}
	fc.agents["writer"] = map[string]any{"name": "writer", "state": "running", "group": "research-team", "image": "analyst:latest", "harness": "claude"}
	fc.groups["research-team"] = map[string]any{"name": "research-team", "lead": "scout"}
	fc.budgets["group:research-team"] = map[string]any{"scope": "group:research-team", "limit_usd": 50.0, "period_s": 86400, "mode": "block"}
	fc.budgets["agent:scout"] = map[string]any{"scope": "agent:scout", "limit_usd": 10.0, "period_s": 86400, "mode": "warn"}
	var buf bytes.Buffer
	r := NewRunner(fc, "", &buf)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Status(f); err != nil {
		t.Fatalf("status: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "image drift") || !strings.Contains(out, "have=analyst:old want=analyst:latest") {
		t.Fatalf("expected scout image drift reported:\n%s", out)
	}
	if !strings.Contains(out, "ok (lead=scout)") {
		t.Fatalf("expected group research-team to show converged:\n%s", out)
	}
	if strings.Count(out, "budget") < 2 || strings.Contains(out, "budget group:research-team") == false {
		t.Fatalf("expected both budgets reported as converged:\n%s", out)
	}
	if !strings.Contains(out, "drift: 1") {
		t.Fatalf("expected exactly 1 drifted item (the image), got:\n%s", out)
	}
}

// harnessYAML declares scout with a harness the live agent will not match, so
// TestStatusReportsHarnessDrift can assert `compose status` calls it out as
// drift rather than falsely claiming convergence.
const harnessYAML = `
version: 1
agents:
  scout:
    image: analyst:latest
    harness:
      type: claude
`

// TestStatusReportsHarnessDrift pins that a file declaring harness: claude
// against a live agent running codex is DRIFT, not ok — a drift/audit tool
// must not falsely claim convergence on a field it has the data to check.
func TestStatusReportsHarnessDrift(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{
		"name": "scout", "state": "running", "image": "analyst:latest", "harness": "codex",
	}
	var buf bytes.Buffer
	r := NewRunner(fc, "", &buf)
	f, err := Parse([]byte(harnessYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Status(f); err != nil {
		t.Fatalf("status: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "harness drift: have=codex want=claude") {
		t.Fatalf("expected harness drift reported, got:\n%s", out)
	}
	if strings.Contains(out, "agent scout           ok") {
		t.Fatalf("harness drift must not be reported as ok:\n%s", out)
	}
	if !strings.Contains(out, "drift: 1") {
		t.Fatalf("expected exactly 1 drifted item (the harness), got:\n%s", out)
	}
}

// TestStatusChecksModelAndCapabilities pins that Status compares model, effort
// and capabilities and no longer ends with a disclaimer that it does not.
func TestStatusChecksModelAndCapabilities(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team", "image": "analyst:latest",
		"harness": "claude", "env": map[string]any{"REGION": "eu"}, "model": "old", "effort": "high", "capabilities": []string{"other"}}
	var buf bytes.Buffer
	r := NewRunner(fc, "", &buf)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Status(f); err != nil {
		t.Fatalf("status: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"model drift: have=old want=claude-opus-4-8", "capabilities drift: have=[other] want=[chat]"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "effort drift") || strings.Contains(out, "not checked") {
		t.Fatalf("status:\n%s", out)
	}
}

// TestLifecycleStopSkipsAbsent pins that stop and kill treat an absent member
// as already stopped: no call is sent for it and the present member is still
// stopped.
func TestLifecycleStopSkipsAbsent(t *testing.T) {
	for _, verb := range []string{"stop", "kill"} {
		fc := newFake()
		fc.agents["writer"] = map[string]any{"name": "writer", "state": "running", "group": "research-team"}
		fc.fail = map[string]error{"POST /api/agents/scout/" + verb: errors.New(verb + "_failed: not found")}
		var buf bytes.Buffer
		r := NewRunner(fc, "", &buf)
		f, _ := Parse([]byte(goodYAML))
		if err := r.Lifecycle(f, verb, nil); err != nil {
			t.Fatalf("%s with an absent member: %v", verb, err)
		}
		if countCalls(fc, "POST /api/agents/scout/"+verb) != 0 || countCalls(fc, "POST /api/agents/writer/"+verb) != 1 {
			t.Fatalf("%s scoping wrong: %v", verb, fc.calls)
		}
		if !strings.Contains(buf.String(), verb+" scout: absent, skipping") {
			t.Fatalf("expected a skip line for scout, got:\n%s", buf.String())
		}
	}
}

func TestLifecycleStartAbsentFails(t *testing.T) {
	fc := newFake()
	fc.fail = map[string]error{"POST /api/agents/scout/start": errors.New("start_failed: not found")}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Lifecycle(f, "start", []string{"scout"}); err == nil {
		t.Fatal("start of an absent member must fail")
	}
}

func TestLifecycleStopStillFailsOnOtherErrors(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team"}
	fc.fail = map[string]error{"POST /api/agents/scout/stop": errors.New("stop_failed: busy")}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	if err := r.Lifecycle(f, "stop", []string{"scout"}); err == nil {
		t.Fatal("stop must fail on a present member error")
	}
}
