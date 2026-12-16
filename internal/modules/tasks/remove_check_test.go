package tasksmodule

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
	checked, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	if !checked.HasHook(modproto.HookAgentRemoveCheck) {
		t.Fatalf("manifest hooks = %v", checked.Hooks)
	}
	// Neither checker: no hooks at all.
	if hooks := New(Config{Version: "0.200.0"}).FullManifest().Hooks; len(hooks) != 0 {
		t.Fatalf("hooks without a checker = %v; want none", hooks)
	}
}

func TestRemoveCheckDuringPoolReferenceRepair(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	h.populate()
	blocked, release := make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	trace := &referenceTrace{h: h, beforePatch: func(modproto.AgentReferencePatch) {
		if attempts.Add(1) == 2 {
			close(blocked)
			<-release
		}
	}}
	svc := h.privateService(h.poolClient(trace.wrap))
	check := (&RemovalChecker{Pools: svc}).Check
	req := modproto.AgentRemoveCheckRequest{Agent: "worker", Mode: "remove"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- svc.ReconcilePoolReferences(ctx) }()
	select {
	case <-blocked:
	case err := <-done:
		t.Fatalf("repair never reached the barrier: %v", err)
	}
	wait, cancelWait := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelWait()
	if _, err := check(wait, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("membership check did not wait for reconciliation: %v", err)
	}
	cancel()
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted repair: %v", err)
	}
	timeout, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	resp, err := check(timeout, req)
	if err != nil || resp.Allow || resp.Message != "agent worker is a member of agent pool devs in queue FIX; remove it from the pool in the queue settings, then delete the agent" {
		t.Fatalf("membership check with repair pending: %+v, %v", resp, err)
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if trace.projections != 2 || trace.reads != 2 || attempts.Load() != 2 {
		t.Fatal("removal hook attempted repair")
	}
}
