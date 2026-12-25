package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	contract "github.com/alekzonder/tariboy/next/api/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

func withCoreContract(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /openrpc.json", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, contract.OpenRPC) })
	mux.Handle("/", next)
	return mux
}

func TestTUIUsesSDK(t *testing.T) {
	threadPreferencesEnv(t)
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if rpckit.APIVersion(ctx) != api.Version {
			t.Errorf("%s missing generated API version", method)
		}
		if method == "core.agent.update" && string(params) != `{"model":"","name":"worker"}` {
			t.Errorf("cleared model lost: %s", params)
		}
		return struct{}{}, nil
	})
	srv := httptest.NewServer(withCoreContract(&reg))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	m := navModel(t)
	m.ctx = remote.WithWorkspace(t.Context())
	m.opts = options{config: []string{"--access-mode=local", "--listen=" + srv.Listener.Addr().String()}}
	if _, err := m.runner("agent update", []string{"worker", "--model="}, true)(); err != nil {
		t.Fatal(err)
	}
}

func TestTUIRejectsMissingContract(t *testing.T) {
	threadPreferencesEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openrpc.json" {
			t.Errorf("unexpected fallback to %s", r.URL.Path)
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	m := navModel(t)
	m.ctx = remote.WithWorkspace(t.Context())
	m.opts = options{config: []string{"--access-mode=local", "--listen=" + srv.Listener.Addr().String()}}
	if _, err := m.runner("agent update", []string{"worker", "--model="}, true)(); err == nil {
		t.Fatal("sent a write despite failed discovery")
	}
}
