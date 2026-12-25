package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func loopRuntime(t *testing.T) *Runtime {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "loop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return openLoop(t, Options{BaseDir: t.TempDir(), RuntimeDir: dir, ShimBin: "true", MailBin: "true",
		Environment: []string{"HOME=" + dir, "PATH=" + dir + ":/usr/bin:/bin", "TARIBOY_STUB_HARNESS=/bin/true"}})
}

func openLoop(t *testing.T, o Options) *Runtime {
	t.Helper()
	r, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func recordIterations(t *testing.T, r *Runtime, items ...Iteration) {
	t.Helper()
	ctx := t.Context()
	if err := r.store.Update(ctx, func(tx *sql.Tx) error {
		for _, it := range items {
			if err := iteration.Insert(ctx, tx, it); err != nil {
				return err
			}
			if it.Status != "running" {
				if err := iteration.Update(ctx, tx, &it); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentStopAtomic(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	mailAgent(t, r, nil)
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	recordIterations(t, r, Iteration{ID: "i", Agent: "bob", Status: "running"})
	if _, err := r.Events.Replay(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	updates, stop := r.Events.Subscribe()
	defer stop()
	if _, err := r.store.DB.Exec("CREATE TRIGGER reject_update BEFORE UPDATE ON iterations BEGIN SELECT RAISE(FAIL,'keep iteration'); END"); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Stop(ctx, "bob"); err == nil {
		t.Fatal("stop succeeded without cancellation")
	}
	select {
	case e := <-updates:
		t.Errorf("uncommitted event: %v", e)
	default:
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openLoop(t, r.opts)
	if a, err := r.Agents.Get(ctx, "bob"); err != nil || !a.Running {
		t.Error(a, err)
	}
	if it, err := r.Iterations.Get(ctx, "i"); err != nil || it.Reason != "" || it.Status != "running" {
		t.Error(it, err)
	}
	if events, err := r.Events.Replay(ctx, "test"); err != nil || len(events) != 0 {
		t.Error(events, err)
	}
	if _, err := r.store.DB.Exec("DROP TRIGGER reject_update"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.Agents.Stop(ctx, "bob"); err != nil {
			t.Fatal(err)
		}
	}
	if a, err := r.Agents.Get(ctx, "bob"); err != nil || a.Running {
		t.Error(a, err)
	}
	if it, err := r.Iterations.Get(ctx, "i"); err != nil || it.Reason != "canceled" {
		t.Error(it, err)
	}
	if events, err := r.Events.Replay(ctx, "test"); err != nil || len(events) != 2 || events[0].Name != "core.agent.stopped" || events[1].Name != "core.iteration.canceling" {
		t.Error(events, err)
	}
}

func TestSessionLossStopsAgent(t *testing.T) {
	for _, delivery := range []string{"lost", "unknown", "fresh-fork"} {
		t.Run(delivery, func(t *testing.T) {
			ctx := t.Context()
			r := loopRuntime(t)
			cfg := mailAgent(t, r, nil)
			cfg.Harness, cfg.ExecutionMode, cfg.SessionPolicy = "opencode", "session", "persistent"
			if _, err := r.Agents.Update(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			if err := r.Agents.Start(ctx, "bob"); err != nil {
				t.Fatal(err)
			}
			it := Iteration{ID: "i", Agent: "bob", Status: "running", ExecutionMode: "session", SessionPolicy: "persistent"}
			if delivery == "fresh-fork" {
				it.Forked = true
				it.SessionPolicy = "fresh"
				delivery = "unknown"
			}
			recordIterations(t, r, it)
			if _, err := r.Events.Replay(ctx, "test"); err != nil {
				t.Fatal(err)
			}
			updates, stop := r.Events.Subscribe()
			defer stop()
			it.Status, it.Delivery, it.EndedAt = "failed", delivery, time.Now()
			// Fail the last write after the stop event has been inserted.
			if _, err := r.store.DB.Exec("CREATE TRIGGER reject_finish BEFORE INSERT ON events WHEN NEW.name='core.iteration.finished' BEGIN SELECT RAISE(FAIL,'keep running'); END"); err != nil {
				t.Fatal(err)
			}
			if err := r.Iterations.finish(ctx, it); err == nil {
				t.Fatal("committed without a finish event")
			}
			if a, err := r.Agents.Get(ctx, "bob"); err != nil || !a.Running || a.ResetRequired {
				t.Fatal("partial session update", a, err)
			}
			if events, err := r.Events.Replay(ctx, "test"); err != nil || len(events) != 0 {
				t.Fatal("partial event batch", events, err)
			}
			select {
			case e := <-updates:
				t.Fatal("notified before commit", e)
			default:
			}
			if _, err := r.store.DB.Exec("DROP TRIGGER reject_finish"); err != nil {
				t.Fatal(err)
			}
			if err := r.Iterations.finish(ctx, it); err != nil {
				t.Fatal(err)
			}
			a, err := r.Agents.Get(ctx, "bob")
			if err != nil || a.Running || !a.ResetRequired {
				t.Fatal(a, err)
			}
			events, err := r.Events.Replay(ctx, "test")
			if err != nil || len(events) != 2 {
				t.Fatal(events, err)
			}
			for _, e := range events {
				select {
				case live := <-updates:
					if live.ID != e.ID {
						t.Fatal(live, e)
					}
				default:
					t.Fatal("missing live event", e)
				}
			}
			if events[0].Name != "core.agent.stopped" || string(events[0].Data) != `{"name":"bob"}` || events[1].Name != "core.iteration.finished" {
				t.Fatal(events)
			}
		})
	}
}

func holdShim(t *testing.T, r *Runtime, name, id string) {
	t.Helper()
	dir := r.spec(name, id).IterationDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "shim.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var th Thread
	th.ID, th.Agent, th.IterationID, th.RunID, th.Status = "thread_"+id, name, id, id, "running"
	if err := r.Threads.save(t.Context(), &th); err != nil {
		t.Fatal(err)
	}
	recordIterations(t, r, Iteration{Agent: name, ID: id, ThreadID: th.ID, Status: "running"})
}

func TestExclusiveHistoryPerAgent(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	dir := r.opts.RuntimeDir
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte("#!/bin/sh\nread request\ntouch reading\nread next\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := mailAgent(t, r, nil)
	cfg.Name, cfg.Harness, cfg.ExecutionMode, cfg.SessionPolicy, cfg.CWD = "alice", "opencode", "session", "persistent", dir
	cfg.IntervalSeconds = 60
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	recordIterations(t, r, Iteration{ID: "a", Agent: "alice", Status: "completed", ExecutionMode: "session", Harness: "opencode", SessionID: "native", CWD: dir})
	holdShim(t, r, "bob", "b")
	if err := os.WriteFile(filepath.Join(r.spec("bob", "b").IterationDir, "tools.token"), []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	history, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.Iterations.History(history, "a"); done <- err }()
	for {
		if _, err := os.Stat(filepath.Join(dir, "reading")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatal("history exited before request", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if err := r.Iterations.Cancel(short, "b"); err != nil {
		t.Fatal("cancel blocked by history", err)
	}
	if _, err := r.Iterations.Start(short, "alice"); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal("same-agent launch", err)
	}
	if _, err := r.Iterations.History(short, "a"); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal("overlapping history", err)
	}
	if err := r.Agents.Start(short, "alice"); err != nil {
		t.Fatal(err)
	}
	// Run a complete scheduling pass while the history reader is still blocked.
	r.mu.Lock()
	err := r.Iterations.schedule(short)
	r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := r.Iterations.List(short, "alice"); err != nil || len(rows) != 1 || rows[0].ID != "a" {
		t.Fatal("automatic launch during history", rows, err)
	}
	if err := r.Shutdown(short); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("history unexpectedly succeeded")
		}
	case <-short.Done():
		t.Fatal("shutdown left history blocked")
	}
}

func TestScheduler(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	cfg := mailAgent(t, r, []string{"mail"})
	cfg.IntervalSeconds = 60
	if _, err := r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	recordIterations(t, r, Iteration{ID: "recent", Agent: "bob", Status: "completed", EndedAt: time.Now()})
	poll := func(recovering bool) Iteration {
		t.Helper()
		if recovering {
			if err := r.Threads.poll(ctx, true); err != nil {
				t.Fatal(err)
			}
		} else if err := r.Iterations.schedule(ctx); err != nil {
			t.Fatal(err)
		}
		it, err := r.Iterations.store.Latest(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	if it := poll(false); it.ID != "recent" {
		t.Fatal("before interval", it)
	}
	recordIterations(t, r, Iteration{ID: "old", Agent: "bob", Status: "completed", EndedAt: time.Now().Add(-61 * time.Second)})
	if it := poll(true); it.ID != "old" {
		t.Fatal("launched during recovery", it)
	}
	it := poll(false)
	if it.Trigger != "interval" || it.Status != "running" {
		t.Fatal("after interval", it)
	}
	it.Status, it.EndedAt = "completed", time.Now().Add(-61*time.Second)
	if err := r.Iterations.finish(ctx, it); err != nil {
		t.Fatal(err)
	}
	letters, err := r.Mail.Send(ctx, Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "wake"})
	if err != nil {
		t.Fatal(err)
	}
	if current := poll(true); current.ID != it.ID {
		t.Fatal("mail during recovery", current)
	}
	if current := poll(false); current.Trigger != "mail" || !slices.Equal(current.Letters, []int64{letters[0].ID}) {
		t.Fatal("mail should take precedence", current)
	}
}

func TestPollContinuesAfterAgentError(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	cfg := mailAgent(t, r, nil)
	cfg.Name = "alice"
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.DB.Exec("CREATE TRIGGER reject_alice BEFORE INSERT ON iterations WHEN NEW.agent='alice' BEGIN SELECT RAISE(FAIL,'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		if err := r.Agents.Start(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Mail.Send(ctx, Operator, mailkit.SendParams{To: []string{"agent:alice", "agent:bob"}, Text: "wake"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Iterations.schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, err := r.Iterations.List(ctx, "alice"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := r.Iterations.List(ctx, "bob"); err != nil || len(rows) != 1 || rows[0].Trigger != "mail" {
		t.Fatal(rows, err)
	}
}

func TestRecoveryClosesRestoredToolsOnError(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	cfg := mailAgent(t, r, nil)
	cfg.Name = "alice"
	if _, err := r.Agents.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bob", "alice"} {
		holdShim(t, r, name, name)
	}
	token := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.spec(name, name).IterationDir, "tools.token"), []byte("token"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	token("alice")
	// Leave a stale socket so we can tell whether recovery reached Alice.
	path := r.toolPath("alice")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	if err := r.Start(ctx); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing Bob token", err)
	}
	if len(r.tools) != 0 {
		t.Fatal("partial recovery left active servers")
	}
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(until) {
			t.Fatal("first socket was not recovered and closed")
		}
	}
	token("bob")
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		conn, err := net.DialTimeout("unix", r.toolPath(name), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
}

func TestRemoveBusyAgent(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	mailAgent(t, r, nil)
	recordIterations(t, r, Iteration{ID: "old", Agent: "bob", Status: "completed"})
	holdShim(t, r, "bob", "live")
	letters, err := r.Mail.Send(ctx, Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.agentDir("bob"), "private")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, "bob"); err == nil {
		t.Fatal("removed busy agent")
	}
	if _, err := r.Agents.Get(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "keep" {
		t.Fatal(string(b), err)
	}
	if rows, err := r.Iterations.List(ctx, "bob"); err != nil || len(rows) != 2 || rows[0].ID != "live" || rows[1].ID != "old" {
		t.Fatal(rows, err)
	}
	if inbox, err := r.Mail.List(ctx, "agent:bob", mailkit.ListParams{}); err != nil || len(inbox) != 1 || inbox[0].ID != letters[0].ID {
		t.Fatal(inbox, err)
	}
}

func TestIterationListPage(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	mailAgent(t, r, nil)
	items := make([]Iteration, 101)
	for i := range items {
		items[i] = Iteration{ID: fmt.Sprint(i), Agent: "bob", Status: "completed"}
	}
	recordIterations(t, r, items...)
	first, err := r.Iterations.ListPage(ctx, "bob", "")
	if err != nil || len(first) == 0 || len(first) >= 101 {
		t.Fatal(len(first), err)
	}
	second, err := r.Iterations.ListPage(ctx, "bob", first[len(first)-1].ID)
	if err != nil || len(first)+len(second) != 101 {
		t.Fatal(len(first), len(second), err)
	}
	for i, it := range append(first, second...) {
		if it.ID != fmt.Sprint(100-i) {
			t.Fatalf("position %d: %s", i, it.ID)
		}
	}
}

func TestSessionConflictPausesSchedule(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	cfg := mailAgent(t, r, nil)
	cfg.Harness, cfg.ExecutionMode, cfg.SessionPolicy = "opencode", "session", "persistent"
	cfg.CWD, cfg.IntervalSeconds = t.TempDir(), 1
	a, err := r.Agents.Update(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Start(ctx, a.Name); err != nil {
		t.Fatal(err)
	}
	it := Iteration{ID: "first", Agent: a.Name, Status: "running", ExecutionMode: a.ExecutionMode, SessionPolicy: a.SessionPolicy, Harness: a.Harness, CWD: a.CWD, Digest: a.Digest}
	recordIterations(t, r, it)
	if _, err := r.Agents.Patch(ctx, AgentPatch{Name: a.Name, CWD: new(t.TempDir())}); err != nil {
		t.Fatal(err)
	}
	it.Status, it.Delivery, it.SessionID = "completed", "accepted", "native"
	if err := r.Iterations.finish(ctx, it); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openLoop(t, r.opts)
	paused, err := r.Agents.Get(ctx, a.Name)
	if err != nil || !paused.Running || paused.SessionConflict() != "working directory" {
		t.Fatal(paused, err)
	}
	for range 2 {
		if err := r.Iterations.schedule(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := r.Iterations.List(ctx, a.Name); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	restored, err := r.Agents.Patch(ctx, AgentPatch{Name: a.Name, CWD: &cfg.CWD})
	if err != nil || !restored.Running || restored.SessionConflict() != "" || restored.SessionID != "native" {
		t.Fatal(restored, err)
	}
}

func TestThreadPollFinishesAgentAfterLostShim(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	mailAgent(t, r, nil)
	var th Thread
	th.ID, th.Agent, th.IterationID, th.RunID, th.Status, th.ExecutionMode = "thread_i", "bob", "i", "i", "running", "exec"
	if err := r.Threads.save(ctx, &th); err != nil {
		t.Fatal(err)
	}
	recordIterations(t, r, Iteration{Agent: "bob", ThreadID: th.ID, ID: "i", Status: "running", ExecutionMode: "exec"})
	if err := r.Threads.poll(ctx, false); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.Get(ctx, "i")
	if err != nil || it.Status != "lost" {
		t.Fatal(it, err)
	}
}
