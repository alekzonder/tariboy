package shim

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

// busySocketPath returns a socket path that cannot be bound: a non-empty
// directory sits there, so neither the stale-socket removal nor the bind can
// take it over.
func busySocketPath(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "busy.sock")
	if err := os.MkdirAll(sock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sock, "occupant"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return sock
}

func TestControlBindBeforeStart(t *testing.T) {
	for _, mode := range []string{"exec", "tmux"} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "logs"), 0700); err != nil {
			t.Fatal(err)
		}
		stub := filepath.Join(dir, "stub")
		if err := os.WriteFile(stub, []byte("#!/bin/sh\n: > started\n"), 0700); err != nil {
			t.Fatal(err)
		}
		env := append(os.Environ(), "TARIBOY_STUB_HARNESS="+stub)
		err := runProcess(t.Context(), SessionConfig{SessionTarget: SessionTarget{Socket: busySocketPath(t), Run: "run"}, Dir: dir, Config: harnesskit.Config{CWD: dir, Env: env, Harness: "stub", Mode: mode, Bare: true}})
		if err == nil || !strings.Contains(err.Error(), "bind shim rpc socket") {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "started")); !os.IsNotExist(err) {
			t.Fatalf("%s harness started before socket bind: %v", mode, err)
		}
	}
}

func TestExecControls(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexec /bin/sleep 15\n"), 0700); err != nil {
		t.Fatal(err)
	}
	h, err := harnesskit.New(harnesskit.Config{CWD: dir, Harness: "stub", Mode: "exec", Bare: true,
		Env: []string{"PATH=/bin:/usr/bin", "TARIBOY_STUB_HARNESS=" + stub, "HOME=" + dir, "TARIBOY_BASE_DIR=" + dir, "TARIBOY_RUNTIME_DIR=" + dir}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.Start(ctx); err != nil {
		t.Fatal(err)
	}
	s := &processShim{h: h, iterationID: "run", harnessPID: h.Status().PID}
	c := Dial(serveShortSocket(t, s))
	c.IterationID = s.iterationID
	if _, err := c.Screen(); err == nil {
		t.Fatal("exec exposed screen")
	}
	if err := c.Resize(80, 24); err == nil {
		t.Fatal("exec accepted resize")
	}
	if err := c.SendKeys("text"); err == nil {
		t.Fatal("exec accepted line")
	}
	if err := c.SendKeysItems([]KeyItem{{Key: "Enter"}}); err == nil {
		t.Fatal("exec accepted keys")
	}
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	if err := s.Attach(left, AttachParams{Cols: 80, Rows: 24}); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatalf("exec attach: %v", err)
	}
	if err := c.Kill(); err != nil {
		t.Fatal(err)
	}
	var result IterationResult
	s.wait(&result)
	if result.ExitCode == 0 || ctx.Err() != nil {
		t.Fatalf("exec cancellation: %+v, %v", result, ctx.Err())
	}
}

func TestProcessStats(t *testing.T) {
	t.Parallel()
	if _, ok := readCPUms(-1); ok {
		t.Fatal("CPU usage available for missing process")
	}
	if _, ok := readVmRSS(-1); ok {
		t.Fatal("RSS available for missing process")
	}
	if _, err := os.Stat("/proc/self/stat"); os.IsNotExist(err) {
		return
	}
	if cpu, ok := readCPUms(os.Getpid()); !ok || cpu < 0 {
		t.Fatalf("CPU = %d ms, ok = %v", cpu, ok)
	}
	if rss, ok := readVmRSS(os.Getpid()); !ok || rss <= 0 {
		t.Fatalf("RSS = %d KiB, ok = %v", rss, ok)
	}
}
