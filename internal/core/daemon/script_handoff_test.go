package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

// startIsolatedDaemon runs the daemon on base with no HTTP listener and
// returns its client and a stop function that waits for a clean exit.
func startIsolatedDaemon(t *testing.T, base string) (*client.Client, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error", HTTPAddr: ""}))
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("daemon shutdown: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("daemon did not shut down")
			}
		})
	}
	t.Cleanup(stop)
	waitDaemonReady(t, base)
	return client.New(paths.New(base).Socket()), stop
}

func TestDaemonStartRemovesHandoffMarker(t *testing.T) {
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	marker := paths.New(base).HandoffMarker()
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, stop := startIsolatedDaemon(t, base)
	defer stop()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("handoff marker after daemon start: stat err = %v", err)
	}
}
