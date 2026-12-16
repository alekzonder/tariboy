package cli_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/daemon"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Run next to the bundled Tasks, Stores, Compose and Scheduler programs for ordinary discovery.
// TestMain removes the isolated home at exit.
var composeDaemonBinary = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp(os.Getenv("HOME"), "compose-bins-")
	if err != nil {
		return "", err
	}
	if err := testutil.BuildTasksBinaries(".", dir); err != nil {
		return "", err
	}
	if err := testutil.BuildTeamModules(".", dir); err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, "compose-daemon")
	if err := os.Link(exe, target); err == nil {
		return target, nil
	}
	// The Go build directory and the test home may be on different volumes.
	data, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	return target, testutil.WriteExecutable(target, data, 0o700)
})

// runComposeDaemon preserves the in-process pricing and PATH overrides.
// Closing stdin stops the daemon even if the test process exits early.
func runComposeDaemon(base, runtime string) error {
	if err := os.Setenv("TARIBOY_BASE_DIR", base); err != nil {
		return err
	}
	if err := os.Setenv("TARIBOY_RUNTIME_DIR", runtime); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()
	return daemon.Run(ctx, inProcessDaemonOptions(daemon.Options{
		BaseDir: base, Listen: "unix", LogLevel: "error",
		Ready: func() { fmt.Println("ready") },
	}))
}

func startIsolatedDaemon(t *testing.T) (string, *client.Client) {
	t.Helper()
	bin, err := composeDaemonBinary()
	if err != nil {
		t.Fatal(err)
	}
	base, runtime := t.TempDir(), testutil.ShortDir(t)
	p := paths.Paths{Base: base, Runtime: runtime}
	storetest.Seed(t, p.DB())
	// Stored workflow images are read-only. Make them removable after stop.
	t.Cleanup(func() {
		_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	cmd := exec.Command(bin, "--compose-daemon", base, runtime)
	cmd.Stderr = os.Stderr
	stop, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stop.Close()
		timer := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		defer timer.Stop()
		if err := cmd.Wait(); err != nil {
			t.Errorf("stop compose daemon: %v", err)
		}
	})
	c := client.New(p.Socket())
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		var status string
		if _, err := fmt.Fscanln(output, &status); err != nil || status != "ready" {
			close(done)
			return
		}
		if testutil.WaitFor(10*time.Second, func() bool {
			if _, err := c.Call("GET", "/api/task-queues", nil); err != nil {
				return false
			}
			if _, err := c.Call("GET", "/api/stores", nil); err != nil {
				return false
			}
			_, err := c.Call("GET", "/api/onboarding", nil)
			return err == nil
		}) {
			close(ready)
		} else {
			close(done)
		}
	}()
	waitReady(t, ready, done)
	return p.Socket(), c
}
