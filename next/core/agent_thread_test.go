package core_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestAgentThreadPolicy(t *testing.T) {
	for _, policy := range []string{"fresh", "persistent"} {
		t.Run(policy, func(t *testing.T) {
			ctx := t.Context()
			r := runtimeForIteration(t, iterationOptions(t, "echo $TARIBOY_THREAD_ID"))
			if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
				t.Fatal(err)
			}
			_, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", SessionPolicy: policy})
			if err != nil {
				t.Fatal(err)
			}
			run := func() string {
				it, err := r.Iterations.Start(ctx, "bob")
				if err != nil {
					t.Fatal(err)
				}
				awaitIteration(t, func() bool { done, e := r.Iterations.Get(ctx, it.ID); return e == nil && done.Status == "completed" })
				list, err := r.Threads.List(ctx, "")
				if err != nil || len(list) == 0 {
					t.Fatal("missing thread", list, err)
				}
				out, err := r.Iterations.Logs(ctx, it.ID, "stdout")
				if err != nil || string(out) != list[0].ID+"\n" {
					t.Fatal(string(out), err)
				}
				return list[0].ID
			}
			first, second := run(), run()
			if (first == second) != (policy == "persistent") {
				t.Fatal(first, second)
			}
			if policy == "persistent" {
				if err := r.Agents.ResetSession(ctx, "bob"); err != nil {
					t.Fatal(err)
				}
				if run() == first {
					t.Fatal("reset reused context")
				}
			}
			if err := r.Agents.Remove(ctx, "bob"); err != nil {
				t.Fatal(err)
			}
			if list, err := r.Threads.List(ctx, ""); err != nil || len(list) != 0 {
				t.Fatal(list, err)
			}
		})
	}
}

func TestNativeThreadFork(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exit 1")
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin", "COMPLETE_TURN=1")
	cwd := t.TempDir()
	r := runtimeForIteration(t, o)
	if _, err := r.Images.Build(project(t, "role"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	_, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "codex", PermissionMode: "default", SessionPolicy: "persistent", CWD: cwd, TimeoutSeconds: 6})
	if err != nil {
		t.Fatal(err)
	}
	done := func(id string) {
		awaitIteration(t, func() bool { it, e := r.Iterations.Get(ctx, id); return e == nil && it.Status == "completed" })
	}
	first, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	done(first.ID)
	if err := r.Agents.ResetSession(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	second, err := r.Iterations.Start(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	done(second.ID)
	if _, err := r.Iterations.StartInThread(ctx, "bob", "stale", first.ThreadID); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
	fork, err := r.Threads.Fork(ctx, first.ThreadID, "continue")
	if err != nil || fork.ID == first.ThreadID || fork.ID == second.ThreadID || fork.ParentThreadID != first.ThreadID {
		t.Fatal(fork, err)
	}
	done(fork.IterationID)
	next, err := r.Iterations.Start(ctx, "bob")
	if err != nil || next.ThreadID != fork.ID || next.SessionID != "fork-id1" {
		t.Fatal(next, err)
	}
	done(next.ID)
	name, ids, err := r.Threads.Accounting(ctx, fork.ID)
	if err != nil || name != "bob" || len(ids) != 2 || ids[0] != fork.IterationID || ids[1] != next.ID {
		t.Fatal(name, ids, err)
	}
	original, err := r.Threads.Get(ctx, first.ThreadID)
	if err != nil || original.SessionID != "id1" || original.IterationID != first.ID {
		t.Fatal(original, err)
	}
	th, err := r.Threads.Create(ctx, core.ThreadConfig{Harness: "codex", CWD: cwd, PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Threads.Send(ctx, th.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { cur, e := r.Threads.Get(ctx, th.ID); return e == nil && cur.Status == "ready" })
	other, err := r.Threads.Fork(ctx, th.ID, "")
	if err != nil || other.Agent != "" || other.IterationID != "" || other.SessionID != "fork-id1" || other.ID == th.ID {
		t.Fatal(other, err)
	}
	if err = r.Threads.Remove(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
}
