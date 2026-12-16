// Package modtest runs module handlers without a daemon.
package modtest

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/sdk/modkit"
)

// Host pairs a module's HTTP handler with an isolated startup environment.
type Host struct {
	Handler http.Handler
	Env     modkit.Env
}

// New gives the module a fresh workdir and a core client whose calls are
// always denied. The test owns the server and both temporary directories.
func New(t testing.TB, m *modkit.Module) *Host {
	t.Helper()
	// Test names and TMPDIR can exceed the Unix socket path limit.
	dir, err := os.MkdirTemp("/tmp", "modtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(dir, "core.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modkit.WriteError(w, modkit.Error{Status: http.StatusForbidden, Code: "permission_denied", Msg: "no permissions granted by modtest"})
	})}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return &Host{Handler: m.Handler(), Env: modkit.Env{Workdir: t.TempDir(), Core: modkit.NewClient(socket, "modtest")}}
}
