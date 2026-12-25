package core_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "session" || os.Args[1] == shim.TmuxSupervisorMode) {
		if err := shim.Main(os.Args[1:]); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

func iterationOptions(t *testing.T, script string) core.Options {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "iter-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	// Keep the instrumented shim's coverage warning out of the terminal.
	return core.Options{BaseDir: base, RuntimeDir: dir, ShimBin: bin, MailBin: "true", Environment: []string{
		"GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir),
		"HOME=" + dir, "SHELL=/bin/sh", "PATH=" + os.Getenv("PATH"), "TARIBOY_STUB_HARNESS=" + stub,
		"TARIBOY_BASE_DIR=" + base, "TARIBOY_RUNTIME_DIR=" + dir, "TMUX_TMPDIR=" + dir,
	}}
}

func runtimeForIteration(t *testing.T, o core.Options) *core.Runtime {
	t.Helper()
	r, err := core.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

func launchIteration(t *testing.T, r *core.Runtime, interactive bool, timeout int) core.Iteration {
	t.Helper()
	im, err := r.Images.Build(project(t, "hello"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", Interactive: interactive, TimeoutSeconds: timeout}); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil || it.Digest != im.Digest {
		t.Fatal(it, err)
	}
	return it
}

func awaitIteration(t *testing.T, ready func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatal("iteration did not reach expected state")
}

func TestUnifiedExecution(t *testing.T) {
	t.Run("exec", iterationDetachedDeadline)
	t.Run("tmux", iterationReattach)
	t.Run("session", iterationSteerAfterRestart)
	t.Run("cancel during handshake", iterationCancelDuringHandshake)
}

func iterationReattach(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	o := iterationOptions(t, "exec cat")
	ctx := t.Context()
	r := runtimeForIteration(t, o)
	it := launchIteration(t, r, true, 15)
	pid := 0
	for n := range 2 {
		if n == 1 {
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			r = runtimeForIteration(t, o)
			if _, err := r.Iterations.Start(ctx, "bob"); err == nil {
				t.Fatal("duplicate launch")
			}
		}
		awaitIteration(t, func() bool {
			st, err := r.Iterations.Status(ctx, it.ID)
			if err != nil || st.PID == 0 {
				return false
			}
			if pid != 0 && st.PID != pid {
				t.Fatal("harness replaced")
			}
			pid = st.PID
			return true
		})
		if err := r.Iterations.SendKeys(ctx, it.ID, []harnesskit.KeyItem{{Text: "Enter"}, {Key: "Enter"}}); err != nil {
			t.Fatal(err)
		}
		if err := r.Iterations.Send(ctx, it.ID, "hello 世界"); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool {
			screen, err := r.Iterations.Screen(ctx, it.ID)
			return err == nil && strings.Contains(screen, "Enter") && strings.Contains(screen, "hello 世界")
		})
		c, err := r.Iterations.Attach(ctx, it.ID, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := c.Read(make([]byte, 1024)); err != nil {
			t.Fatal(err)
		}
		if err := r.Iterations.Resize(ctx, it.ID, 90, 25); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	cancelAndAwaitIteration(t, r, it.ID)
	if err := r.Iterations.Send(ctx, it.ID, "late"); err == nil {
		t.Fatal("late input")
	}
}

func cancelAndAwaitIteration(t *testing.T, r *core.Runtime, id string) {
	t.Helper()
	ctx := t.Context()
	if err := r.Iterations.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		got, err := r.Iterations.Get(ctx, id)
		return err == nil && got.Status == "canceled"
	})
}

func iterationDetachedDeadline(t *testing.T) {
	o := iterationOptions(t, "cat \"$1\"; exec sleep 15")
	r := runtimeForIteration(t, o)
	ctx := t.Context()
	if _, err := r.Events.Replay(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	it := launchIteration(t, r, false, 2)
	if err := r.Iterations.Send(ctx, it.ID, "exec"); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := r.Iterations.Screen(ctx, it.ID); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		_, err := os.Stat(filepath.Join(o.BaseDir, "agents", "bob", "iterations", it.ID, "result.json"))
		return err == nil
	})
	for range 2 {
		r = runtimeForIteration(t, o)
		awaitIteration(t, func() bool { got, err := r.Iterations.Get(ctx, it.ID); return err == nil && got.Status != "running" })
		rows, err := r.Iterations.List(ctx, "bob")
		if err != nil || len(rows) != 1 || rows[0].ID != it.ID || rows[0].Status != "timeout" {
			t.Fatal(rows, err)
		}
		events, err := r.Events.Replay(ctx, "test")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range events {
			if e.Name == "core.iteration.finished" {
				n++
			}
		}
		if n != 1 {
			t.Fatal(events)
		}
		if logs, err := r.Iterations.Logs(ctx, it.ID, "stdout"); err != nil || len(logs) == 0 {
			t.Fatal(string(logs), err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIterationLost(t *testing.T) {
	o := iterationOptions(t, "exit 0")
	o.ShimBin = "true"
	r := runtimeForIteration(t, o)
	it := launchIteration(t, r, false, 10)
	awaitIteration(t, func() bool {
		got, err := r.Iterations.Get(t.Context(), it.ID)
		return err == nil && got.Status == "lost" && got.Reason != ""
	})
}

func TestIterationCancelAfterExit(t *testing.T) {
	o := iterationOptions(t, "exit 0")
	r := runtimeForIteration(t, o)
	ctx := t.Context()
	it := launchIteration(t, r, false, 5)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		_, err := os.Stat(filepath.Join(o.BaseDir, "agents", "bob", "iterations", it.ID, "result.json"))
		return err == nil
	})
	r, err := core.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { got, err := r.Iterations.Get(ctx, it.ID); return err == nil && got.Status == "completed" })
}

func TestIterationLaunchFailure(t *testing.T) {
	var logs bytes.Buffer
	o := iterationOptions(t, "exit 0")
	o.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	o.Prepare = func(context.Context, core.Agent, string) (map[string]string, error) {
		return nil, errors.New("private credentials")
	}
	r := runtimeForIteration(t, o)
	ctx := t.Context()
	if _, err := r.Images.Build(project(t, "hello"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}); err != nil {
		t.Fatal(err)
	}
	mail, err := r.Mail.Send(ctx, core.Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "input"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		rows, err := r.Iterations.List(ctx, "bob")
		return err == nil && len(rows) == 1 && rows[0].Status == "failed" && len(rows[0].Letters) == 1 && rows[0].Letters[0] == mail[0].ID
	})
	if _, err := r.Mail.Read(ctx, "agent:bob", mail[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "private credentials") {
		t.Fatal("host hook error exposed")
	}
}

func TestLiveGrants(t *testing.T) {
	ctx := t.Context()
	r := runtimeForIteration(t, iterationOptions(t, "exec sleep 12"))
	it := launchIteration(t, r, false, 15)
	defer cancelAndAwaitIteration(t, r, it.ID)
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	a.Capabilities = []string{"mail"}
	if _, err := r.Agents.Update(ctx, a.Config); err != nil {
		t.Fatal(err)
	}
	a.Capabilities = nil
	if saved, err := r.Agents.Update(ctx, a.Config); err != nil || len(saved.Capabilities) != 0 {
		t.Fatal(saved, err)
	}
	a.Capabilities = []string{"other.tool"}
	if _, err := r.Agents.Update(ctx, a.Config); err == nil {
		t.Fatal("granted unrequested tool")
	}
	a.Capabilities = nil
	a.Prompt = "new"
	if saved, err := r.Agents.Update(ctx, a.Config); err != nil || saved.Prompt != "new" {
		t.Fatal(saved, err)
	}
}

func TestRevokeWithoutWorkingDirectory(t *testing.T) {
	ctx := t.Context()
	r := runtimeForIteration(t, iterationOptions(t, "exec sleep 12"))
	if _, err := r.Images.Build(project(t, "prompt"), "test", nil); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "test", Harness: "stub", PermissionMode: "default", CWD: cwd, Capabilities: []string{"mail"}}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	defer cancelAndAwaitIteration(t, r, it.ID)
	if err := os.Rename(cwd, cwd+".old"); err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities = nil
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities = []string{"mail"}
	if _, err := r.Agents.Update(ctx, cfg); err == nil {
		t.Fatal("granted access despite missing working directory")
	}
}

func TestProxyGateStoredAgent(t *testing.T) {
	for _, mode := range []string{"exec", "tmux", "session", ""} {
		t.Run(mode, func(t *testing.T) {
			o := iterationOptions(t, "exit 1")
			o.Environment = append(o.Environment, "PATH="+o.RuntimeDir+":/bin:/usr/bin")
			if err := os.WriteFile(filepath.Join(o.RuntimeDir, "codex"), []byte("#!/bin/sh\nif [ \"$1\" = --help ]; then echo 99.0.0; exit; fi\ntouch \"$HOME/leaked\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			r := runtimeForIteration(t, o)
			ctx := t.Context()
			if _, err := r.Images.Build(project(t, "hello"), "demo", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", PermissionMode: "default", ExecutionMode: mode}); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			url := ""
			o.Prepare = func(context.Context, core.Agent, string) (map[string]string, error) {
				return map[string]string{"TARIBOY_PROXY_URL": url}, nil
			}
			r = runtimeForIteration(t, o)
			if _, err := r.Iterations.Start(ctx, "bob"); err == nil || !strings.Contains(err.Error(), "lease") {
				t.Fatalf("missing lease %v", err)
			}
			url = "http://127.0.0.1:1/secret/v1"
			it, err := r.Iterations.Start(ctx, "bob")
			if mode == "" && it.ExecutionMode != "session" {
				t.Fatal("failed session changed mode", it)
			}
			if err == nil || len(diagnostickit.Public(err)) != 1 || !strings.Contains(err.Error(), "cannot verify proxy route") || strings.Contains(err.Error(), "secret") {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(o.RuntimeDir, "leaked")); !os.IsNotExist(err) {
				t.Fatal("launched")
			}
		})
	}
}

func TestRemoveAgent(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "touch private")
	r := runtimeForIteration(t, o)
	it := launchIteration(t, r, false, 0)
	awaitIteration(t, func() bool {
		got, err := r.Iterations.Get(ctx, it.ID)
		return err == nil && got.Status != "running"
	})
	dir := filepath.Join(o.BaseDir, "agents", "bob")
	if _, err := os.Stat(filepath.Join(dir, "work", "private")); err != nil {
		t.Fatal(err)
	}
	p := mailkit.SendParams{To: []string{"agent:bob"}, Text: "old", Key: "one"}
	if _, err := r.Mail.Send(ctx, core.Operator, p); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("agent files remain", err)
	}
	if _, err := r.Iterations.Get(ctx, it.ID); err == nil {
		t.Error("old iteration readable")
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", CWD: t.TempDir()}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if inbox, err := r.Mail.List(ctx, "agent:bob", mailkit.ListParams{}); err != nil || len(inbox) != 0 {
		t.Fatal(inbox, err)
	}
	p.Text = "new"
	if letters, err := r.Mail.Send(ctx, core.Operator, p); err != nil || len(letters) != 1 || letters[0].Text != "new" {
		t.Fatal(letters, err)
	}
	if err := r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.CWD); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveAgentRetry(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "true")
	blocked := true
	o.RemoveAgent = func(_ context.Context, _ string, cleanup func() error) error {
		if blocked {
			return os.ErrPermission
		}
		return cleanup()
	}
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "hello"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	cfg := core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default"}
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, "bob"); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, cfg); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	blocked = false
	r = runtimeForIteration(t, o)
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, cfg); err == nil {
		t.Fatal("duplicate live agent")
	}
}
