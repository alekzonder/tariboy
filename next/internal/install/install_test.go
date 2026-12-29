//go:build linux

package install

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func home(t *testing.T) string {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(h, "base"))
	t.Setenv("TARIBOY_RUNTIME_DIR", filepath.Join(h, "run"))
	unlock, err := Lock()
	must(t, err)
	t.Cleanup(unlock)
	return filepath.Join(h, ".local/lib/tariboy")
}

func TestForeignLinkAndLock(t *testing.T) {
	root := home(t)
	if unlock, err := Lock(); err == nil {
		unlock()
		t.Fatal("second lock acquired")
	}
	bin := filepath.Join(os.Getenv("HOME"), ".local/bin")
	must(t, os.MkdirAll(bin, 0700))
	link := filepath.Join(bin, "tariboyd")
	must(t, os.Symlink("foreign", link))
	if _, err := Apply(t.Context(), Request{Directory: t.TempDir(), Version: "0.900.0"}, &process{}); err == nil {
		t.Fatal("accepted foreign link")
	}
	if dest, _ := os.Readlink(link); dest != "foreign" {
		t.Fatal(dest)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("unexpected installation directory")
	}
}

type process struct {
	cmd    *exec.Cmd
	fail   string
	hidden bool
}

func (p *process) Status(context.Context) (int, string, error) {
	if p.cmd == nil {
		return 0, "", nil
	}
	return p.cmd.Process.Pid, filepath.Base(filepath.Dir(p.cmd.Path)), nil
}

func (p *process) Stop(context.Context) error {
	if p.cmd != nil {
		err := p.cmd.Process.Kill()
		p.cmd.Wait()
		p.cmd = nil
		return err
	}
	return nil
}

func (p *process) Start(_ context.Context, path string) error {
	if p.fail == path {
		return errors.New("startup failed")
	}
	cmd := exec.Command(path, "-test.run=^TestFixtureProcess$")
	cmd.Env = append(os.Environ(), "TEST_FIXTURE_PROCESS=1")
	if p.hidden {
		cmd.Env = append(cmd.Env, "TEST_HIDDEN_ALIAS=1")
	}
	if _, err := cmd.StdinPipe(); err != nil {
		return err
	}
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd = cmd
	var signal [1]byte
	if _, err := io.ReadFull(ready, signal[:]); err != nil || signal[0] != '!' {
		return errors.New("fixture process failed to start")
	}
	return nil
}

const (
	active   = "0.900.2"
	previous = "0.900.1"
	old      = "0.900.0"
)

func fixture(t *testing.T) (string, *process) {
	root := home(t)
	binary, err := os.ReadFile("/proc/self/exe")
	must(t, err)
	s := state{History: []string{active, previous, old}, Checks: map[string]string{}}
	for _, v := range s.History {
		dir := filepath.Join(root, v)
		must(t, os.MkdirAll(dir, 0700))
		for _, name := range []string{"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"} {
			var payload []byte
			if name == "tariboyd" || name == "tariboy-shim" {
				payload = binary
			}
			must(t, os.WriteFile(filepath.Join(dir, name), payload, 0755))
		}
		s.Checks[v], err = digest(dir)
		must(t, err)
	}
	must(t, s.save(root))
	must(t, os.Symlink(active, filepath.Join(root, "current")))
	bin := filepath.Join(os.Getenv("HOME"), ".local/bin")
	must(t, os.MkdirAll(bin, 0700))
	for _, name := range []string{"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"} {
		must(t, os.Symlink(filepath.Join(root, "current", name), filepath.Join(bin, name)))
	}
	p := new(process)
	t.Cleanup(func() { p.Stop(context.Background()) })
	return root, p
}

func TestRestartAndRecovery(t *testing.T) {
	root, p := fixture(t)
	ctx := t.Context()
	path := filepath.Join(root, active, "tariboyd")
	must(t, p.Start(ctx, path))
	initial := p.cmd
	p.fail = filepath.Join(root, previous, "tariboyd")
	if _, err := Apply(ctx, Request{Rollback: true}, p); err == nil {
		t.Fatal("expected startup failure")
	}
	if p.cmd == nil || p.cmd == initial || p.cmd.Path != path {
		t.Fatal("original daemon not restored")
	}
	if v, _ := os.Readlink(filepath.Join(root, "current")); v != active {
		t.Fatal(v)
	}

	must(t, p.Stop(ctx))
	s, err := load(root)
	must(t, err)
	s.Pending = &transaction{Target: previous, Running: true}
	must(t, s.save(root))
	must(t, os.Remove(filepath.Join(root, "current")))
	must(t, os.Symlink(previous, filepath.Join(root, "current")))
	_, err = Apply(ctx, Request{Version: active}, p)
	must(t, err)
	if p.cmd == nil || p.cmd.Path != path {
		t.Fatal("interrupted update left daemon down")
	}
	p.fail = ""
	got, err := Apply(ctx, Request{Rollback: true}, p)
	must(t, err)
	if got != previous || p.cmd.Path != filepath.Join(root, previous, "tariboyd") {
		t.Fatal(got)
	}
}

func TestUnknownProcessAndRetention(t *testing.T) {
	root, p := fixture(t)
	ctx := t.Context()
	must(t, p.Start(ctx, filepath.Join(root, old, "tariboyd")))
	if _, err := Apply(ctx, Request{Rollback: true}, &process{}); err == nil {
		t.Fatal("ignored unknown daemon")
	}
	must(t, p.Stop(ctx))
	alias := filepath.Join(t.TempDir(), "helper")
	must(t, os.Symlink(filepath.Join(root, old, "tariboy-shim"), alias))
	must(t, p.Start(ctx, alias))
	req := Request{Version: active, Cleanup: true, Keep: 1}
	_, err := Apply(ctx, req, &process{})
	must(t, err)
	if _, err := os.Stat(filepath.Join(root, old)); err != nil {
		t.Fatal(err)
	}
	must(t, p.Stop(ctx))
	_, err = Apply(ctx, req, &process{})
	must(t, err)
	if _, err := os.Stat(filepath.Join(root, old)); !os.IsNotExist(err) {
		t.Fatal("unused version retained")
	}
	if _, err := os.Stat(filepath.Join(root, previous)); err != nil {
		t.Fatal(err)
	}
}

type replacingDaemon struct {
	*process
	replace func()
}

func (d replacingDaemon) Stop(ctx context.Context) error {
	d.replace()
	return d.process.Stop(ctx)
}

func TestCurrentReplacedDuringStop(t *testing.T) {
	for _, version := range []string{active, previous} {
		root, p := fixture(t)
		current := filepath.Join(root, "current")
		if version == previous {
			s, err := load(root)
			must(t, err)
			s.Pending = &transaction{Target: previous, Running: true}
			must(t, s.save(root))
			must(t, os.Remove(current))
			must(t, os.Symlink(previous, current))
		}
		must(t, p.Start(t.Context(), filepath.Join(root, version, "tariboyd")))
		d := replacingDaemon{p, func() {
			must(t, os.Remove(current))
			if version == previous {
				must(t, os.WriteFile(current, []byte("foreign"), 0600))
			} else {
				must(t, os.Symlink("foreign", current))
			}
		}}
		_, err := Apply(t.Context(), Request{Rollback: true}, d)
		if err == nil {
			t.Errorf("accepted changed current from %s", version)
		}
		link, _ := os.Readlink(current)
		data, _ := os.ReadFile(current)
		if link != "foreign" && string(data) != "foreign" {
			t.Errorf("overwrote current from %s", version)
		}
	}
}

func TestFixtureProcess(t *testing.T) {
	if os.Getenv("TEST_FIXTURE_PROCESS") != "1" {
		return
	}
	path, err := os.Executable()
	must(t, err)
	if filepath.Base(path) == "tariboyd" {
		unlock, err := LockDaemon()
		must(t, err)
		defer unlock()
	}
	if os.Getenv("TEST_HIDDEN_ALIAS") == "1" {
		if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
			t.Fatal(errno)
		}
	}
	os.Stdout.WriteString("!")
	io.Copy(io.Discard, os.Stdin)
}

func TestHiddenAlias(t *testing.T) {
	for _, name := range []string{"tariboy-shim", "tariboyd"} {
		t.Run(name, func(t *testing.T) {
			root, p := fixture(t)
			path := filepath.Join(root, old, name)
			alias := filepath.Join(t.TempDir(), "helper")
			must(t, os.Symlink(path, alias))
			p.hidden = true
			must(t, p.Start(t.Context(), alias))
			if name == "tariboyd" {
				if _, err := Apply(t.Context(), Request{Rollback: true}, &process{}); err == nil {
					t.Fatal("ignored hidden daemon")
				}
			} else {
				_, err := Apply(t.Context(), Request{Version: active, Cleanup: true, Keep: 2}, &process{})
				must(t, err)
				_, err = os.Stat(path)
				must(t, err)
			}
		})
	}
}

func TestInterruptedCleanupDoesNotBlockSwitch(t *testing.T) {
	root, p := fixture(t)
	dir := filepath.Join(root, old)
	// Simulate an unexpected file arriving after verification. Final rmdir fails.
	must(t, os.WriteFile(filepath.Join(dir, "extra"), nil, 0600))
	if _, err := removeIdle(dir); err == nil {
		t.Fatal("unexpected file removed")
	}
	_, err := Apply(t.Context(), Request{Rollback: true}, p)
	must(t, err)
}

func TestManagedDaemonLock(t *testing.T) {
	root, p := fixture(t)
	alias := filepath.Join(os.Getenv("HOME"), ".local/bin/tariboyd")
	p.hidden = true
	must(t, p.Start(t.Context(), alias))
	for _, version := range []string{active, previous} {
		if release, err := lockDaemon(filepath.Join(root, version, "tariboyd")); err == nil {
			release()
			t.Fatal("second managed daemon allowed")
		}
	}
	dev := filepath.Join(t.TempDir(), "bin", "tariboyd")
	must(t, os.MkdirAll(filepath.Dir(dev), 0700))
	must(t, os.WriteFile(dev, nil, 0700))
	for range 2 {
		release, err := lockDaemon(dev)
		must(t, err)
		defer release()
	}
}

func TestCleanupChecksRunningDaemonAtCurrentVersion(t *testing.T) {
	root, p := fixture(t)
	must(t, p.Start(t.Context(), filepath.Join(root, active, "tariboyd")))
	if _, err := Apply(t.Context(), Request{Version: active, Cleanup: true, Keep: 2}, &process{}); err == nil {
		t.Fatal("cleanup ignored daemon on a different socket")
	}
	_, err := os.Stat(filepath.Join(root, old))
	must(t, err)
}

func TestCleanupProtectsPinnedHelpers(t *testing.T) {
	root, p := fixture(t)
	path := filepath.Join(root, old, "tariboy-mail")
	link := filepath.Join(t.TempDir(), "mail")
	must(t, os.Symlink(path, link))
	req := Request{Version: active, Cleanup: true, Keep: 2, Helpers: []string{link}}
	_, err := Apply(t.Context(), req, p)
	must(t, err)
	_, err = os.Stat(link)
	must(t, err)
}

func TestInvalidInstallationHistory(t *testing.T) {
	root := t.TempDir()
	for _, s := range []state{
		{},
		{History: []string{active}},
		{History: []string{active}, Checks: map[string]string{active: "digest"}, Pending: &transaction{Target: previous}},
	} {
		must(t, s.save(root))
		if _, err := load(root); err == nil {
			t.Fatalf("accepted invalid installation: %+v", s)
		}
	}
	s := state{History: []string{active}}
	for _, req := range []Request{{Rollback: true}, {Version: previous}, {Version: "invalid"}} {
		if _, err := s.selectVersion(t.Context(), req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
	}
}

func TestSourceHistory(t *testing.T) {
	source := "0.931.1+g0123456789abcdef0123456789abcdef01234567"
	for _, bad := range []string{source + "/..", "0.931.1+g123", "0.931.1+g", "../" + source} {
		if validBuild(bad) {
			t.Fatal(bad)
		}
	}
	if !validBuild(source) {
		t.Fatal(source)
	}
	s := state{History: []string{source, "0.931.1"}}
	if _, err := s.selectVersion(t.Context(), Request{Version: "0.930.0"}); err == nil {
		t.Fatal("downgrade")
	}
	if got, err := s.selectVersion(t.Context(), Request{Rollback: true}); err != nil || got != "0.931.1" {
		t.Fatal(got, err)
	}
}

func TestRollbackLeavesLegacyReleaseHistoryReadable(t *testing.T) {
	root := t.TempDir()
	source := active + "+g0123456789abcdef0123456789abcdef01234567"
	s := state{History: []string{active, source, previous}, Checks: map[string]string{active: "a", source: "b", previous: "c"}}
	must(t, s.save(root))
	data, err := os.ReadFile(filepath.Join(root, stateName))
	must(t, err)
	var legacy struct{ History []string }
	must(t, json.Unmarshal(data, &legacy))
	if !slices.Equal(legacy.History, []string{active, previous}) {
		t.Fatal(legacy)
	}
	got, err := load(root)
	must(t, err)
	if !slices.Equal(got.History, s.History) {
		t.Fatal(got)
	}
}

func TestSourceBackupFailureRestartsPreviousDaemon(t *testing.T) {
	root, p := fixture(t)
	path := filepath.Join(root, active, "tariboyd")
	must(t, p.Start(t.Context(), path))
	source := active + "+g0123456789abcdef0123456789abcdef01234567"
	dir := t.TempDir()
	must(t, os.CopyFS(dir, os.DirFS(filepath.Join(root, previous))))
	failure := errors.New("backup failed")
	_, err := Apply(t.Context(), Request{Version: source, SourceDir: dir, Backup: func() error {
		if p.cmd != nil {
			t.Fatal("daemon still running")
		}
		return failure
	}}, p)
	if !errors.Is(err, failure) || p.cmd == nil || p.cmd.Path != path {
		t.Fatal(err)
	}
}
