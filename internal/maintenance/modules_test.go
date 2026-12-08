package maintenance

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// fakeSnapshots is a ModuleSnapshotter over fixed answers. A module in fail
// answers with its error after writing a file, as a hook that broke half way.
type fakeSnapshots struct {
	modules []string
	fail    map[string]error
	calls   map[string]string // module -> dir
}

func (f *fakeSnapshots) SnapshotModules() []string { return f.modules }

func (f *fakeSnapshots) Snapshot(module, dir string) error {
	if f.calls == nil {
		f.calls = map[string]string{}
	}
	f.calls[module] = dir
	if err := os.WriteFile(filepath.Join(dir, module+".db"), []byte("copy"), 0o600); err != nil {
		return err
	}
	return f.fail[module]
}

// syncBuffer is a log sink safe for the service's goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func openWithModules(t *testing.T, now func() time.Time, mods ModuleSnapshotter) (*Service, string, *syncBuffer) {
	t.Helper()
	dir := t.TempDir()
	st := storetest.OpenAt(t, filepath.Join(dir, "tariboyd.db"))
	backups := filepath.Join(dir, "backups", "db")
	logs := &syncBuffer{}
	svc := New(st, backups, now, slog.New(slog.NewTextHandler(logs, nil)))
	svc.Modules = mods
	return svc, backups, logs
}

// TestRunSnapshotsModules: after the core copy, each module gets
// <backups>/modules/<name>-<stamp>/ (0700, the stamp of the core copy); a
// failing module is a warning naming it, its directory is removed, and the
// run still succeeds with the core copy.
func TestRunSnapshotsModules(t *testing.T) {
	t.Parallel()
	mods := &fakeSnapshots{modules: []string{"scripts", "broken"}, fail: map[string]error{"broken": errors.New("hook timed out")}}
	svc, backups, logs := openWithModules(t, func() time.Time { return testNow }, mods)
	res, err := svc.Run()
	if err != nil {
		t.Fatal(err)
	}
	stamp := testNow.UTC().Format(backupStamp)
	if res.Backup != filepath.Join(backups, "tariboyd-"+stamp+".db") {
		t.Fatalf("core backup = %q", res.Backup)
	}
	want := filepath.Join(backups, "modules", "scripts-"+stamp)
	if mods.calls["scripts"] != want || !filepath.IsAbs(mods.calls["scripts"]) {
		t.Fatalf("snapshot dir = %q, want %q", mods.calls["scripts"], want)
	}
	for _, d := range []string{filepath.Join(backups, "modules"), want} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, fi, err)
		}
	}
	if _, err := os.Stat(filepath.Join(want, "scripts.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(backups, "modules", "broken-"+stamp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed module's directory = %v, want removed", err)
	}
	if out := logs.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "module=broken") ||
		!strings.Contains(out, "hook timed out") {
		t.Fatalf("log = %s", out)
	}
}

// TestModuleSnapshotsFollowKeep: each module keeps the newest keep snapshot
// directories; a module whose name is a prefix of another's never prunes the
// other's, and a directory that is not a snapshot name is left alone.
func TestModuleSnapshotsFollowKeep(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := testNow
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	mods := &fakeSnapshots{modules: []string{"a"}}
	svc, backups, _ := openWithModules(t, clock, mods)
	if err := svc.SetSettings(Settings{Enabled: true, Time: "03:00", KeepBackups: 2, CompactThresholdPct: 10}); err != nil {
		t.Fatal(err)
	}
	modDir := filepath.Join(backups, "modules")
	if err := os.MkdirAll(modDir, 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := []string{"a-b-" + testNow.AddDate(0, 0, -30).Format(backupStamp), "a-b-" + testNow.AddDate(0, 0, -20).Format(backupStamp),
		"a-b-" + testNow.AddDate(0, 0, -10).Format(backupStamp), "a-operator-copy", "a-" + testNow.AddDate(0, 0, -40).Format(backupStamp) + "x"}
	for _, d := range foreign {
		if err := os.Mkdir(filepath.Join(modDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var ours []string
	for i := range 4 {
		mu.Lock()
		now = testNow.Add(time.Duration(i) * time.Hour)
		mu.Unlock()
		if _, err := svc.Run(); err != nil {
			t.Fatal(err)
		}
		ours = append(ours, "a-"+testNow.Add(time.Duration(i)*time.Hour).Format(backupStamp))
	}
	entries, err := os.ReadDir(modDir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	want := append(slices.Clone(foreign), ours[2:]...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("module snapshots = %v, want %v", got, want)
	}
}

// TestRunWithoutModulesWritesNoModuleDirectory: no snapshotter, or one
// without modules, leaves the backup directory as it was.
func TestRunWithoutModulesWritesNoModuleDirectory(t *testing.T) {
	t.Parallel()
	for name, mods := range map[string]ModuleSnapshotter{"nil": nil, "none": &fakeSnapshots{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, backups, _ := openWithModules(t, func() time.Time { return testNow }, mods)
			if _, err := svc.Run(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(backups, "modules")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("modules directory = %v", err)
			}
		})
	}
}
