package remote

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

func TestWorkspaceTokenChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	t.Setenv("TARIBOY_RPC_URL", "http://127.0.0.1:11111/rpc")
	c := config.Config{TokenFile: path}
	ctx := WithWorkspace(t.Context())
	a, err := Connection(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Connection(ctx, c)
	if err != nil || b != a {
		t.Fatal("did not share connection", err)
	}
	write("second")
	if _, err := Connection(ctx, c); err == nil || context.Cause(ctx) != ErrProfileChanged {
		t.Fatal("silently reused or redirected the previous session", err)
	}
}

func TestAdminSDK(t *testing.T) {
	c := config.Config{Context: "root", RuntimeDir: filepath.Join(t.TempDir(), "run"), BaseDir: t.TempDir()}
	t.Setenv("TARIBOY_ROOT_TOKEN_FILE", "")
	if err := config.SaveRoot(c, "fixture-token"); err != nil {
		t.Fatal(err)
	}
	key, err := config.NewProof(c)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/proof", config.AdminProof(key))
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing credentials")
		}
		w.WriteHeader(http.StatusForbidden)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c.AdminListen = srv.Listener.Addr().String()
	conn, err := SDK(c)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := api.NewClient(conn).Core.Agent.List(t.Context(), api.CoreAgentListParams{}); !errors.As(err, new(*sdk.HTTPError)) {
		t.Fatal("expected rejection", err)
	}
}

func TestWorkspaceHandoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	t.Setenv("TARIBOY_RPC_URL", "http://127.0.0.1:11111/rpc")
	c := config.Config{TokenFile: path}
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkspace(t.Context())
	key, err := WorkspaceProfile(ctx, c)
	if err != nil || key == "" {
		t.Fatal("terminal profile missing", err)
	}
	if err := os.WriteFile(path, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Connection(WithTerminalProfile(t.Context(), key), c); !errors.Is(err, ErrProfileChanged) {
		t.Fatal("child followed a changed profile", err)
	}
}
