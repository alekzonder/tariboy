package modulehost

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
	serveRemovalHook(t, h, name, func(_ context.Context, req modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
		if req.Agent != "dev" || req.Mode != "remove" {
			t.Errorf("hook got %+v, want dev/remove", req)
		}
		mu.Lock()
		*calls = append(*calls, name)
		mu.Unlock()
		return resp, nil
	})
}

func serveRemovalHook(t *testing.T, h *Host, name string,
	fn func(context.Context, modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error)) {
	t.Helper()
	env, err := h.AddEmbedded(removeCheckModule(name))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan struct{})
	served := make(chan error, 1)
	m := &modkit.Module{Name: env.Name, Version: "1.0.0", Hooks: map[string]modkit.HookFunc{
		modproto.HookAgentRemoveCheck: modkit.AgentRemoveCheckHook(fn),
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

func TestCheckGuardedAgentRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"refusal", "list error", "unreadable", "disabled", "timeout", "stopped", "revoked", "restart before call", "restart after call"} {
		t.Run(tc, func(t *testing.T) {
			h := moduleHost(t, func(c *HostConfig) {
				if tc == "timeout" {
					c.hookLimits = map[string]time.Duration{modproto.HookAgentRemoveCheck: time.Nanosecond}
				}
			})
			if tc == "unreadable" || tc == "disabled" {
				if err := h.cfg.Store.Upsert(Record{Name: "missing", Version: "v1", ProtocolVersion: modproto.ProtocolV2, Enabled: tc == "unreadable"}); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			var mu sync.Mutex
			for _, name := range []string{"omega", "alpha"} {
				serveRemovalHook(t, h, name, func(context.Context, modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
					mu.Lock()
					calls = append(calls, name)
					mu.Unlock()
					if name == "omega" {
						h.embeddedMu.Lock()
						first := h.embedded["alpha"]
						switch tc {
						case "stopped":
							first.running = false // token still live
						case "revoked":
							h.cfg.Tokens.Revoke(first.token)
						}
						h.embeddedMu.Unlock()
					}
					if name == "omega" && tc == "restart after call" || name == "alpha" && tc == "restart before call" {
						// Replace beta at its original socket while another provider runs.
						if err := h.Restart("beta"); err != nil {
							t.Errorf("restart: %v", err)
						}
						if !testutil.WaitFor(5*time.Second, func() bool { _, ok := h.RunningSocket("beta"); return ok }) {
							t.Error("replacement did not serve")
						}
					}
					return modproto.AgentRemoveCheckResponse{Message: name + " refused"}, nil
				})
			}
			var logPath string
			if tc == "refusal" || tc == "restart before call" || tc == "restart after call" {
				logPath = filepath.Join(t.TempDir(), "calls.log")
				src := fakeModuleSource(t, "beta", "1.0.0", logPath, []string{modproto.HookAgentRemoveCheck})
				if _, err := installCoreModule(h, src); err != nil {
					t.Fatal(err)
				}
				waitModuleState(t, h, "beta", "running")
			}
			if tc == "list error" {
				if _, err := h.cfg.Store.db.Exec("DROP TABLE modules"); err != nil {
					t.Fatal(err)
				}
			}
			resp, err := h.CheckGuardedAgentRemoval(t.Context(), "dev", "remove")
			if logPath != "" && !slices.Contains(readModuleLog(t, logPath), "hook_"+modproto.HookAgentRemoveCheck) {
				t.Error("did not call the process provider")
			}
			mu.Lock()
			defer mu.Unlock()
			if tc != "timeout" && !slices.Equal(calls, []string{"alpha", "omega"}) {
				t.Errorf("called %v", calls)
			}
			if tc == "refusal" || tc == "disabled" {
				if err != nil || resp.Allow || resp.Message != "alpha refused" {
					t.Fatalf("first refusal = %+v, %v", resp, err)
				}
				return
			}
			var ue api.UserError
			if !errors.As(err, &ue) || ue.Status != 503 || ue.Code != modproto.CodeModuleUnavailable {
				t.Fatalf("want 503 module_unavailable, got %+v,%v", resp, err)
			}
			if (tc == "restart before call" || tc == "restart after call") && ue.Msg != "module beta is unavailable" {
				t.Fatalf("unexpected provider: %v", err)
			}
		})
	}
}
