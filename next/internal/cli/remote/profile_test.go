package remote

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/alekzonder/tariboy/next/api/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

func TestSessionIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("TARIBOY_TOKEN", "")
	var reg rpckit.Registry
	reg.SetFallback(func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "core.agent.list" {
			t.Error(method)
		}
		return []any{}, nil
	})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/telemetry":
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer PRIVATE" {
				t.Error("unexpected telemetry request")
			}
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
		case "/rpc":
			reg.ServeHTTP(w, r)
		case "/openrpc.json":
			fmt.Fprint(w, contract.OpenRPC)
		case "/login":
			if r.Header.Get("Authorization") != "" {
				t.Error("credential sent during login")
			}
			var login map[string]string
			if json.NewDecoder(r.Body).Decode(&login) != nil || len(login) != 2 || login["user"] != "alice" || login["password"] != "secret" {
				t.Error("expected SDK login with only username and password")
			}
			fmt.Fprint(w, `{"token":"PRIVATE"}`)
		case "/auth":
			if r.Header.Get("Authorization") != "Bearer PRIVATE" {
				t.Error("missing session")
			}
			var req authkit.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			switch req.Action {
			case "token.revoke":
				http.Error(w, "PRIVATE", http.StatusForbidden)
			case "token.create":
				if req.Name != "robot" || req.TTL != "never" {
					t.Error("missing token parameters")
				}
				fmt.Fprint(w, `{"id":"tok_1","token":"ONCE"}`)
			case "password.change":
				if req.Current != "secret" || req.Password != "new" {
					t.Error("missing password parameters")
				}
				http.Error(w, "PRIVATE", http.StatusForbidden)
			case "logout":
				http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
			default:
				t.Error("unexpected action")
			}
		default:
			t.Error("followed redirect")
		}
	}))
	defer server.Close()
	private, err := x509.MarshalPKCS8PrivateKey(server.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := filepath.Join(home, "cert"), filepath.Join(home, "key")
	if err = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0600); err != nil {
		t.Fatal(err)
	}
	command := func(action, name string) any {
		t.Helper()
		value, err := ContextCommand("context."+action, "", map[string]any{"name": name, "url": server.URL, "client_cert": cert, "client_key": key, "ca_cert": cert})
		if err != nil {
			t.Fatal(action, err)
		}
		return value
	}
	command("add", "a")
	command("add", "b")
	t.Run("signed-out handoff", func(t *testing.T) {
		c := config.Config{Context: "b"}
		ctx := WithWorkspace(t.Context())
		if _, err := Connection(ctx, c); err == nil {
			t.Fatal("connected without a session")
		}
		key, err := WorkspaceProfile(WithWorkspace(t.Context()), c)
		if err != nil || key == "" {
			t.Fatal("cannot start login", err)
		}
		child := WithTerminalProfile(t.Context(), key)
		if _, err := PinSession(child, c); err != nil {
			t.Fatal(err)
		}
		p, err := load("b")
		if err != nil {
			t.Fatal(err)
		}
		dir, err := profileDir(false)
		if err != nil {
			t.Fatal(err)
		}
		p.URL = "https://another.invalid"
		if err := p.save(dir, "b"); err != nil {
			t.Fatal(err)
		}
		if _, err := PinSession(child, c); !errors.Is(err, ErrProfileChanged) {
			t.Error("changed before prompt", err)
		}
		if _, err := WorkspaceProfile(ctx, c); !errors.Is(err, ErrProfileChanged) {
			t.Error("changed before handoff", err)
		}
	})
	command("use", "a")
	c := config.Config{Context: "a"}
	prompt, err := PinSession(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	login := authkit.Request{Action: "login", User: "alice", Password: "secret"}
	data, err := Auth(t.Context(), c, login)
	if err != nil || strings.Contains(string(data), "PRIVATE") {
		t.Fatal("login", err)
	}
	if _, err := Auth(prompt, c, login); !errors.Is(err, ErrProfileChanged) {
		t.Fatal("sent credentials after concurrent profile change", err)
	}
	t.Run("forbidden request preserves RPC credentials", func(t *testing.T) {
		ctx := WithWorkspace(t.Context())
		conn, err := Connection(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Auth(ctx, c, authkit.Request{Action: "token.revoke", ID: "stale"}); err == nil || err.Error() != "Access request failed with HTTP Forbidden" {
			t.Fatal(err)
		}
		if _, err := api.NewClient(conn).Core.Agent.List(ctx, api.CoreAgentListParams{}); err != nil {
			t.Fatal(err)
		}
	})
	data, err = Auth(t.Context(), c, authkit.Request{Action: "token.create", Name: "robot", TTL: "never"})
	if err != nil || strings.Count(string(data), "ONCE") != 1 || strings.Contains(string(data), "PRIVATE") {
		t.Fatal("expected one-time token", err)
	}
	_, err = Auth(t.Context(), c, authkit.Request{Action: "password.change", Current: "secret", Password: "new"})
	if err == nil || err.Error() != "Access request failed with HTTP Forbidden" {
		t.Fatal("unsafe or missing password failure", err)
	}
	command("replace", "a")
	for _, action := range []string{"list", "show"} {
		b, _ := json.Marshal(command(action, "a"))
		if strings.Contains(string(b), "PRIVATE") || strings.Contains(string(b), "Key") {
			t.Fatal("leaked credential")
		}
	}
	if _, err = Client(config.Config{Context: "b"}); err == nil {
		t.Fatal("other context inherited session")
	}
	t.Setenv("TARIBOY_URL", server.URL)
	t.Setenv("TARIBOY_CLIENT_CERT", cert)
	t.Setenv("TARIBOY_CLIENT_KEY", key)
	name, err := Target("", false)
	if err != nil || name == "a" {
		t.Fatal("inherited default target", err)
	}
	if _, err = Client(config.Config{Context: name}); err == nil {
		t.Fatal("direct target inherited session")
	}
	if _, err = Target("b", false); err == nil {
		t.Fatal("mixed direct and named targets")
	}
	if _, err = Auth(t.Context(), c, authkit.Request{Action: "logout"}); err == nil || !strings.Contains(err.Error(), "unconfirmed") {
		t.Fatal("unconfirmed logout", err)
	}
	if _, err = Client(c); err == nil {
		t.Fatal("session retained after logout")
	}
	dir, err := profileDir(false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Join(dir, "a", "profile.json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = load("a"); err == nil {
		t.Fatal("unsafe profile accepted")
	}
	command("delete", "a")
	if active, err := selected(); err != nil || active != "local" {
		t.Fatal(active, err)
	}
	if err = os.Symlink(filepath.Join(dir, "b"), filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err = load("a"); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestPartialTarget(t *testing.T) {
	t.Setenv("TARIBOY_CLIENT_KEY", "private.key")
	if _, err := Target("production", false); err == nil {
		t.Fatal("mixed direct credentials and profile")
	}
}
