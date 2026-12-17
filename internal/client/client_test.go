package client

import (
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func startDaemon(t *testing.T) string {
	t.Helper()
	reg := dispatch.New()
	reg.Register(dispatch.Command{
		Path: "daemon.status", Summary: "s",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/daemon/status"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			return map[string]any{"version": "t", "q": p.Params["q"]}, nil
		},
	})
	reg.Register(dispatch.Command{
		Path: "fail", Summary: "s",
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/fail"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			return nil, api.UserError{Code: "nope", Msg: "no way"}
		},
	})
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := api.NewServer(reg, cctx)
	sock := filepath.Join(t.TempDir(), "d.sock")
	go srv.ServeUnix(sock)
	// wait
	c := New(sock)
	if !testutil.WaitFor(2*time.Second, func() bool {
		_, err := c.Call("GET", "/api/help.json", nil)
		return err == nil
	}) {
		t.Fatal("no server")
	}
	return sock
}

func TestCallOK(t *testing.T) {
	t.Parallel()
	sock := startDaemon(t)
	raw, err := New(sock).Call("GET", "/api/daemon/status", map[string]string{"q": "42"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(raw, &m)
	if m["version"] != "t" || m["q"] != "42" {
		t.Fatalf("bad result %v", m)
	}
}

func TestCallAPIError(t *testing.T) {
	t.Parallel()
	sock := startDaemon(t)
	_, err := New(sock).Call("POST", "/api/fail", nil)
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Code != "nope" {
		t.Fatalf("want APIError nope, got %v", err)
	}
}

func TestDaemonDown(t *testing.T) {
	t.Parallel()
	_, err := New(filepath.Join(t.TempDir(), "absent.sock")).Call("GET", "/api/daemon/status", nil)
	if err == nil || !IsDaemonDown(err) {
		t.Fatalf("want daemon-down error, got %v", err)
	}
}
