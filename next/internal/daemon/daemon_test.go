package daemon

import (
	"context"
	"github.com/alekzonder/tariboy/core"
	"log/slog"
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
	peer, err := rpckit.Dial(ctx, "ws://local/rpc", client.Client, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.Call(ctx, "daemon.shutdown", map[string]string{"instance": status.Instance}, nil); err == nil {
		t.Fatal("WebSocket shutdown accepted")
	}
	if err := peer.Call(ctx, "daemon.status", struct{}{}, &status); err != nil {
		t.Fatal(err)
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

func TestObstructedIdentity(t *testing.T) {
	c := isolated(t)
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 2\nprompts:\n  - file: ./role.md\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "role.md"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Images.Build(dir, "test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "test", Harness: "stub", IntervalSeconds: 1}); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.PIDFile(), 0700); err != nil {
		t.Fatal(err)
	}
	d := instance{runtime: r, logger: slog.Default()}
	if err := d.serve(ctx, c); err == nil || !strings.Contains(err.Error(), "daemon.json") {
		t.Fatal(err)
	}
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatalf("runtime already started before identity publication: %v", err)
	}
}
func TestHelper(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := filepath.Base(exe)
	fallback := filepath.Join(dir, name)
	if err := os.WriteFile(fallback, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got, err := Helper("", name); err != nil || got != exe {
		t.Fatal(got, err)
	}
	if got, err := Helper(name, name); err != nil || got != fallback {
		t.Fatal(got, err)
	}
}
