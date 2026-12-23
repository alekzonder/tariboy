package shim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
