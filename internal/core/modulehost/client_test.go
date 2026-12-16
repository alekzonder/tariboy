package modulehost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// serveUnixMux starts an HTTP server on a fresh unix socket bound to mux and
// returns its path. Used by the /routes and /action client tests.
func serveUnixMux(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Close(); _ = os.Remove(sock) })
	return sock
}

func TestClientRoutes(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/routes", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"routes": map[string]any{"c1": "chat:orders"}, "has_token": true})
	})
	out, err := NewClient(serveUnixMux(t, mux)).Routes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out["has_token"] != true {
		t.Fatalf("has_token: %v", out["has_token"])
	}
}

func TestClientActionSuccess(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/action", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{"chat_id": body["chat_id"], "channel": body["channel"]})
	})
	out, err := NewClient(serveUnixMux(t, mux)).Action(context.Background(),
		map[string]any{"action": "bind", "chat_id": "c1", "channel": "chat:orders"})
	if err != nil {
		t.Fatal(err)
	}
	if out["channel"] != "chat:orders" {
		t.Fatalf("channel: %v", out["channel"])
	}
}

func TestClientActionError(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/action", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(409)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "no_token"})
	})
	_, err := NewClient(serveUnixMux(t, mux)).Action(context.Background(), map[string]any{"action": "create"})
	var ae *ActionError
	if !errors.As(err, &ae) {
		t.Fatalf("want *ActionError, got %v", err)
	}
	if ae.Status != 409 || ae.Code != "no_token" {
		t.Fatalf("got status=%d code=%q", ae.Status, ae.Code)
	}
}

// serveUnixModule starts a tiny HTTP server on a unix socket and returns its
// path. It records the last /deliver body.
func serveUnixModule(t *testing.T, health int, deliver int, gotBody *[]byte) string {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "module.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(health) })
	mux.HandleFunc("/deliver", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if gotBody != nil {
			*gotBody = b
		}
		w.WriteHeader(deliver)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func TestClientHealth(t *testing.T) {
	t.Parallel()
	c := NewClient(serveUnixModule(t, 200, 200, nil))
	if err := c.Health(context.Background()); err != nil {
		t.Fatalf("healthy module: %v", err)
	}
	bad := NewClient(serveUnixModule(t, 503, 200, nil))
	if err := bad.Health(context.Background()); err == nil {
		t.Fatal("unhealthy module should error")
	}
	// A socket that isn't listenable.
	if err := NewClient(filepath.Join(testutil.ShortDir(t), "nope.sock")).Health(context.Background()); err == nil {
		t.Fatal("dead socket should error")
	}
}

func TestClientDeliver(t *testing.T) {
	t.Parallel()
	var body []byte
	c := NewClient(serveUnixModule(t, 200, 200, &body))
	msg := mail.Letter{ID: "m1", From: "agent:alice", To: "module:echo", Body: "hi"}
	if err := c.Deliver(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	var env struct {
		Letter mail.Letter `json:"letter"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("deliver body not {letter:...}: %v (%s)", err, body)
	}
	if env.Letter.ID != "m1" || env.Letter.Body != "hi" || env.Letter.From != "agent:alice" {
		t.Fatalf("delivered letter = %+v", env.Letter)
	}
	// Non-2xx from the module is an error the drainer can act on.
	fail := NewClient(serveUnixModule(t, 200, 500, nil))
	if err := fail.Deliver(context.Background(), msg); err == nil {
		t.Fatal("500 from /deliver should error")
	}
}

// serveHungModule starts a unix-socket HTTP server whose handlers accept the
// connection but never respond, simulating a wedged module.
func serveHungModule(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "hung.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	mux := http.NewServeMux()
	hang := func(w http.ResponseWriter, r *http.Request) { <-block }
	mux.HandleFunc("/health", hang)
	mux.HandleFunc("/deliver", hang)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

// TestClientHungModuleTimes out verifies that a wedged module cannot stall the
// caller indefinitely: the client's per-call timeout must fire.
func TestClientHungModuleTimesOut(t *testing.T) {
	t.Parallel()
	c := NewClient(serveHungModule(t))

	// Each call waits out the full client timeout, so the two run side by side.
	t.Run("health", func(t *testing.T) {
		t.Parallel()
		start := time.Now()
		if err := c.Health(context.Background()); err == nil {
			t.Fatal("hung module health check should error, not hang forever")
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("Health took %v; client timeout should have fired well before that", elapsed)
		}
	})
	t.Run("deliver", func(t *testing.T) {
		t.Parallel()
		start := time.Now()
		msg := mail.Letter{ID: "m1", From: "agent:alice", To: "module:echo"}
		if err := c.Deliver(context.Background(), msg); err == nil {
			t.Fatal("hung module deliver should error, not hang forever")
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("Deliver took %v; client timeout should have fired well before that", elapsed)
		}
	})
}

func TestClientHookSendsBodyAndUnwrapsResult(t *testing.T) {
	t.Parallel()
	var gotPath, gotType string
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotType = r.Method+" "+r.URL.Path, r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"data": "x"}})
	})
	var out struct {
		Data string `json:"data"`
	}
	err := NewClient(serveUnixMux(t, mux)).Hook(context.Background(), "agent.export", map[string]any{"agent": "bob"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "POST /hooks/agent.export" || gotType != "application/json" || gotBody["agent"] != "bob" || out.Data != "x" {
		t.Fatalf("path %q type %q body %v out %+v", gotPath, gotType, gotBody, out)
	}
}

func TestClientHookErrors(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/hooks/fail", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": "boom", "message": "it broke"}})
	})
	mux.HandleFunc("/hooks/slow", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	c := NewClient(serveUnixMux(t, mux))
	if err := c.Hook(context.Background(), "fail", struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "it broke") {
		t.Fatalf("failing hook err = %v, want the module's message", err)
	}
	// The hook is bounded by ctx, not by the client's 2 s default.
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.Hook(ctx, "slow", struct{}{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) < 2400*time.Millisecond {
		t.Fatalf("slow hook err = %v after %v, want the ctx deadline", err, time.Since(start))
	}
}
