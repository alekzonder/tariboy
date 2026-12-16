package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
)

// The daemon is started through a managed link (~/.local/bin/tariboyd points
// into a release directory). Bundled modules sit beside the real executable, so
// the directory the daemon scans is the link target's, not the link's.
func TestResolvedExeDirFollowsTheManagedLink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	release := filepath.Join(root, "lib", "tariboy", "1.2.3")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{release, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(release, "tariboyd"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBundledModule(t, release, "scripts")
	link := filepath.Join(bin, "tariboyd")
	if err := os.Symlink(filepath.Join(release, "tariboyd"), link); err != nil {
		t.Fatal(err)
	}

	dir := resolvedExeDir(link, slog.New(slog.NewTextHandler(io.Discard, nil)))
	want, err := filepath.EvalSymlinks(release)
	if err != nil {
		t.Fatal(err)
	}
	if dir != want {
		t.Fatalf("resolvedExeDir(link, slog.New(slog.NewTextHandler(io.Discard, nil))) = %q, want %q", dir, want)
	}
	found := modulehost.DiscoverBundled(context.Background(), dir, nil)
	if len(found) != 1 || found[0].Manifest.Name != "scripts" {
		t.Fatalf("discovery beside the real executable found %+v", found)
	}
	if beside := modulehost.DiscoverBundled(context.Background(), filepath.Dir(link), nil); len(beside) != 0 {
		t.Fatalf("test setup: the link directory must not hold the module, found %+v", beside)
	}
}
