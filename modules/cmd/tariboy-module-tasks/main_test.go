package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
)

func TestMain(m *testing.M) {
	cleanup, err := testutil.IsolateEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func TestTasksModuleDiscovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := testutil.BuildTasksBinaries(".", dir); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "tariboy-module-tasks")
	manifest, err := json.Marshal(tasksmodule.ProcessManifest(version.Version))
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"version", "--version", "manifest"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		cmd := exec.CommandContext(ctx, bin, arg)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("%s: %v\n%s", arg, err, out)
		}
		if arg == "manifest" {
			if len(out) > 1<<20 || !bytes.Equal(bytes.TrimSpace(out), manifest) {
				t.Fatalf("discovery must match the serving declarations within 1 MiB, got %d bytes", len(out))
			}
		} else if string(out) != version.Version+"\n" {
			t.Errorf("%s = %q, want %s", arg, out, version.Version)
		}
	}
}
