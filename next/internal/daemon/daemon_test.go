package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/libs/rpckit"
	"github.com/alekzonder/tariboy/next/internal/config"
)

func isolated(t *testing.T) config.Config {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "daemon-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("HOME", root)
	t.Setenv("TARIBOY_SHELL_ENV", "1")
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(root, "base"))
	t.Setenv("TARIBOY_RUNTIME_DIR", root)
	t.Setenv("TARIBOY_CONFIG", "")
	c, err := config.Load([]string{"--listen=", "--proxy=false", "--shim-bin=true", "--mail-bin=true"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRefuseLegacyBeforeWrites(t *testing.T) {
	c := isolated(t)
	if err := os.Mkdir(c.BaseDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.BaseDir+"/old", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), c); err == nil || !strings.Contains(err.Error(), "missing VERSION") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(c.BaseDir); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if _, err := os.Stat(c.RuntimeDir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestExclusiveLifecycle(t *testing.T) {
	c := isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	for {
		if _, err := os.Stat(c.PIDFile()); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("daemon stopped early: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := rpckit.HTTPClient{Client: rpckit.UnixClient(c.Socket()), URL: "http://local/rpc"}
	defer client.Client.CloseIdleConnections()
	if err := Run(ctx, c); err == nil || !strings.Contains(err.Error(), "already owned") {
		t.Fatal(err)
	}
	var status struct{ Instance string }
	if err := client.Call(ctx, "daemon.status", struct{}{}, &status); err != nil || status.Instance == "" {
		t.Fatal(status, err)
	}
	if err := client.Call(ctx, "daemon.shutdown", map[string]string{"instance": "wrong"}, nil); err == nil {
		t.Fatal("stale shutdown accepted")
	}
	if err := client.Call(ctx, "daemon.shutdown", map[string]string{"instance": status.Instance}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	for _, p := range []string{c.Socket(), c.PIDFile()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}
