package tasksmodule

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
)

type fakePools struct {
	memberships []tasks.PoolMembership
	err         error
}

func (f fakePools) PoolMemberships(context.Context, string) ([]tasks.PoolMembership, error) {
	return f.memberships, f.err
}

// Without memberships the checker allows; with them it refuses with the
// exact message the core's pool check produced.
func TestRemoveCheckAllowsAndRefusesWithPoolMessage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	allow := (&RemovalChecker{Pools: fakePools{}}).Check
	resp, err := allow(ctx, modproto.AgentRemoveCheckRequest{Agent: "dev", Mode: "remove"})
	if err != nil || !resp.Allow || resp.Message != "" {
		t.Fatalf("no memberships = %+v, %v; want allow", resp, err)
	}

	refuse := (&RemovalChecker{Pools: fakePools{memberships: []tasks.PoolMembership{
		{Queue: "DAO", Pool: "developers"}, {Queue: "DEV", Pool: "reviewers"},
	}}}).Check
	resp, err = refuse(ctx, modproto.AgentRemoveCheckRequest{Agent: "dev", Mode: "purge"})
	want := "agent dev is a member of agent pool developers in queue DAO, agent pool reviewers in queue DEV; remove it from the pool in the queue settings, then delete the agent"
	if err != nil || resp.Allow || resp.Message != want {
		t.Fatalf("memberships = %+v, %v; want refusal %q", resp, err, want)
	}

	broken := (&RemovalChecker{Pools: fakePools{err: errors.New("db gone")}}).Check
	if _, err := broken(ctx, modproto.AgentRemoveCheckRequest{Agent: "dev", Mode: "remove"}); err == nil {
		t.Fatal("a pool read error answered nil error, want the error")
	}
}

// A checker without a pool source answers an error, never a panic: the
// host maps a hook error to 503 module_unavailable like any other provider
// failure, so removal stays fail-closed.
func TestRemoveCheckWithoutPoolsReturnsError(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]func(context.Context, modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error){
		"nil pools":   (&RemovalChecker{}).Check,
		"nil checker": (*RemovalChecker)(nil).Check,
	} {
		if _, err := check(context.Background(), modproto.AgentRemoveCheckRequest{Agent: "dev", Mode: "remove"}); err == nil {
			t.Fatalf("%s: err = nil; want an error, not a panic or an allow", name)
		}
	}
}

// The hook is composed independently of Prepare: a module with only a
// RemovalChecker declares and serves agent.remove.check, a module with
// neither declares no hook.
func TestRemoveCheckHookWithoutPreparer(t *testing.T) {
	t.Parallel()
	checker := &RemovalChecker{Pools: fakePools{}}
	m := New(Config{Version: "0.200.0", RemoveCheck: checker})
	if want := []string{modproto.HookAgentRemoveCheck}; !slices.Equal(m.FullManifest().Hooks, want) {
		t.Fatalf("hooks = %v, want %v", m.FullManifest().Hooks, want)
	}
	code, out := hookCall(t, m.Handler(), modproto.HookAgentRemoveCheck,
		modproto.AgentRemoveCheckRequest{Agent: "dev", Mode: "remove"})
	result, _ := out["result"].(map[string]any)
	if code != http.StatusOK || result["allow"] != true {
		t.Fatalf("agent.remove.check = %d %v; want allow", code, out)
	}
	checked, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	if !checked.HasHook(modproto.HookAgentRemoveCheck) {
		t.Fatalf("manifest hooks = %v", checked.Hooks)
	}
	// Neither checker: no hooks at all.
	if hooks := Manifest("0.200.0").Hooks; len(hooks) != 0 {
		t.Fatalf("hooks without a checker = %v; want none", hooks)
	}
}
