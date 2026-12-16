package commands

import (
	"context"
	"maps"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func seedAgent(t *testing.T) (*dispatch.Ctx, *agent.Store) {
	t.Helper()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "a1", OnTimeout: "restart", OnError: "restart"})
	return c, as
}

func TestAgentModelSet(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	res, err := registry.Call(c, context.Background(), agentModel(), registry.Params{"name": "a1", "value": "opus"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentModelResult).Model != "opus" {
		t.Fatalf("echo: %v", res)
	}
	a, _ := getAgent(c, "a1")
	if a.Model != "opus" {
		t.Fatalf("model=%q", a.Model)
	}
}

func TestAgentModelReadOnlyWhenNoValue(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	// seed a value, then read with no value
	if _, err := registry.Call(c, context.Background(), agentModel(), registry.Params{"name": "a1", "value": "sonnet"}); err != nil {
		t.Fatal(err)
	}
	res, err := registry.Call(c, context.Background(), agentModel(), registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentModelResult).Model != "sonnet" {
		t.Fatalf("read = %v", res)
	}
}

func TestAgentEffortSet(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	if _, err := registry.Call(c, context.Background(), agentEffort(), registry.Params{"name": "a1", "value": "high"}); err != nil {
		t.Fatal(err)
	}
	a, _ := getAgent(c, "a1")
	if a.Effort != "high" {
		t.Fatalf("effort=%q", a.Effort)
	}
}

func TestAgentInteractiveSet(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	if _, err := registry.Call(c, context.Background(), agentInteractive(), registry.Params{"name": "a1", "value": true}); err != nil {
		t.Fatal(err)
	}
	a, _ := getAgent(c, "a1")
	if !a.Interactive {
		t.Fatalf("interactive=%v", a.Interactive)
	}
}

func TestAgentInteractiveRejectsNonBool(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	if _, err := registry.Call(c, context.Background(), agentInteractive(), registry.Params{"name": "a1", "value": "yes"}); err == nil {
		t.Fatal("string value should be rejected")
	}
}

func TestAgentEnvReadsAndReplaces(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	res, err := registry.Call(c, context.Background(), agentEnv(), registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(AgentEnvResult); got.Name != "a1" || got.Env == nil || len(got.Env) != 0 {
		t.Fatalf("read = %#v, want an empty env", got)
	}
	want := map[string]string{"A": "1", "B": "x=y"}
	for _, value := range []any{map[string]any{"A": "1", "B": "x=y"}, "A=1,B=x=y"} {
		if _, err := registry.Call(c, context.Background(), agentEnv(), registry.Params{"name": "a1", "value": map[string]any{"OLD": "gone"}}); err != nil {
			t.Fatal(err)
		}
		res, err := registry.Call(c, context.Background(), agentEnv(), registry.Params{"name": "a1", "value": value})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := getAgent(c, "a1")
		if !maps.Equal(a.Env, want) || !maps.Equal(res.(AgentEnvResult).Env, want) {
			t.Fatalf("value %#v: stored %v, echoed %v, want %v", value, a.Env, res.(AgentEnvResult).Env, want)
		}
	}
}

func TestAgentEnvRejectsBadValueAndUnknownAgent(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	_, err := registry.Call(c, context.Background(), agentEnv(), registry.Params{"name": "a1", "value": map[string]any{"A": 1}})
	if ue, ok := err.(api.UserError); !ok || ue.Code != "bad_env" {
		t.Fatalf("want bad_env UserError, got %#v", err)
	}
	if _, err := registry.Call(c, context.Background(), agentEnv(), registry.Params{"name": "nope"}); err == nil {
		t.Fatal("unknown agent should fail")
	}
}

func TestAgentHarnessSet(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	res, err := registry.Call(c, context.Background(), agentHarness(), registry.Params{"name": "a1", "value": "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentHarnessResult).Harness != "codex" {
		t.Fatalf("echo: %v", res)
	}
	a, _ := getAgent(c, "a1")
	if a.HarnessType != "codex" {
		t.Fatalf("harness=%q", a.HarnessType)
	}
}

func TestAgentHarnessRejectsInvalidAndDoesNotPersist(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	// seed a valid value first
	if _, err := registry.Call(c, context.Background(), agentHarness(), registry.Params{"name": "a1", "value": "claude"}); err != nil {
		t.Fatal(err)
	}
	_, err := registry.Call(c, context.Background(), agentHarness(), registry.Params{"name": "a1", "value": "bogus"})
	if err == nil {
		t.Fatal("invalid harness should be rejected")
	}
	if ue, ok := err.(api.UserError); !ok || ue.Code != "bad_value" {
		t.Fatalf("want bad_value UserError, got %#v", err)
	}
	if a, _ := getAgent(c, "a1"); a.HarnessType != "claude" {
		t.Fatalf("harness changed on invalid set: %q", a.HarnessType)
	}
}

func TestAgentHarnessReadOnlyWhenNoValue(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	if _, err := registry.Call(c, context.Background(), agentHarness(), registry.Params{"name": "a1", "value": "opencode"}); err != nil {
		t.Fatal(err)
	}
	res, err := registry.Call(c, context.Background(), agentHarness(), registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentHarnessResult).Harness != "opencode" {
		t.Fatalf("read = %v", res)
	}
}

// TestConfigCommandsRegistered locks in that the setters are wired into the
// daemon registry with the expected HTTP routes (so they are actually served).
func TestConfigCommandsRegistered(t *testing.T) {
	t.Parallel()
	r := BuildRegistry()
	want := map[string]string{
		"agent.model":              "POST /api/agents/{name}/model",
		"agent.effort":             "POST /api/agents/{name}/effort",
		"agent.interactive":        "POST /api/agents/{name}/interactive",
		"agent.env":                "POST /api/agents/{name}/env",
		"agent.capabilities":       "POST /api/agents/{name}/capabilities",
		"agent.harness":            "POST /api/agents/{name}/harness",
		"agent.messages.batch":     "POST /api/agents/{name}/messages/batch",
		"agent.messages.max-queue": "POST /api/agents/{name}/messages/max-queue",
	}
	for path, route := range want {
		cmd, ok := r.Get(path)
		if !ok {
			t.Fatalf("command %s not registered", path)
		}
		if cmd.HTTP == nil || cmd.HTTP.Method+" "+cmd.HTTP.Path != route {
			t.Fatalf("%s route = %v, want %q", path, cmd.HTTP, route)
		}
	}
}

func TestAgentMessageSettingsValidateAndPersist(t *testing.T) {
	t.Parallel()
	c, agents := seedAgent(t)
	for path, field := range map[string]string{
		"agent.messages.batch":     "messages_batch",
		"agent.messages.max-queue": "messages_max_queue",
	} {
		res, err := h(t, path)(c, registry.Params{"name": "a1", "value": float64(23)})
		got := -1
		switch v := res.(type) {
		case AgentMessagesBatch:
			if field == "messages_batch" {
				got = v.MessagesBatch
			}
		case AgentMessagesMaxQueue:
			if field == "messages_max_queue" {
				got = v.MessagesMaxQueue
			}
		}
		if err != nil || got != 23 {
			t.Fatalf("%s result=%#v err=%v", path, res, err)
		}
		if _, err := h(t, path)(c, registry.Params{"name": "a1", "value": float64(0)}); err == nil {
			t.Fatalf("%s accepted zero", path)
		}
	}
	a, err := agents.Get("a1")
	if err != nil || a.MessagesBatch != 23 || a.MessagesMaxQueue != 23 {
		t.Fatalf("stored message settings = %#v err=%v", a, err)
	}
}

func TestAgentCwdSetReadClear(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	dir := t.TempDir()
	// set
	res, err := registry.Call(c, context.Background(), agentCwd(), registry.Params{"name": "a1", "value": dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentCwdResult).Cwd != dir {
		t.Fatalf("echo: %v", res)
	}
	if a, _ := getAgent(c, "a1"); a.Cwd != dir {
		t.Fatalf("cwd not persisted: %q", a.Cwd)
	}
	// read (no value) returns current
	res, err = registry.Call(c, context.Background(), agentCwd(), registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentCwdResult).Cwd != dir {
		t.Fatalf("read = %v", res)
	}
	// relative -> bad_cwd error, value unchanged
	if _, err := registry.Call(c, context.Background(), agentCwd(), registry.Params{"name": "a1", "value": "rel/path"}); err == nil {
		t.Fatal("want error for relative cwd")
	}
	if a, _ := getAgent(c, "a1"); a.Cwd != dir {
		t.Fatalf("cwd changed on invalid set: %q", a.Cwd)
	}
	// clear (empty value)
	if _, err := registry.Call(c, context.Background(), agentCwd(), registry.Params{"name": "a1", "value": ""}); err != nil {
		t.Fatal(err)
	}
	if a, _ := getAgent(c, "a1"); a.Cwd != "" {
		t.Fatalf("cwd not cleared: %q", a.Cwd)
	}
}
