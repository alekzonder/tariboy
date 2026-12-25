package core_test

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func newProcessThread(t *testing.T, r *core.Runtime, mode string) core.Thread {
	t.Helper()
	th, err := r.Threads.Create(t.Context(), core.ThreadConfig{CWD: t.TempDir(), Harness: "stub", PermissionMode: "default", ExecutionMode: mode})
	if err != nil || th.Status != "new" || th.RunID != "" || th.ExecutionMode != mode {
		t.Fatal(th, err)
	}
	return th
}

func TestThreadExec(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "cat \"$1\"")
	r := runtimeForIteration(t, o)
	th := newProcessThread(t, r, "exec")
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "bad", RunID: "old"}); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	if err := r.Threads.Send(ctx, th.ID, "first"); err != nil {
		t.Fatal(err)
	}
	var last string
	check := func(expected string) {
		t.Helper()
		awaitIteration(t, func() bool {
			got, err := r.Threads.Get(ctx, th.ID)
			if err != nil || got.Status != "completed" {
				return false
			}
			if got.ExitCode == nil || *got.ExitCode != 0 || got.LastRunID == last || got.RunID != "" {
				t.Fatal(got)
			}
			last = got.LastRunID
			return true
		})
		if data, err := r.Threads.Logs(ctx, th.ID, "stdout"); err != nil || string(data) != expected {
			t.Fatal(string(data), err)
		}
		if out, err := r.Threads.Output(ctx, th.ID); err != nil || out.ID != th.ID || !strings.Contains(out.Text, expected) || len(out.Events) != 0 {
			t.Fatal(out, err)
		}
		if _, err := r.Threads.History(ctx, th.ID); !errors.Is(err, harnesskit.ErrUnsupported) {
			t.Fatal(err)
		}
		if err := r.Threads.Send(ctx, th.ID, "late"); !errors.Is(err, harnesskit.ErrBusy) {
			t.Fatal(err)
		}
	}
	check("first")
	if _, err := r.Threads.Start(ctx, th.ID, "second"); err != nil {
		t.Fatal(err)
	}
	check("second")
	if agents, err := r.Agents.List(ctx); err != nil || len(agents) != 0 {
		t.Fatal(agents, err)
	}
	if list, err := r.Iterations.List(ctx, ""); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestThreadTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	ctx := t.Context()
	o := iterationOptions(t, "echo started; exec cat")
	r := runtimeForIteration(t, o)
	th := newProcessThread(t, r, "tmux")
	if err := r.Threads.Send(ctx, th.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Threads.Cancel(ctx, th.ID) }()
	awaitIteration(t, func() bool {
		got, err := r.Threads.Get(ctx, th.ID)
		if err != nil || got.Status != "running" {
			return false
		}
		th = got
		data, err := r.Threads.Logs(ctx, th.ID, "stdout")
		return err == nil && strings.Contains(string(data), "started")
	})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if _, err := r.Threads.Start(ctx, th.ID, "duplicate"); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	for _, run := range []string{"", "stale"} {
		if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, RunID: run, Text: "late"}); !errors.Is(err, harnesskit.ErrBusy) {
			t.Fatal(err)
		}
		if err := r.Threads.SendKeys(ctx, th.ID, run, []harnesskit.KeyItem{{Text: "late"}}); !errors.Is(err, harnesskit.ErrBusy) {
			t.Fatal(err)
		}
	}
	if _, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, RunID: th.RunID, Text: "accepted"}); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		text, err := r.Threads.Screen(ctx, th.ID, th.RunID)
		return err == nil && strings.Contains(text, "accepted") && !strings.Contains(text, "late")
	})
	if err := r.Threads.CancelTurn(ctx, th.ID, "stale", ""); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	if err := r.Threads.CancelTurn(ctx, th.ID, th.RunID, ""); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		got, err := r.Threads.Get(ctx, th.ID)
		return err == nil && got.Status == "canceled" && got.LastRunID == th.RunID
	})
}

func TestThreadProcessProxyFailure(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "echo unexpected")
	var route string
	o.PrepareThreadMode = func(_ context.Context, id, run, harness, mode string) (string, error) {
		route = harness + "/" + mode
		return "", errors.New("private")
	}
	r := runtimeForIteration(t, o)
	th := newProcessThread(t, r, "exec")
	if err := r.Threads.Send(ctx, th.ID, "hello"); err == nil || strings.Contains(err.Error(), "private") || route != "stub/exec" {
		t.Fatal(route, err)
	}
	got, err := r.Threads.Get(ctx, th.ID)
	if err != nil || got.RunID != "" || got.Status != "failed" {
		t.Fatal(got, err)
	}
}
