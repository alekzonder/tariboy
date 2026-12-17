package modulehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// EnsureBundled of content that is already installed leaves the running
// module alone: no module.stop hook, no second life. Different content under
// the same version is refused, since an installed version directory never
// changes, and the running module stays; a new version with changed content
// replaces it with one handover.
func TestEnsureBundledUnchangedContentKeepsTheRunningModule(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	h := moduleHost(t, nil)
	src := fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookModuleStop})
	manifest, err := LoadManifest(src)
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(src, manifest.Exec)
	ensure := func(what string) {
		t.Helper()
		installed, err := h.EnsureBundled(executable, manifest)
		if err != nil || !installed {
			t.Fatalf("%s: EnsureBundled installed=%v err=%v", what, installed, err)
		}
	}
	untouched := func(what string) {
		t.Helper()
		time.Sleep(200 * time.Millisecond)
		got := readModuleLog(t, logPath)
		if startCount(t, logPath) != 1 || slices.Contains(got, "hook_module.stop_"+modproto.StopReasonHandoff) {
			t.Fatalf("%s restarted the module: %v", what, got)
		}
		if rec, _, _ := h.cfg.Store.Get("mod"); !rec.Bundled || !rec.Enabled || rec.Version != "1.0.0" {
			t.Fatalf("record after %s = %+v", what, rec)
		}
	}
	ensure("first")
	waitModuleState(t, h, "mod", "running")
	waitLog(t, logPath, "start_")

	ensure("unchanged")
	untouched("unchanged content")

	appendFile(t, filepath.Join(src, manifest.AgentBins[0].Exec), "# rebuilt\n")
	if _, err := h.EnsureBundled(executable, manifest); err == nil || !strings.Contains(err.Error(), "already exists with different bytes") {
		t.Fatalf("changed content of the same version: err = %v, want the version immutability refusal", err)
	}
	untouched("changed content of the same version")

	manifest.Version = "1.0.1"
	ensure("new version")
	wantStopBeforeSignal(t, logPath, modproto.StopReasonHandoff)
	waitStarts(t, logPath, 2)
	installed, err := os.ReadFile(filepath.Join(h.versionDir("mod", "1.0.1"), manifest.AgentBins[0].Exec))
	if err != nil || string(installed) != "#!/bin/sh\necho mod\n# rebuilt\n" {
		t.Fatalf("installed agent program = %q, %v", installed, err)
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// waitStarts waits until n lives of the fake module have started.
func waitStarts(t *testing.T, path string, n int) {
	t.Helper()
	if !testutil.WaitFor(15*time.Second, func() bool { return startCount(t, path) >= n }) {
		t.Fatalf("lives = %d, want %d: %v", startCount(t, path), n, readModuleLog(t, path))
	}
}
