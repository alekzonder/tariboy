package plugins

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// removeCheckModule is an embedded manifest declaring agent.remove.check.
func removeCheckModule(name string) Manifest {
	return Manifest{Name: name, Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2,
		Hooks: []string{modproto.HookAgentRemoveCheck}}
}

// serveRemoveCheckModule registers name as embedded, serves its hook with
// modkit.Serve and marks it running. answer records the call under name and
// returns resp.
func serveRemoveCheckModule(t *testing.T, h *Host, name string, calls *[]string, mu *sync.Mutex,
	resp modproto.AgentRemoveCheckResponse) {
	t.Helper()
	env, err := h.AddEmbedded(removeCheckModule(name))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan struct{})
	served := make(chan error, 1)
	m := &modkit.Module{Name: env.Name, Version: "1.0.0", Hooks: map[string]modkit.HookFunc{
		modproto.HookAgentRemoveCheck: modkit.AgentRemoveCheckHook(
			func(_ context.Context, req modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
				if req.Agent != "dev" || req.Mode != "remove" {
					t.Errorf("hook got %+v, want dev/remove", req)
				}
				mu.Lock()
				*calls = append(*calls, name)
				mu.Unlock()
				return resp, nil
			}),
	}}
	go func() {
		served <- modkit.Serve(ctx, m, nil, modkit.ServeConfig{Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token, OnListening: func() { close(listening) }})
	}()
	select {
	case <-listening:
	case err := <-served:
		cancel()
		t.Fatalf("modkit.Serve %s: %v", name, err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("modkit.Serve %s: %v", name, err)
		}
	})
	if err := h.ServeEmbedded(env.Name); err != nil {
		t.Fatal(err)
	}
}

// Three shipped providers are all called in module-name order even after the
// first refuses; the first refusal is returned when all answer.
func TestCheckAgentRemovalCallsEveryProviderInOrder(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	var calls []string
	var mu sync.Mutex
	serveRemoveCheckModule(t, h, "gamma", &calls, &mu, modproto.AgentRemoveCheckResponse{Allow: false, Message: "gamma says no"})
	serveRemoveCheckModule(t, h, "alpha", &calls, &mu, modproto.AgentRemoveCheckResponse{Allow: false, Message: "alpha says no"})
	serveRemoveCheckModule(t, h, "beta", &calls, &mu, modproto.AgentRemoveCheckResponse{Allow: true})

	resp, err := h.CheckAgentRemoval(t.Context(), "dev", "remove")
	if err != nil {
		t.Fatalf("CheckAgentRemoval: %v", err)
	}
	if resp.Allow || resp.Message != "alpha says no" {
		t.Fatalf("answer = %+v, want alpha's refusal", resp)
	}
	if want := []string{"alpha", "beta", "gamma"}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

// A down provider takes precedence as 503 module_unavailable, and the
// remaining providers are still called.
func TestCheckAgentRemovalDownProviderIs503(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	var calls []string
	var mu sync.Mutex
	serveRemoveCheckModule(t, h, "alpha", &calls, &mu, modproto.AgentRemoveCheckResponse{Allow: false, Message: "alpha says no"})
	// beta is registered (enabled) but never served: down.
	if _, err := h.AddEmbedded(removeCheckModule("beta")); err != nil {
		t.Fatal(err)
	}
	serveRemoveCheckModule(t, h, "gamma", &calls, &mu, modproto.AgentRemoveCheckResponse{Allow: true})

	_, err := h.CheckAgentRemoval(t.Context(), "dev", "remove")
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Status != http.StatusServiceUnavailable ||
		ue.Code != modproto.CodeModuleUnavailable || ue.Msg != "module beta is unavailable" {
		t.Fatalf("error = %#v, want 503 module_unavailable naming beta", err)
	}
	if want := []string{"alpha", "gamma"}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v (beta is down, the rest still answer)", calls, want)
	}
}

// No provider allows.
func TestCheckAgentRemovalWithoutProvidersAllows(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	resp, err := h.CheckAgentRemoval(t.Context(), "dev", "purge")
	if err != nil || !resp.Allow {
		t.Fatalf("CheckAgentRemoval = %+v, %v; want allow", resp, err)
	}
}
