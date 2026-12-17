package maintenance

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

// fakeSnapshots is a ModuleSnapshotter over fixed answers. A module in fail
// answers with its error after writing a file, as a hook that broke half way.
type fakeSnapshots struct {
	modules    []string
	fail       map[string]error
	calls      map[string]string // module -> dir
	onSnapshot func()
}

func (f *fakeSnapshots) SnapshotModules() []string { return f.modules }

func (f *fakeSnapshots) Snapshot(module, dir string) error {
	if f.onSnapshot != nil {
		f.onSnapshot()
	}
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

func TestRunNightlyOrder(t *testing.T) {
	t.Parallel()
	now := testNow.Add(11).In(time.FixedZone("local", 3*3600))
	mods := &fakeSnapshots{modules: []string{"broken"}, fail: map[string]error{"broken": errors.New("snapshot warning")}}
	svc, backups, logs := openWithModules(t, func() time.Time { return now }, mods)
	set := DefaultSettings()
	set.RetentionDays = 60
	set.CompactThresholdPct = 0
	if err := svc.SetSettings(set); err != nil {
		t.Fatal(err)
	}
	mods.onSnapshot = func() {
		if _, err := os.Stat(filepath.Join(backups, "tariboyd-"+now.UTC().Format(backupStamp)+".db")); err != nil {
			t.Fatalf("snapshot before backup: %v", err)
		}
	}
	pruned := false
	svc.PruneIterations = func() (int64, error) {
		if !strings.Contains(logs.String(), "snapshot warning") {
			t.Fatal("pruning before module snapshots finished")
		}
		pruned = true
		return 3, nil
	}
	calls := 0
	svc.Nightly = func(days int, cutoff time.Time) (map[string]int64, error) {
		calls++
		if !pruned || days != 60 || cutoff != now.UTC().AddDate(0, 0, -60) {
			t.Fatalf("pruned=%t days=%d cutoff=%v", pruned, days, cutoff)
		}
		// The hook needs the sole writer. Its expired row frees pages for compaction.
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		_, err := svc.st.DB.ExecContext(ctx, `
			INSERT INTO ai_requests(id,ts) VALUES ('old',?1);
			INSERT INTO events(ts,kind,data) VALUES (?1,'old',?2)`, ts(61), `"`+strings.Repeat("x", 65536)+`"`)
		return nil, err
	}
	res, err := svc.run("scheduled")
	if err != nil || calls != 1 || res.Deleted["iterations"] != 3 ||
		res.Deleted["ai_requests"] != 1 || res.Deleted["events"] != 1 || !res.Compacted {
		t.Fatalf("nightly calls=%d result=%+v err=%v", calls, res, err)
	}
}

func TestRunNightlySkipped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		days, chat int
		failBackup bool
		wantMail   int64
	}{
		{"failed backup", 90, 7, true, 0},
		{"no retention", 0, 0, false, 0},
		{"mail only", 0, 7, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, st, _ := open(t)
			set := DefaultSettings()
			set.RetentionDays, set.ChatRetentionDays = tc.days, tc.chat
			if err := svc.SetSettings(set); err != nil {
				t.Fatal(err)
			}
			if tc.failBackup {
				svc.backupDir = filepath.Join(t.TempDir(), "blocked")
				if err := os.WriteFile(svc.backupDir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			addChatMessages(t, st.DB)
			svc.Nightly = func(int, time.Time) (map[string]int64, error) {
				t.Fatal("unexpected nightly call")
				return nil, nil
			}
			res, err := svc.Run()
			if (err != nil) != tc.failBackup || res.Deleted["mail"] != tc.wantMail {
				t.Fatalf("run: %+v %v", res, err)
			}
		})
	}
}

func TestRunNightlyPartialResult(t *testing.T) {
	t.Parallel()
	svc, st, _ := open(t)
	exec(t, st.DB, `INSERT INTO ai_requests(id,ts) VALUES ('old',?)`, ts(100))
	pruneErr, hookErr := errors.New("prune failed"), errors.New("provider failed")
	svc.PruneIterations = func() (int64, error) { return 1, pruneErr }
	svc.Nightly = func(int, time.Time) (map[string]int64, error) {
		if _, err := svc.run("scheduled"); !errors.Is(err, ErrBusy) {
			t.Fatalf("concurrent run: %v, want ErrBusy", err)
		}
		return map[string]int64{"module:fake:rows": 2}, hookErr
	}
	res, err := svc.Run()
	if !errors.Is(err, hookErr) || !errors.Is(err, pruneErr) || res.Deleted["module:fake:rows"] != 2 ||
		res.Deleted["ai_requests"] != 1 || count(t, st.DB, `SELECT COUNT(*) FROM ai_requests`) != 0 {
		t.Fatalf("partial run: %+v %v", res, err)
	}
	last, loadErr := svc.LastResult()
	if loadErr != nil || last == nil || last.Error != err.Error() || !maps.Equal(last.Deleted, res.Deleted) {
		t.Fatalf("last run: %+v %v", last, loadErr)
	}
}
