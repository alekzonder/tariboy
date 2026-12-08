package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Review Focus 2: a run survives a handoff stop, the next supervisor adopts it
// and records its true exit code, and exactly one letter goes out.
func TestScriptRunSurvivesHandoffWithExitCode(t *testing.T) {
	t.Parallel()
	for _, code := range []int{0, 7} {
		t.Run("exit_"+strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			release := filepath.Join(t.TempDir(), "release")
			first := h.start(t)
			run := h.runUntilLogged(t, first,
				`echo before; while [ ! -e "`+release+`" ]; do sleep 0.05; done; echo after; exit `+strconv.Itoa(code), "before")

			first.Stop(modproto.StopReasonHandoff)
			if got, err := h.st.GetRun("worker", run.ID); err != nil || got.Status != RunRunning {
				t.Fatalf("run after handoff stop = %#v err=%v, want running", got, err)
			}
			if !groupAlive(*run.PID) {
				t.Fatal("handoff stop ended the script")
			}

			h.start(t)
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			want := RunSucceeded
			if code != 0 {
				want = RunFailed
			}
			got := h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == want })
			if got.ExitCode == nil || *got.ExitCode != code {
				t.Fatalf("run = %#v, want exit code %d", got, code)
			}
			if out, _ := os.ReadFile(run.LogPath); !strings.Contains(string(out), "before\n") || !strings.Contains(string(out), "after\n") {
				t.Fatalf("log = %q, want output from before and after the handoff", out)
			}
			results := h.letters(t)
			if len(results) != 1 || results[0]["run_id"] != run.ID || results[0]["status"] != want || results[0]["exit_code"] != float64(code) {
				t.Fatalf("script.result letters = %#v, want one %s with exit code %d", results, want, code)
			}
		})
	}
}

// A run started before the upgrade by tariboy-shim __script-run is adopted
// through its state file and pid alone: the executable name plays no part.
func TestRunStartedByAnotherExecutableIsAdopted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	release := filepath.Join(t.TempDir(), "release")
	_, run, err := h.st.CreateOnce("worker", CreateOnce{Name: "old", Description: "test", Command: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.agentDir, "scripts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, run.ID+".log")
	if claimed, err := h.st.ClaimRun("worker", run.ID, modkit.FormatTime(time.Now()), logPath); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	// The wrapper runs under a different executable path, as the shim did.
	shim := filepath.Join(t.TempDir(), "tariboy-shim")
	if err := os.Symlink(os.Args[0], shim); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	state, err := scriptproto.CreateState(scriptproto.StatePath(logPath))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shim, scriptproto.ScriptRunMode, "--", "sh", "-c", `while [ ! -e "`+release+`" ]; do sleep 0.05; done; exit 5`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = logFile, logFile, []*os.File{state}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	state.Close()
	logFile.Close()
	h.track(cmd.Process.Pid)
	waited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(waited) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-waited })
	if set, err := h.st.SetRunPID("worker", run.ID, cmd.Process.Pid); err != nil || !set {
		t.Fatalf("pid set=%v err=%v", set, err)
	}

	h.start(t)
	if got, err := h.st.GetRun("worker", run.ID); err != nil || got.Status != RunRunning {
		t.Fatalf("run after adoption = %#v err=%v, want running", got, err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunFailed })
	if got.ExitCode == nil || *got.ExitCode != 5 {
		t.Fatalf("run = %#v, want exit code 5", got)
	}
	if results := h.letters(t); len(results) != 1 || results[0]["exit_code"] != float64(5) {
		t.Fatalf("letters = %#v, want one with exit code 5", results)
	}
}

func TestScriptRunLostAtRestartIsInterrupted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	first := h.start(t)
	run := h.runUntilLogged(t, first, "echo before; sleep 30", "before")
	first.Stop(modproto.StopReasonHandoff)
	if err := syscall.Kill(-*run.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	statePath := strings.TrimSuffix(run.LogPath, ".log") + ".state"
	if !testutil.WaitFor(5*time.Second, func() bool {
		alive, _, _ := scriptproto.ProbeState(statePath)
		return !alive
	}) {
		t.Fatal("killed wrapper still holds the state lock")
	}

	started := time.Now()
	h.start(t)
	h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunInterrupted })
	results := h.letters(t)
	if elapsed := time.Since(started); elapsed >= time.Minute {
		t.Fatalf("interrupted result took %v after the restart", elapsed)
	}
	if len(results) != 1 || results[0]["run_id"] != run.ID || results[0]["status"] != RunInterrupted {
		t.Fatalf("script.result letters = %#v, want one interrupted", results)
	}
}

func TestScriptRunWithReusedPIDIsNotAdopted(t *testing.T) {
	t.Parallel()
	for _, withState := range []bool{true, false} {
		t.Run("state_file_"+strconv.FormatBool(withState), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			stranger := exec.Command("sleep", "30")
			if err := stranger.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { _ = stranger.Wait(); close(exited) }()
			t.Cleanup(func() { _ = stranger.Process.Kill(); <-exited })

			_, run, err := h.st.CreateOnce("worker", CreateOnce{Name: "old", Description: "test", Command: "sleep 30"})
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(h.agentDir, "scripts")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			logPath, err := filepath.Abs(filepath.Join(dir, run.ID+".log"))
			if err != nil {
				t.Fatal(err)
			}
			if claimed, err := h.st.ClaimRun("worker", run.ID, modkit.FormatTime(time.Now()), logPath); err != nil || !claimed {
				t.Fatalf("claim=%v err=%v", claimed, err)
			}
			if set, err := h.st.SetRunPID("worker", run.ID, stranger.Process.Pid); err != nil || !set {
				t.Fatalf("pid set=%v err=%v", set, err)
			}
			if withState {
				state, err := scriptproto.CreateState(filepath.Join(dir, run.ID+".state"))
				if err != nil {
					t.Fatal(err)
				}
				state.Close()
				// flock belongs to the open file description: a parallel
				// test that forks gives its child a copy until the child
				// execs, so wait until the lock is seen free before the
				// supervisor's one adoption probe.
				if !testutil.WaitFor(5*time.Second, func() bool {
					alive, _, err := scriptproto.ProbeState(filepath.Join(dir, run.ID+".state"))
					return err == nil && !alive
				}) {
					t.Fatal("closed state file still looks locked")
				}
			}

			h.start(t)
			got, err := h.st.GetRun("worker", run.ID)
			if err != nil || got.Status != RunInterrupted {
				t.Fatalf("run with a reused pid = %#v err=%v, want interrupted", got, err)
			}
			select {
			case <-exited:
				t.Fatal("the process that reused the pid was signalled")
			case <-time.After(300 * time.Millisecond):
			}
		})
	}
}

func TestAdoptedScriptRunCancel(t *testing.T) {
	t.Parallel()
	t.Run("after_handoff", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.grace = 200 * time.Millisecond
		first := h.start(t)
		run := h.runUntilLogged(t, first, "echo before; sleep 30", "before")
		first.Stop(modproto.StopReasonHandoff)

		second := h.start(t)
		if err := second.CancelScriptTarget("worker", run.ID); err != nil {
			t.Fatal(err)
		}
		h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunCancelled })
		if !testutil.WaitFor(3*time.Second, func() bool { return !groupAlive(*run.PID) }) {
			t.Fatal("cancelled script group is still alive")
		}
	})

	t.Run("cancelling_before_handoff", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.grace = 200 * time.Millisecond
		first := h.start(t)
		run := h.runUntilLogged(t, first, "trap '' TERM; echo started; while :; do sleep 1; done", "started")
		if err := first.CancelScriptTarget("worker", run.ID); err != nil {
			t.Fatal(err)
		}
		first.Stop(modproto.StopReasonHandoff)
		time.Sleep(2 * h.grace)
		if got, err := h.st.GetRun("worker", run.ID); err != nil || got.Status != RunRunning || !got.CancelRequested {
			t.Fatalf("run after handoff stop = %#v err=%v, want cancelling", got, err)
		}
		if !groupAlive(*run.PID) {
			t.Fatal("the stopped supervisor still killed the script")
		}

		h.start(t)
		h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunCancelled })
		if !testutil.WaitFor(3*time.Second, func() bool { return !groupAlive(*run.PID) }) {
			t.Fatal("cancelled script group is still alive")
		}
	})
}

// A plain stop and a disable interrupt the runs as the daemon's plain stop
// did: TERM, KILL after the grace, status interrupted and one result row.
func TestPlainStopInterruptsScriptRun(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{modproto.StopReasonStop, modproto.StopReasonDisable} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.grace = 300 * time.Millisecond
			first := h.start(t)
			run := h.runUntilLogged(t, first, "trap '' TERM; echo before; while :; do sleep 1; done", "before")
			first.Stop(reason)
			if got, err := h.st.GetRun("worker", run.ID); err != nil || got.Status != RunInterrupted {
				t.Fatalf("run after %s = %#v err=%v, want interrupted", reason, got, err)
			}
			if !testutil.WaitFor(3*time.Second, func() bool {
				return errors.Is(syscall.Kill(-*run.PID, 0), syscall.ESRCH)
			}) {
				t.Fatalf("%s left the script group alive", reason)
			}
			if n := h.outboxCount(t, run.ID); n != 1 {
				t.Fatalf("outbox rows = %d, want 1", n)
			}
		})
	}
}
