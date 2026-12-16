package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
)

func TestResolveModulesOff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		option, env string
		off         bool
		bad         bool
	}{
		{"", "", false, false},
		{"off", "", true, false},
		{"", "off", true, false},
		{"off", "bogus", true, false},
		{"bogus", "off", false, true},
		{"", "on", false, true},
		{"on", "", false, true},
	} {
		off, err := resolveModulesOff(tc.option, tc.env)
		if tc.bad {
			if err == nil || !strings.Contains(err.Error(), `"off"`) {
				t.Errorf("resolveModulesOff(%q, %q) err = %v, want an error naming off", tc.option, tc.env, err)
			}
			continue
		}
		if err != nil || off != tc.off {
			t.Errorf("resolveModulesOff(%q, %q) = %v, %v; want %v", tc.option, tc.env, off, err, tc.off)
		}
	}
}

func TestRunRejectsUnknownModulesValue(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	err := Run(context.Background(), daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error", Modules: "maybe"}))
	if err == nil || !strings.Contains(err.Error(), "modules") {
		t.Fatalf("Run with --modules=maybe = %v, want a start-up error", err)
	}
}

// seedModuleRecords stores an enabled module whose executable is missing (a
// start attempt marks it error) and a disabled one (host start writes its
// marker).
func seedModuleRecords(t *testing.T, base string) {
	t.Helper()
	st := storetest.OpenAt(t, paths.New(base).DB())
	ps := modulehost.NewStore(st, nil)
	for _, rec := range []modulehost.Record{
		{Name: "echo", Version: "1.0.0", ProtocolVersion: 1, Types: []string{"tool"}, Exec: "run.sh", Enabled: true},
		{Name: "quiet", Version: "1.0.0", ProtocolVersion: 1, Types: []string{"tool"}, Exec: "run.sh"},
	} {
		if err := os.MkdirAll(filepath.Join(paths.New(base).ModulesDir(), rec.Name, rec.Version), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := ps.Upsert(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

// moduleStateAfterRun starts the daemon with modules, then reports the
// stored state of echo and whether the disabled marker of quiet exists.
func moduleStateAfterRun(t *testing.T, modules string) (string, bool) {
	t.Helper()
	base := t.TempDir()
	seedModuleRecords(t, base)
	ctx, cancel := context.WithCancel(context.Background())
	done := startDaemon(t, ctx, Options{BaseDir: base, Listen: "unix", LogLevel: "error", Modules: modules})
	st, err := store.Open(paths.New(base).DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec, ok, err := modulehost.NewStore(st, nil).Get("echo")
	if err != nil || !ok || !rec.Enabled {
		t.Fatalf("echo record = %+v ok=%v err=%v", rec, ok, err)
	}
	_, statErr := os.Stat(filepath.Join(paths.New(base).ModulesDir(), "quiet", "disabled"))
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	return rec.State, statErr == nil
}

// With modules off the daemon starts no managed process and changes no
// record or marker; with modules on the same records are acted on.
func TestRunModulesOffLeavesModulesUntouched(t *testing.T) {
	t.Parallel()
	state, marker := moduleStateAfterRun(t, "off")
	if state != "installed" || marker {
		t.Fatalf("modules off: echo state %q, quiet marker %v; want installed, none", state, marker)
	}
	state, marker = moduleStateAfterRun(t, "")
	if state == "installed" || !marker {
		t.Fatalf("modules on: echo state %q, quiet marker %v; want a start attempt and a marker", state, marker)
	}
}

func TestSchedulerModulesOffRestart(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	path := paths.New(base).DB()
	storetest.Seed(t, path)
	var first string
	for _, mode := range []string{"off", "off", "", ""} {
		ctx, cancel := context.WithCancel(t.Context())
		done := startDaemon(t, ctx, Options{BaseDir: base, runtimeDir: t.TempDir(), Listen: "unix", Modules: mode, LogLevel: "error"})
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var start, end string
		var count int
		err = st.DB.QueryRow("SELECT count(*),min(disabled_at),min(enabled_at) FROM module_disabled_periods WHERE module=''").Scan(&count, &start, &end)
		st.Close()
		if err != nil || count != 1 || start == "" || first != "" && start != first || (end == "") != (mode == "off") {
			t.Fatal(mode, count, start, end, err)
		}
		first = start
	}
}
