package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestScriptSupervisorKeepsOutputInLogAndPublishesPath(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// A relative agent directory still gives an absolute log path.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, h.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	h.core.addAgent("worker", relative, h.workdir)
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{
		Name: "ok", Description: "test",
		Command: `awk 'BEGIN { for (i = 0; i < 70000; i++) printf "o" }'; awk 'BEGIN { for (i = 0; i < 70000; i++) printf "e" }' >&2`,
	})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunSucceeded })
	got, err := os.ReadFile(r.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	header := "cwd: " + h.workdir + "\n"
	if !strings.HasPrefix(string(got), header) {
		t.Fatalf("log does not start with resolved CWD: %q", got[:min(len(got), len(header))])
	}
	if len(got) != len(header)+140000 || got[len(header)] != 'o' || got[len(got)-1] != 'e' {
		t.Fatalf("log size=%d first=%q last=%q", len(got), got[0], got[len(got)-1])
	}
	if err := NewPublisher(h.st, h.core, time.Now, discardLog()).Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	messages := h.core.mail()
	if len(messages) != 1 || messages[0].Kind != "script.result" {
		t.Fatalf("messages=%#v", messages)
	}
	msg := messages[0]
	if len(msg.Text) >= 1024 || !strings.Contains(msg.Text, r.LogPath) {
		t.Fatalf("message text does not contain a concise log reference: len=%d contains_path=%t", len(msg.Text), strings.Contains(msg.Text, r.LogPath))
	}
	if _, ok := msg.Data["output"]; ok {
		t.Fatalf("message embeds script output: data keys=%v", msg.Data)
	}
	if msg.Data["log_path"] != r.LogPath {
		t.Fatalf("message log_path=%v, want %q", msg.Data["log_path"], r.LogPath)
	}
	if len(msg.Data) != 7 || msg.Data["run_id"] != r.ID || msg.Data["name"] != "ok" || msg.Data["exit_code"] != float64(0) {
		t.Fatalf("message data=%#v, want script/run/name/status/mode/exit_code/log_path", msg.Data)
	}
	if !filepath.IsAbs(r.LogPath) {
		t.Fatalf("log_path=%q, want absolute path", r.LogPath)
	}
	if !strings.HasPrefix(r.LogPath, filepath.Join(h.agentsDir, "worker", "scripts")) {
		t.Fatalf("log path %q is outside agent record directory", r.LogPath)
	}
	if h.results.Load() == 0 {
		t.Fatal("OnResult was not called for the written result")
	}
}

// The runtime is asked for exactly the command of today's startScript, with
// the tools socket.
func TestScriptSupervisorAsksTheCoreForTheAgentRuntime(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "ok", Description: "test", Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunSucceeded })
	h.core.mu.Lock()
	reqs := append([]modproto.RuntimeRequest(nil), h.core.runtimeReqs...)
	h.core.mu.Unlock()
	want := modproto.RuntimeRequest{Argv: []string{"sh", "-c", "echo hi"}, ToolsSocket: true}
	if len(reqs) != 1 || !reflect.DeepEqual(reqs[0], want) {
		t.Fatalf("runtime requests = %#v, want one %#v", reqs, want)
	}
}

func TestScriptSupervisorOneShotFailureRecordsExitCode(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "bad", Description: "test", Command: "exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunFailed })
	if r.ExitCode == nil || *r.ExitCode != 7 {
		t.Fatalf("run = %#v, want exit 7", r)
	}
	if h.outboxCount(t, r.ID) != 1 {
		t.Fatal("failed one-shot run enqueued no result")
	}
}

func TestScriptSupervisorDeprecatedQuietExitTwoStaysQuiet(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.start(t)
	quietExit := 2
	definition, r, err := s.ScheduleScript("worker", CreateSchedule{Name: "quiet", Description: "test", Command: "exit 2", IntervalSeconds: 60, QuietExit: &quietExit})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunFailed })
	if r.ExitCode == nil || *r.ExitCode != scriptproto.QuietExit {
		t.Fatalf("run=%#v, want the legacy exit 2 reported as %d", r, scriptproto.QuietExit)
	}
	definition, err = h.st.GetDefinition("worker", definition.ID)
	if err != nil {
		t.Fatal(err)
	}
	if definition.NextRunAt == "" {
		t.Fatal("recurring exit 2 did not schedule a next run")
	}
	if n := h.outboxCount(t, r.ID); n != 0 {
		t.Fatalf("quiet outbox count=%d", n)
	}
	if got := h.letters(t); len(got) != 0 {
		t.Fatalf("quiet result messages=%#v", got)
	}
}

func TestScriptSupervisorExportsTheQuietExitCode(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// The agent's own value must not replace the protocol constant.
	h.core.mu.Lock()
	rt := h.core.runtime["worker"]
	rt.Env = append(rt.Env, "TARIBOY_QUIET_EXIT=5")
	h.core.runtime["worker"] = rt
	h.core.mu.Unlock()
	s := h.start(t)
	definition, r, err := s.ScheduleScript("worker", CreateSchedule{Name: "quiet", Description: "test", Command: `exit "$TARIBOY_QUIET_EXIT"`, IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunFailed })
	if r.ExitCode == nil || *r.ExitCode != scriptproto.QuietExit {
		t.Fatalf("run=%#v, want exit %d from $TARIBOY_QUIET_EXIT", r, scriptproto.QuietExit)
	}
	definition, err = h.st.GetDefinition("worker", definition.ID)
	if err != nil {
		t.Fatal(err)
	}
	if definition.State != StateActive || definition.NextRunAt == "" {
		t.Fatalf("quiet run stopped its schedule: %#v", definition)
	}
	if n := h.outboxCount(t, r.ID); n != 0 {
		t.Fatalf("quiet outbox count=%d", n)
	}
}

// A quiet exit keeps the schedule and sends nothing; the next run starts once
// the clock reaches next_run_at.
func TestQuietExitKeepsScheduleAndRunsAgainWhenDue(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 9, 10, 2, 0, 0, 0, time.UTC)
	h.clock.set(at)
	s := h.start(t)
	definition, first, err := s.ScheduleScript("worker", CreateSchedule{Name: "poll", Description: "test", Command: "exit 111", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitRun(t, first.ID, func(r Run) bool { return r.Status == RunFailed })
	definition, err = h.st.GetDefinition("worker", definition.ID)
	if err != nil || definition.State != StateActive || definition.NextRunAt != modkit.FormatTime(at.Add(time.Minute)) {
		t.Fatalf("definition = %#v err=%v, want next run a minute after the end", definition, err)
	}
	if got := h.letters(t); len(got) != 0 {
		t.Fatalf("quiet run sent %#v", got)
	}
	h.clock.set(at.Add(61 * time.Second))
	s.Wake()
	var runs []Run
	if !testutil.WaitFor(5*time.Second, func() bool {
		runs, _ = h.st.ListRuns("worker", definition.ID)
		return len(runs) == 2 && runs[0].Status == RunFailed
	}) {
		t.Fatalf("runs = %#v, want a second finished run", runs)
	}
}

// A published result stops a recurring script until rerun.
func TestPublishedResultStopsSchedule(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 9, 10, 2, 0, 0, 0, time.UTC)
	h.clock.set(at)
	s := h.start(t)
	definition, first, err := s.ScheduleScript("worker", CreateSchedule{Name: "once", Description: "test", Command: "exit 0", IntervalSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitRun(t, first.ID, func(r Run) bool { return r.Status == RunSucceeded })
	h.clock.set(at.Add(time.Hour))
	s.superviseScripts(context.Background())
	runs, err := h.st.ListRuns("worker", definition.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %#v err=%v, want only the first", runs, err)
	}
	definition, err = h.st.GetDefinition("worker", definition.ID)
	if err != nil || definition.State != StateCompleted || definition.NextRunAt != "" {
		t.Fatalf("definition = %#v err=%v, want completed", definition, err)
	}
	if got := h.letters(t); len(got) != 1 || got[0]["status"] != RunSucceeded {
		t.Fatalf("letters = %#v, want one succeeded", got)
	}
}

func TestScriptSupervisorMakeExitTwoCreatesFailureResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := os.WriteFile(filepath.Join(h.workdir, "Makefile"), []byte("all:\n\t@exit 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := h.start(t)
	_, run, err := s.RunOnce("worker", CreateOnce{Name: "make-check", Description: "regression", Command: "make"})
	if err != nil {
		t.Fatal(err)
	}
	run = h.awaitRun(t, run.ID, func(run Run) bool { return run.Status == RunFailed })
	if run.ExitCode == nil || *run.ExitCode != 2 {
		t.Fatalf("run=%#v, want failed exit 2", run)
	}
	if got := h.letters(t); len(got) != 1 || got[0]["exit_code"] != float64(2) {
		t.Fatalf("messages=%#v", got)
	}
}

// A run that ends before it has a log fails with one result whose log_path is
// empty; nothing is sent until the publisher runs.
func TestFinishScriptWithoutLogPathEnqueuesResultWithEmptyLogPath(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	_, r, err := h.st.CreateOnce("worker", CreateOnce{Name: "broken", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}

	s.finishScript(runKey(r.Agent, r.ID), r, -1, errors.New("log path unavailable"), "")

	got, err := h.st.GetRun("worker", r.ID)
	if err != nil || got.Status != RunFailed || got.ExitCode != nil || got.LogPath != "" {
		t.Fatalf("run = %#v err=%v, want failed without exit code or log", got, err)
	}
	var payload string
	if err := h.st.db.QueryRow(`SELECT payload FROM script_result_outbox WHERE run_id=?`, r.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(payload), &data); err != nil {
		t.Fatal(err)
	}
	if data["status"] != RunFailed || data["log_path"] != "" {
		t.Fatalf("result payload = %s, want failed with an empty log_path", payload)
	}
	if sent := h.core.mail(); len(sent) != 0 {
		t.Fatalf("sent without a publisher: %#v", sent)
	}
}

func TestScriptSupervisorRecoveryAndCancel(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	staleDefinition, stale, err := h.st.CreateSchedule("worker", CreateSchedule{Name: "stale", Description: "test", Command: "true", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := h.st.ClaimRun("worker", stale.ID, time.Now().UTC().Format(time.RFC3339), "/tmp/stale.log"); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	if set, err := h.st.SetRunPID("worker", stale.ID, 1234); err != nil || !set {
		t.Fatalf("pid set=%v err=%v", set, err)
	}
	if err := h.st.RecoverRunning(nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.st.GetRun("worker", stale.ID); got.Status != RunInterrupted {
		t.Fatalf("recovered run=%#v", got)
	}
	if got, _ := h.st.GetDefinition("worker", staleDefinition.ID); got.State != StateCompleted || got.NextRunAt != "" {
		t.Fatalf("recovered definition=%#v", got)
	}
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "long", Description: "test", Command: "sleep 30 & wait"})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunRunning && r.PID != nil })
	if err := s.CancelScriptTarget("worker", r.ID); err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunCancelled })
	if r.LogPath == "" {
		t.Fatal("cancelled run lost its log path")
	}
}

func TestCancelRecurringRunStopsItsDefinitionAfterProcessExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.grace = 200 * time.Millisecond
	s := h.start(t)
	definition, run, err := s.ScheduleScript("worker", CreateSchedule{
		Name: "stubborn", Description: "ignore term",
		Command: "trap '' TERM; echo started; while :; do sleep 1; done", IntervalSeconds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	run = h.awaitRun(t, run.ID, func(run Run) bool {
		return run.Status == RunRunning && run.PID != nil
	})
	// A TERM that lands before the shell ran its trap ends the script at once.
	if !testutil.WaitFor(3*time.Second, func() bool {
		out, _ := os.ReadFile(run.LogPath)
		return strings.Contains(string(out), "started")
	}) {
		t.Fatal("script did not install its TERM trap")
	}
	if err := s.CancelScriptTarget("worker", run.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelScriptTarget("worker", run.ID); err != nil {
		t.Fatalf("repeated running cancellation: %v", err)
	}
	current, err := h.st.GetRun("worker", run.ID)
	if err != nil || current.Status != RunRunning {
		t.Fatalf("run became terminal before process exit: %#v err=%v", current, err)
	}
	currentDefinition, err := h.st.GetDefinition("worker", definition.ID)
	if err != nil || currentDefinition.NextRunAt != "" {
		t.Fatalf("successor scheduled before process exit: %#v err=%v", currentDefinition, err)
	}
	h.awaitRun(t, run.ID, func(run Run) bool { return run.Status == RunCancelled })
	currentDefinition, err = h.st.GetDefinition("worker", definition.ID)
	if err != nil || currentDefinition.State != StateCompleted || currentDefinition.NextRunAt != "" {
		t.Fatalf("cancelled run kept its schedule: %#v err=%v", currentDefinition, err)
	}
}

// Cancelling a definition cancels it and ends its running attempt.
func TestCancelDefinitionEndsItsRunningAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.grace = 200 * time.Millisecond
	s := h.start(t)
	definition, run, err := s.ScheduleScript("worker", CreateSchedule{Name: "long", Description: "test", Command: "echo started; sleep 30", IntervalSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	run = h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunRunning && r.PID != nil })
	if err := s.CancelScriptTarget("worker", definition.ID); err != nil {
		t.Fatal(err)
	}
	h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunCancelled })
	if got, err := h.st.GetDefinition("worker", definition.ID); err != nil || got.State != StateCancelled {
		t.Fatalf("definition = %#v err=%v, want cancelled", got, err)
	}
	if !testutil.WaitFor(3*time.Second, func() bool { return !groupAlive(*run.PID) }) {
		t.Fatal("cancelled script group is still alive")
	}
	if got := h.letters(t); len(got) != 1 || got[0]["status"] != RunCancelled {
		t.Fatalf("letters = %#v, want one cancelled", got)
	}
}

func TestScriptLogRejectsSymlink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	_, run, err := h.st.CreateOnce("worker", CreateOnce{Name: "done", Description: "done", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(h.agentDir, "scripts")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, run.ID+".log")
	if err := os.Symlink(outside, logPath); err != nil {
		t.Fatal(err)
	}
	if claimed, err := h.st.ClaimRun("worker", run.ID, time.Now().UTC().Format(time.RFC3339), logPath); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	exit := 0
	if _, err := h.st.CompleteRun("worker", run.ID, Completion{Status: RunSucceeded, ExitCode: &exit, FinishedAt: time.Now().UTC().Format(time.RFC3339), LogPath: logPath}); err != nil {
		t.Fatal(err)
	}
	if log, err := s.LogScriptRun("worker", run.ID); err == nil {
		t.Fatalf("symlink log was followed: %q", log)
	}
}

// finishedRunWithLog stores a finished run whose log holds content.
func finishedRunWithLog(t *testing.T, h *harness, content []byte) Run {
	t.Helper()
	_, run, err := h.st.CreateOnce("worker", CreateOnce{Name: "done", Description: "done", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(h.agentDir, "scripts", run.ID+".log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if claimed, err := h.st.ClaimRun("worker", run.ID, time.Now().UTC().Format(time.RFC3339), logPath); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	exit := 0
	run, err = h.st.CompleteRun("worker", run.ID, Completion{Status: RunSucceeded, ExitCode: &exit, LogPath: logPath})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestLogScriptRunReturnsTheTail(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	content := []byte(strings.Repeat("a", 100) + strings.Repeat("b", 64*1024))
	run := finishedRunWithLog(t, h, content)
	got, err := s.LogScriptRun("worker", run.ID)
	if err != nil || got != strings.Repeat("b", 64*1024) {
		t.Fatalf("tail len=%d err=%v, want the last 64 KiB", len(got), err)
	}
	file, name, err := s.OpenScriptLog("worker", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if name != run.ID+".log" {
		t.Fatalf("filename = %q", name)
	}
	// A run without a log, and another agent's run, read as an empty log, as
	// in the daemon; OpenScriptLog reports them as not found.
	_, pending, err := h.st.CreateOnce("worker", CreateOnce{Name: "p", Description: "p", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.LogScriptRun("worker", pending.ID); err != nil || got != "" {
		t.Fatalf("log of a run without log = %q err=%v", got, err)
	}
	if got, err := s.LogScriptRun("other", run.ID); err != nil || got != "" {
		t.Fatalf("log of another agent's run = %q err=%v", got, err)
	}
	if _, _, err := s.OpenScriptLog("other", run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open log of another agent's run err=%v", err)
	}
}

func TestRemoveScriptRejectsActiveRecordsAndRemovesTerminalRecords(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	active, _, err := h.st.CreateOnce("worker", CreateOnce{Name: "active", Description: "test", Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveScript("worker", active.ID); !errors.Is(err, ErrActive) {
		t.Fatalf("RemoveScript(active) error = %v, want ErrActive", err)
	}
	if _, err := h.st.GetDefinition("worker", active.ID); err != nil {
		t.Fatalf("active record was removed: %v", err)
	}
	terminalRun := finishedRunWithLog(t, h, []byte("finished"))
	if err := s.RemoveScript("worker", terminalRun.ScriptID); err != nil {
		t.Fatalf("RemoveScript(terminal): %v", err)
	}
	if _, err := h.st.GetDefinition("worker", terminalRun.ScriptID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal record still exists: %v", err)
	}
	if _, err := os.Stat(terminalRun.LogPath); !os.IsNotExist(err) {
		t.Fatalf("terminal log was not removed: %v", err)
	}
}

func TestStartScriptDoesNotLaunchCanceledPendingRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	marker := filepath.Join(h.workdir, "started")
	_, r, err := h.st.CreateOnce("worker", CreateOnce{Name: "race", Description: "test", Command: "touch " + marker})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.CancelRun("worker", r.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	s.startScript(context.Background(), r)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("canceled pending record started command: stat err=%v", err)
	}
	got, err := h.st.GetRun("worker", r.ID)
	if err != nil || got.Status != RunCancelled {
		t.Fatalf("record after canceled start attempt = %#v, %v", got, err)
	}
}

// Script run times keep the full clock precision in the stored format.
func TestScriptSupervisorWritesCanonicalRunTimes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 9, 10, 2, 0, 0, 123456789, time.UTC)
	h.clock.set(at)
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "ok", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunSucceeded })
	want := modkit.FormatTime(at)
	if r.StartedAt != want || r.FinishedAt != want {
		t.Fatalf("started_at=%q finished_at=%q, want %q", r.StartedAt, r.FinishedAt, want)
	}
}

// An error answer of the core to the runtime request fails the run without
// starting it, as a secrets error did in the daemon.
func TestRuntimeCoreErrorFailsTheRun(t *testing.T) {
	t.Parallel()
	for _, status := range []int{404, 500} {
		t.Run("status_"+strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			code := map[int]string{404: "not_found", 500: "internal"}[status]
			h.core.setRuntimeErr("worker", &modkit.CoreError{Status: status, Code: code, Msg: "runtime of worker"})
			s := h.start(t)
			_, r, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "test", Command: "true"})
			if err != nil {
				t.Fatal(err)
			}
			r = h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunFailed })
			if r.ExitCode != nil || r.PID != nil {
				t.Fatalf("run = %#v, want failed without exit code", r)
			}
			if got := h.letters(t); len(got) != 1 || got[0]["status"] != RunFailed {
				t.Fatalf("letters = %#v, want one failed", got)
			}
		})
	}
}

// An unreachable core leaves the run pending; it starts once the core answers.
func TestRuntimeUnreachableLeavesTheRunPending(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.core.setRuntimeErr("worker", unreachableErr(t))
	s := h.start(t)
	_, r, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "test", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(5*time.Second, func() bool { return h.core.countCalls("Runtime worker") >= 3 }) {
		t.Fatal("the runtime request was not retried")
	}
	if got, err := h.st.GetRun("worker", r.ID); err != nil || got.Status != RunPending || got.StartedAt != "" {
		t.Fatalf("run = %#v err=%v, want pending", got, err)
	}
	if n := h.outboxCount(t, r.ID); n != 0 {
		t.Fatalf("outbox rows = %d, want none", n)
	}
	h.core.setRuntimeErr("worker", nil)
	h.awaitRun(t, r.ID, func(r Run) bool { return r.Status == RunSucceeded })
}

func TestOperationsAfterStopReturnStopping(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.start(t)
	s.Stop(modproto.StopReasonStop)
	if _, _, err := s.RunOnce("worker", CreateOnce{Name: "x", Description: "d", Command: "true"}); !errors.Is(err, ErrStopping) {
		t.Fatalf("RunOnce err = %v", err)
	}
	if _, _, err := s.ScheduleScript("worker", CreateSchedule{Name: "x", Description: "d", Command: "true", IntervalSeconds: 1}); !errors.Is(err, ErrStopping) {
		t.Fatalf("ScheduleScript err = %v", err)
	}
	if _, err := s.RerunScript("worker", "x"); !errors.Is(err, ErrStopping) {
		t.Fatalf("RerunScript err = %v", err)
	}
	if err := s.CancelScriptTarget("worker", "x"); !errors.Is(err, ErrStopping) {
		t.Fatalf("CancelScriptTarget err = %v", err)
	}
	if err := s.RemoveScript("worker", "x"); !errors.Is(err, ErrStopping) {
		t.Fatalf("RemoveScript err = %v", err)
	}
	if err := s.CancelAgentRuns("worker", time.Time{}); !errors.Is(err, ErrStopping) {
		t.Fatalf("CancelAgentRuns err = %v", err)
	}
	if _, err := s.ListScripts("worker"); err != nil {
		t.Fatalf("ListScripts err = %v, reads stay available", err)
	}
}

func TestRunOnceUnknownAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.supervisor()
	_, _, err := s.RunOnce("ghost", CreateOnce{Name: "x", Description: "d", Command: "true"})
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != 404 {
		t.Fatalf("err = %v, want the core's 404", err)
	}
	if defs, _ := h.st.ListDefinitions("ghost"); len(defs) != 0 {
		t.Fatalf("definitions of an unknown agent = %#v", defs)
	}
}

// CancelAgentRuns cancels every active definition and run of the agent made
// up to the given time, ends the processes and forgets them; later rows and
// other agents stay.
func TestCancelAgentRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.grace = 200 * time.Millisecond
	h.core.addAgent("other", filepath.Join(h.agentsDir, "other"), h.workdir)
	s := h.start(t)
	long := h.runUntilLogged(t, s, "echo started; sleep 30", "started")
	schedule, _, err := s.ScheduleScript("worker", CreateSchedule{Name: "s", Description: "d", Command: "exit 111", IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	_, otherRun, err := s.RunOnce("other", CreateOnce{Name: "o", Description: "d", Command: "echo started; sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(5*time.Second, func() bool {
		r, _ := h.st.GetRun("other", otherRun.ID)
		if r.PID != nil {
			h.track(*r.PID)
		}
		return r.Status == RunRunning && r.PID != nil
	}) {
		t.Fatal("the other agent's run did not start")
	}
	if err := s.CancelAgentRuns("worker", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got, err := h.st.GetDefinition("worker", schedule.ID); err != nil || got.State != StateCancelled {
		t.Fatalf("schedule = %#v err=%v, want cancelled", got, err)
	}
	if !testutil.WaitFor(3*time.Second, func() bool { return !groupAlive(*long.PID) }) {
		t.Fatal("the agent's script group is still alive")
	}
	if got, _ := h.st.GetRun("other", otherRun.ID); got.Status != RunRunning {
		t.Fatalf("other agent's run = %#v, want still running", got)
	}
	s.mu.Lock()
	_, tracked := s.runs["worker/"+long.ID]
	s.mu.Unlock()
	if tracked {
		t.Fatal("the cancelled run is still watched")
	}
}

func TestCancelAgentRunsKeepsRowsAfterTheCutoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 9, 10, 2, 0, 0, 0, time.UTC)
	h.clock.set(at)
	s := h.supervisor()
	before, _, err := h.st.CreateSchedule("worker", CreateSchedule{Name: "a", Description: "d", Command: "true", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.set(at.Add(time.Second))
	after, _, err := h.st.CreateSchedule("worker", CreateSchedule{Name: "b", Description: "d", Command: "true", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CancelAgentRuns("worker", at); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.st.GetDefinition("worker", before.ID); got.State != StateCancelled {
		t.Fatalf("older definition = %#v, want cancelled", got)
	}
	if got, _ := h.st.GetDefinition("worker", after.ID); got.State != StateActive || got.LatestRun == nil || got.LatestRun.Status != RunPending {
		t.Fatalf("newer definition = %#v, want untouched", got)
	}
}
