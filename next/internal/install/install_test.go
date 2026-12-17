//go:build linux

package install

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	cmd  *exec.Cmd
	fail string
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
	cmd := exec.Command(path, "60")
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd = cmd
	return nil
}

const (
	active   = "0.900.2"
	previous = "0.900.1"
	old      = "0.900.0"
)

func fixture(t *testing.T) (string, *process) {
	root := home(t)
	sleep, err := os.ReadFile("/bin/sleep")
	must(t, err)
	s := state{History: []string{active, previous, old}, Checks: map[string]string{}}
	for _, v := range s.History {
		dir := filepath.Join(root, v)
		must(t, os.MkdirAll(dir, 0700))
		for _, name := range []string{"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"} {
			must(t, os.WriteFile(filepath.Join(dir, name), sleep, 0755))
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

func TestHiddenAlias(t *testing.T) {
	if os.Getenv("TEST_HIDDEN_ALIAS") == "1" {
		if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
			t.Fatal(errno)
		}
		os.Stdout.WriteString("!")
		io.Copy(io.Discard, os.Stdin)
		return
	}
	for _, name := range []string{"tariboy-shim", "tariboyd"} {
		t.Run(name, func(t *testing.T) {
			root, _ := fixture(t)
			path := filepath.Join(root, old, name)
			binary, err := os.ReadFile("/proc/self/exe")
			must(t, err)
			must(t, os.WriteFile(path, binary, 0755))
			s, err := load(root)
			must(t, err)
			s.Checks[old], err = digest(filepath.Dir(path))
			must(t, err)
			must(t, s.save(root))
			alias := filepath.Join(t.TempDir(), "helper")
			must(t, os.Symlink(path, alias))
			cmd := exec.Command(alias, "-test.run=^TestHiddenAlias$")
			cmd.Env = append(os.Environ(), "TEST_HIDDEN_ALIAS=1")
			input, err := cmd.StdinPipe()
			must(t, err)
			output, err := cmd.StdoutPipe()
			must(t, err)
			must(t, cmd.Start())
			defer func() { input.Close(); cmd.Wait() }()
			_, err = io.ReadFull(output, make([]byte, 1))
			must(t, err)
			if name == "tariboyd" {
				if _, err := Apply(t.Context(), Request{Rollback: true}, &process{}); err == nil {
					t.Fatal("ignored hidden daemon")
				}
			} else {
				must(t, s.cleanup(root, 2))
				_, err = os.Stat(path)
				must(t, err)
			}
		})
	}
}
