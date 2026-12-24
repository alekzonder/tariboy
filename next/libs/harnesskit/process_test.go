package harnesskit

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func processFixture(t *testing.T, name, mode, body string) Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	prompt := filepath.Join(dir, "initial prompt")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prompt, []byte("初 $(false)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return Config{Harness: name, Mode: mode, CWD: dir, PromptPath: prompt, Env: []string{"HOME=" + dir, "PATH=" + dir + ":/usr/bin:/bin", "LANG=C.UTF-8", "TARIBOY_STUB_HARNESS=" + path}}
}

func startProcess(t *testing.T, c Config) Harness {
	t.Helper()
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	if err = h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e := <-h.Events(); e.Kind != "started" || h.Status().PID < 1 {
		t.Fatal(e, h.Status())
	}
	return h
}

func TestProcess(t *testing.T) {
	c := processFixture(t, "codex", "exec", "pwd; cat; echo error >&2; exit 23")
	var out, stderr bytes.Buffer
	c.Stdout, c.Stderr = &out, &stderr
	lease, err := os.CreateTemp(t.TempDir(), "lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	c.StartupLease = lease
	h := startProcess(t, c)
	caps := h.Capabilities()
	if caps.Mode != "exec" || len(caps.Modes) == 0 {
		t.Fatal(caps)
	}
	caps.Modes[0] = "changed"
	if h.Capabilities().Modes[0] == "changed" {
		t.Fatal("capabilities share mutable state")
	}
	if history, err := h.History(t.Context()); err != ErrUnsupported || history != nil || h.Respond("id", "deny") != ErrUnsupported {
		t.Fatal(history, err)
	}
	if h.Send("ignored") != ErrUnsupported || h.SendKeys(nil) != ErrUnsupported {
		t.Fatal("exec input")
	}
	if e := <-h.Events(); e.Kind != "exited" || h.Status().ExitCode != 23 {
		t.Fatal(e, h.Status())
	}
	if out.String() != c.CWD+"\n初 $(false)\n" || stderr.String() != "error\n" {
		t.Fatal(out.String(), stderr.String())
	}
	pid, _ := os.ReadFile(lease.Name())
	if strings.TrimSpace(string(pid)) != strconv.Itoa(h.Status().PID) {
		t.Fatal(string(pid))
	}
}
func TestProcessCancel(t *testing.T) {
	h := startProcess(t, processFixture(t, "stub", "exec", "sleep 60"))
	if h.Cancel() != nil || h.Close() != nil || h.Close() != nil || h.Status().State != "closed" {
		t.Fatal(h.Status())
	}
}
func TestTerminal(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", `cat "$1"
 stty raw -echo
 printf '\033[?2004hREADY'
 cat >input`)
	h := startProcess(t, c)
	waitFor(t, func() bool {
		scr, _ := h.Screen()
		return strings.Contains(scr, "READY") && strings.Contains(scr, "初 $(false)")
	})
	a, err := h.Attach(90, 30)
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.Attach(100, 31)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if h.Resize(120, 33) != nil || a.Close() != nil || h.Resize(80, 24) != nil {
		t.Fatal("resize")
	}
	if err = h.SendKeys([]KeyItem{{Text: "unexpected"}, {Key: "Enetr"}, {Key: "Enter"}}); err != ErrInvalid {
		t.Fatal("invalid batch", err)
	}
	if err = h.SendKeys([]KeyItem{{Text: "Enter"}, {Key: "Enter"}, {Key: "C-c"}, {Key: "C-d"}}); err != nil {
		t.Fatal(err)
	}
	if err = h.Send("single"); err != nil {
		t.Fatal(err)
	}
	if err = h.Send("  Δ\n雪 "); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(c.CWD, "input"))
		return string(data) == "\x1b[200~Enter\x1b[201~\r\x03\x04"+
			"\x1b[200~single\x1b[201~\r\x1b[200~  Δ\n雪 \x1b[201~\r"
	})
	if h.Cancel() != nil || h.Close() != nil || h.Send("late") != ErrClosed {
		t.Fatal(h.Status())
	}
}
func TestTerminalRawPaste(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", "stty raw -echo; echo READY; cat >input")
	h := startProcess(t, c)
	waitFor(t, func() bool {
		scr, _ := h.Screen()
		return strings.Contains(scr, "READY")
	})
	if err := h.Send("single"); err != nil {
		t.Fatal(err)
	}
	if err := h.SendKeys([]KeyItem{{Text: "Enter"}, {Key: "Enter"}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(c.CWD, "input"))
		return string(data) == "single\rEnter\r"
	})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timeout")
}
func TestRoute(t *testing.T) {
	for _, mode := range []string{"exec", "tmux"} {
		c := processFixture(t, "codex", mode, `if [ "$1" = --version ]; then echo "codex-cli 0.178.0-beta"; else touch leaked; fi`)
		c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/test/v1"}
		if _, err := Preflight(context.Background(), c); err == nil {
			t.Fatal("unverified")
		}
		h, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		if h.Start(t.Context()) == nil {
			t.Fatal("launched")
		}
		if _, err = os.Stat(filepath.Join(c.CWD, "leaked")); !os.IsNotExist(err) {
			t.Fatal("prompt sent")
		}
	}
}

func TestTerminalExit(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", `echo "$PWD"; cat "$1"; exit 24`)
	c.Tmux = &TerminalConfig{LogPath: filepath.Join(c.CWD, "pane '#{pane_id}.log")}
	h := startProcess(t, c)
	select {
	case <-h.Events():
	case <-time.After(4 * time.Second):
		t.Fatal("did not exit")
	}
	if h.Status().ExitCode != 24 {
		t.Fatal(h.Status())
	}
	out, err := os.ReadFile(c.Tmux.LogPath)
	if err != nil || !strings.Contains(string(out), "初 $(false)") || !strings.Contains(string(out), c.CWD) {
		t.Fatal(err, string(out))
	}
}

func TestProcessCancelledDuringPreflight(t *testing.T) {
	c := processFixture(t, "codex", "exec", `if [ "$1" = --version ]; then touch waiting; sleep 60; echo 0.178.0; else touch leaked; fi`)
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/test/v1"}
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- h.Start(t.Context()) }()
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(c.CWD, "waiting")); return err == nil })
	h.Cancel()
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("started")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
	if _, err = os.Stat(filepath.Join(c.CWD, "leaked")); !os.IsNotExist(err) {
		t.Fatal("prompt sent")
	}
}

func TestRouteFlags(t *testing.T) {
	for _, name := range []string{"claude", "codex", "opencode"} {
		for _, mode := range []string{"exec", "tmux"} {
			t.Run(name+"-"+mode, func(t *testing.T) {
				if mode == "tmux" {
					if _, err := exec.LookPath("tmux"); err != nil {
						t.Skip(err)
					}
				}
				c := processFixture(t, name, mode, `if [ "$1" = --version ]; then echo "$VERSION"; exit; fi
 printf '%s\n' "$@" >args
 env >environment
 if ! test -t 0; then cat >message; fi`)
				c.Env = append(c.Env, "VERSION="+map[string]string{"opencode": "opencode v2.5.1", "claude": "2.1.346 (Claude Code)", "codex": "codex-cli 0.178.0"}[name], "OPENCODE_CONFIG_CONTENT=secret", "ANTHROPIC_API_KEY=secret", "OPENAI_API_KEY=secret", "CLAUDE_CODE_OAUTH_TOKEN=secret")
				c.Model = "custom-model"
				if name != "opencode" {
					c.Effort = "custom-effort"
				}
				c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/test/v1"}
				h := startProcess(t, c)
				for range h.Events() {
				}
				args, _ := os.ReadFile(filepath.Join(c.CWD, "args"))
				env, _ := os.ReadFile(filepath.Join(c.CWD, "environment"))
				msg, _ := os.ReadFile(filepath.Join(c.CWD, "message"))
				if bytes.Contains(env, []byte("secret")) || !strings.Contains(string(args)+string(env), "/test") || !strings.Contains(string(args)+string(env), c.Model) || !strings.Contains(string(args), c.Effort) || !strings.Contains(string(args)+string(msg), "初 $(false)") {
					t.Fatal("bad launch", h.Status())
				}
				if name == "opencode" && mode == "tmux" && (strings.Contains(string(args), "--model") || !strings.Contains(string(args), "--prompt") || !strings.Contains(string(env), "tariboy/custom-model")) {
					t.Fatal("bad opencode TUI flags")
				}
			})
		}
	}
}

func TestDiscoverModelsTimeout(t *testing.T) {
	c := processFixture(t, "opencode", "exec", "sleep 4 & exit 0")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	bin, _ := c.Executable()
	caps, _ := Catalog("opencode", "exec")
	start := time.Now()
	if openCodeModels(ctx, c, bin, &caps) == nil || time.Since(start) > time.Second {
		t.Fatal("discovery blocked on descendant stdout")
	}
}

func TestTerminalOpenCodeNative(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "opencode", "tmux", `printf '%s\n' "$@" >args; printf '%s' "$OPENCODE_CONFIG_CONTENT" >config`)
	c.Model = "custom/manual"
	c.Env = append(c.Env, `OPENCODE_CONFIG_CONTENT={"theme":"custom","model":"old"}`)
	h := startProcess(t, c)
	for range h.Events() {
	}
	args, _ := os.ReadFile(filepath.Join(c.CWD, "args"))
	config, _ := os.ReadFile(filepath.Join(c.CWD, "config"))
	if string(config) != `{"model":"custom/manual","theme":"custom"}` || strings.Contains(string(args), "--model") || !strings.Contains(string(args), "--standalone") {
		t.Fatal("did not preserve native settings and requested model")
	}
}

func TestTerminalCancelStopsChild(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", `trap '' HUP TERM
 echo READY
 sleep 0.4
 touch leaked`)
	h := startProcess(t, c)
	waitFor(t, func() bool { scr, _ := h.Screen(); return strings.Contains(scr, "READY") })
	h.Close()
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(c.CWD, "leaked")); !os.IsNotExist(err) {
		t.Fatal("child survived close")
	}
}

func TestTerminalExitStopsBackgroundChild(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", `trap '' HUP TERM
 (sleep 0.4; touch leaked) &
 exit 23`)
	h := startProcess(t, c)
	for range h.Events() {
	}
	h.Close()
	if h.Status().ExitCode != 23 {
		t.Fatal(h.Status())
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(c.CWD, "leaked")); !os.IsNotExist(err) {
		t.Fatal("background child survived normal exit")
	}
}

func TestTerminalSupervisor(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", `test -z "$SUPERVISOR" && cat "$1" >message && exit 42`)
	exited := make(chan struct{})
	c.Tmux = &TerminalConfig{Session: "test", Supervisor: []string{"/bin/sh", "-c", `test "$SUPERVISOR" = test || exit 1; unset SUPERVISOR; "$@"; echo $? >status`, "supervisor"}, Env: []string{"SUPERVISOR=test"}, Exited: exited, ExitCode: func() (int, error) {
		b, err := os.ReadFile(filepath.Join(c.CWD, "status"))
		if err != nil {
			return -1, err
		}
		return strconv.Atoi(strings.TrimSpace(string(b)))
	}}
	h := startProcess(t, c)
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(c.CWD, "status")); return err == nil })
	close(exited)
	for range h.Events() {
	}
	if h.Status().ExitCode != 42 {
		t.Fatal(h.Status())
	}
}

func TestRouteProvider(t *testing.T) {
	c := processFixture(t, "codex", "exec", "echo codex-cli 0.178.0")
	c.Proxy = &Proxy{Provider: "anthropic", BaseURL: "http://127.0.0.1:4567/test/v1"}
	if _, err := Preflight(t.Context(), c); err != ErrUnsupported {
		t.Fatal(err)
	}
	c.Proxy.Provider = "openai"
	if caps, err := Preflight(t.Context(), c); err != nil || caps.Proxy != Supported || caps.Version != "0.178.0" {
		t.Fatal(caps, err)
	}
}

func TestTerminalSupervisorOutlivesOwner(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip(err)
	}
	c := processFixture(t, "stub", "tmux", "exit 0")
	c.Tmux = &TerminalConfig{Session: "orphan", Supervisor: []string{"/bin/sh", "-c", `exec "$@"`, "supervisor"}, ExitCode: func() (int, error) { return 0, nil }}
	// Simulate a host crash between launch and wait. The supervisor still exits.
	term, _, err := startTerminal(t.Context(), c, []string{"/bin/true"}, c.Env)
	if err != nil {
		t.Fatal(err)
	}
	defer term.close()
	waitFor(t, func() bool { _, err := term.call(t.Context(), "", "has-session"); return err != nil })
}

func TestClaudeProcessSessionID(t *testing.T) {
	for _, mode := range []string{"exec", "tmux"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := exec.LookPath("tmux"); mode == "tmux" && err != nil {
				t.Skip(err)
			}
			c := processFixture(t, "claude", mode, `while [ "$#" -gt 1 ]; do
if [ "$1" = --session-id ]; then echo "$2" >> ids; exit; fi
shift
done`)
			var ids []string
			for range 2 {
				h := startProcess(t, c)
				<-h.Events()
				ids = append(ids, h.Status().SessionID)
			}
			b, err := os.ReadFile(filepath.Join(c.CWD, "ids"))
			if err != nil || ids[0] == ids[1] || !claudeID.MatchString(ids[0]) || !claudeID.MatchString(ids[1]) || string(b) != strings.Join(ids, "\n")+"\n" {
				t.Fatalf("status %q, arguments %q, error %v", ids, b, err)
			}
		})
	}
}

func TestConfiguredCatalog(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := processFixture(t, "agent", "exec", "exit 0")
	c.Harness = "cursor"
	c.Env = append([]string{"PATH=" + t.TempDir()}, c.Env...)
	caps, err := c.Catalog()
	bin, lookupErr := c.Executable()
	if err != nil || !caps.Installed || lookupErr != nil || bin != filepath.Join(c.CWD, "agent") {
		t.Fatal(caps, err, bin, lookupErr)
	}
	c.Env = append(c.Env, "PATH=")
	if caps, err = c.Catalog(); err != nil || caps.Installed {
		t.Fatal(caps, err)
	}
}

func TestConcurrentStartupCapabilities(t *testing.T) {
	c := processFixture(t, "codex", "exec", `if [ "$1" = --version ]; then echo "codex-cli 0.178.0"; fi`)
	c.PermissionMode = "deny"
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	started := make(chan error, 1)
	go func() { started <- h.Start(t.Context()) }()
	for {
		select {
		case err := <-started:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			_ = h.Capabilities()
		}
	}
}
