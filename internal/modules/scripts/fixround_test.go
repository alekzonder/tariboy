package scripts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// A launch the core cannot build fails the run with the cause in its log, as
// the daemon's secrets failure did: the letter's log_path and the log read
// show it.
func TestRuntimeLaunchFailedWritesTheCauseIntoTheLog(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.core.setRuntimeErr("worker", &modkit.CoreError{Status: 422, Code: modproto.CodeLaunchFailed,
		Msg: "load agent secrets: no such table: secrets", Details: map[string]any{"agent_dir": h.agentDir}})
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunFailed })
	wantLog := filepath.Join(h.agentDir, "scripts", r.ID+".log")
	if r.LogPath != wantLog || r.ExitCode != nil {
		t.Fatalf("run = %#v, want failed with log %q", r, wantLog)
	}
	const line = "error: load agent secrets: no such table: secrets\n"
	if got, err := s.LogScriptRun("worker", r.ID); err != nil || got != line {
		t.Fatalf("log = %q err=%v, want %q", got, err, line)
	}
	if n := h.outboxCount(t, r.ID); n != 1 {
		t.Fatalf("outbox rows = %d, want 1", n)
	}
	letters := h.letters(t)
	if len(letters) != 1 || letters[0]["log_path"] != wantLog || letters[0]["status"] != RunFailed {
		t.Fatalf("letters = %#v", letters)
	}
}

// The core's own 503 is no answer about the agent: the run stays pending.
func TestRuntimeCoreUnavailableLeavesTheRunPending(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.core.setRuntimeErr("worker", &modkit.CoreError{Status: 503, Code: "unavailable", Msg: "agent runtime is unavailable"})
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(5*time.Second, func() bool { return h.core.countCalls("Runtime worker") >= 3 }) {
		t.Fatal("the runtime request was not retried")
	}
	if got, err := h.st.GetRun("worker", r.ID); err != nil || got.Status != RunPending {
		t.Fatalf("run = %#v err=%v, want pending", got, err)
	}
	if n := h.outboxCount(t, r.ID); n != 0 {
		t.Fatalf("outbox rows = %d, want none", n)
	}
}

// Start on a stopped supervisor does no adoption or recovery work.
func TestStartAfterStopDoesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, run, err := h.st.CreateOnce("worker", CreateOnce{Name: "x", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := h.st.ClaimRun("worker", run.ID, modkit.FormatTime(time.Now()), filepath.Join(h.agentDir, "scripts", run.ID+".log")); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	s := h.supervisor()
	s.Stop(modproto.StopReasonStop)
	if err := s.Start(context.Background()); !errors.Is(err, ErrStopping) {
		t.Fatalf("Start err = %v, want ErrStopping", err)
	}
	if got, _ := h.st.GetRun("worker", run.ID); got.Status != RunRunning {
		t.Fatalf("run = %#v, want untouched", got)
	}
	if h.results.Load() != 0 {
		t.Fatal("OnResult called by a refused Start")
	}
}

// When the Start context ends without Stop, nothing executes rows any more,
// so the operations that would create or change them refuse.
func TestContextEndWithoutStopRefusesChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	<-done // the loop has seen the end of the context
	if _, _, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "d", Command: "true"}); !errors.Is(err, ErrStopping) {
		t.Fatalf("RunOnce err = %v, want ErrStopping", err)
	}
	if err := s.CancelScriptTarget("worker", "x"); !errors.Is(err, ErrStopping) {
		t.Fatalf("CancelScriptTarget err = %v", err)
	}
	if defs, _ := h.st.ListDefinitions("worker"); len(defs) != 0 {
		t.Fatalf("definitions created after the end: %#v", defs)
	}
}

// The scripts directory swapped for a symlink between the check and the open
// is refused: the opened directory must be the one that was checked.
func TestOpenScriptLogTOCTOU(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	run := finishedRunWithLog(t, h, []byte("mine"))
	root := filepath.Dir(run.LogPath)
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, filepath.Base(run.LogPath)), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.beforeLogRootOpen = func() {
		if err := os.Rename(root, root+".moved"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(elsewhere, root); err != nil {
			t.Error(err)
		}
	}
	got, err := s.LogScriptRun("worker", run.ID)
	if err == nil || got != "" || strings.Contains(got, "secret") {
		t.Fatalf("log = %q err=%v, want a refusal", got, err)
	}
	if err.Error() != "script log is not a regular owner-only file" {
		t.Fatalf("err = %v", err)
	}
}
