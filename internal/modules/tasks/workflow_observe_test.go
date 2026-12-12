package tasksmodule

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func holdWorkflow(t *testing.T, base string, id workflowIdentity) *os.File {
	t.Helper()
	state, err := id.create(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	return state
}

func sealWorkflow(t *testing.T, state *os.File, kind tasks.RunKind, done workflowCompletion) {
	t.Helper()
	if err := recordWorkflowCompletion(state, kind, done); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorProtectsHeldAndFinishedRunsEvenWithOrphanProof(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var pids []int
	for i, key := range []string{"DEV-1", "DEV-2", "DEV-3"} {
		id := workflowIdentity{Kind: tasks.RunKindCheck, ID: int64(i + 1), TaskKey: key, StartedAt: recordStart}
		state := holdWorkflow(t, h.base, id)
		pid := orphan(t, "TARIBOY_RESULT_FILE="+filepath.Join(filepath.Dir(state.Name()), "result.json")).Process.Pid
		pids = append(pids, pid)
		h.jobs.running = append(h.jobs.running, tasks.ScriptRun{ID: id.ID, Kind: id.Kind, TaskKey: key, StartedAt: id.StartedAt, PID: &pid})
		if i == 2 {
			sealWorkflow(t, state, id.Kind, workflowCompletion{Interrupted: true, FinishedAt: time.Now().UTC()})
		} else if i != 0 {
			sealWorkflow(t, state, id.Kind, workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictPass}, ExitCode: new(0), FinishedAt: time.Now().UTC()})
		}
	}
	h.startWithReason(workflowHandoff)
	h.awaitCompletion(2, 5*time.Second)
	if !testutil.WaitFor(3*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return !h.jobs.interrupted[3].IsZero()
	}) {
		t.Fatal("missing recorded interruption")
	}
	h.stop()
	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); err != nil {
			t.Fatalf("recorder's run was treated as a lost script and killed: %v", err)
		}
	}
}

func TestSupervisorAdoptsBothTablesBeforeScheduling(t *testing.T) {
	t.Parallel()
	h := newHarness(t, checkJob(5, "DEV-5", "scripts/pass.sh"))
	sources := newFakeSources()
	h.sup.Sources = sources
	h.sup.Parallel = 2
	h.jobs.listFail = 1
	sources.listFail = 2
	finished := time.Date(2026, 12, 12, 11, 0, 0, 456, time.UTC)
	var held []*os.File
	for i, name := range []string{"live", "done", "lost", "interrupted"} {
		id := int64(i + 1)
		key := "DEV-" + name
		h.jobs.running = append(h.jobs.running, tasks.ScriptRun{
			ID: id, Kind: tasks.RunKindWatch, TaskKey: key, StartedAt: recordStart,
			WorkflowName: "demo", CancelRequested: i == 0,
		})
		sources.running = append(sources.running, tasks.SourceRun{ID: id, Queue: "DEV", Source: name, StartedAt: recordStart})
		for _, identity := range []workflowIdentity{
			{Kind: tasks.RunKindWatch, TaskKey: key, ID: id, StartedAt: recordStart},
			{Kind: tasks.RunKindSource, Queue: "DEV", Source: name, ID: id, StartedAt: recordStart},
		} {
			if i == 2 {
				continue
			}
			state := holdWorkflow(t, h.base, identity)
			if i == 0 {
				held = append(held, state)
				continue
			}
			done := workflowCompletion{Interrupted: i == 3, FinishedAt: finished}
			if !done.Interrupted {
				done.Verdict = Verdict{Kind: tasks.VerdictQuiet}
				done.ExitCode = new(111)
			}
			sealWorkflow(t, state, identity.Kind, done)
		}
	}
	h.start()
	for _, state := range held {
		path := filepath.Join(filepath.Dir(state.Name()), "run.stop")
		waitFile(t, path)
		if raw, err := os.ReadFile(path); err != nil || string(raw) != string(workflowCancel) {
			t.Fatalf("marker %q, %v", raw, err)
		}
	}
	if done := h.awaitCompletion(2, 5*time.Second); done.Verdict != tasks.VerdictQuiet || done.FinishedAt != finished {
		t.Fatalf("watch %+v", done)
	}
	logPath := filepath.Join(tasks.SourceRunDir(h.base, "DEV", "done", 2), "run.log")
	if done := sources.await(t, 2); done.Verdict != tasks.VerdictQuiet || done.FinishedAt != finished || done.LogPath != logPath {
		t.Fatalf("source %+v", done)
	}
	if !testutil.WaitFor(3*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		sources.mu.Lock()
		defer sources.mu.Unlock()
		return len(h.jobs.interrupted) == 2 && len(sources.interrupted) == 2
	}) {
		t.Fatal("missing interruptions")
	}
	h.jobs.mu.Lock()
	sources.mu.Lock()
	for _, got := range []map[int64]time.Time{h.jobs.interrupted, sources.interrupted} {
		if at, ok := got[3]; !ok || !at.IsZero() || got[4] != finished {
			t.Errorf("interrupted %v", got)
		}
	}
	if h.jobs.pendingCalls != 0 || len(h.jobs.claimed) != 0 {
		t.Error("scheduled before both lists were available or exceeded capacity")
	}
	sources.mu.Unlock()
	h.jobs.mu.Unlock()
	for _, state := range held {
		state.Close()
	}
	h.awaitCompletion(5, 5*time.Second)
}

func TestSupervisorSkipsSourceUnboundDuringTaskSetup(t *testing.T) {
	t.Parallel()
	h := newHarness(t, checkJob(1, "DEV-1", "scripts/pass.sh"))
	sources := newFakeSources(sourceJob(h, "scripts/items.sh"))
	h.sup.Sources = sources
	baseline := h.sup.BaseEnv
	h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
		sources.setJobs()
		return baseline(ctx)
	}
	h.start()
	h.awaitCompletion(1, 5*time.Second)
	h.stop()
	if sources.nextID != 0 {
		t.Fatal("claimed a source using a binding read before shell setup")
	}
}

func TestSupervisorProbeFailureBlocksSchedulingButRetriesCancellation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, checkJob(3, "DEV-3", "scripts/pass.sh"))
	for i, key := range []string{"DEV-1", "DEV-2"} {
		h.jobs.running = append(h.jobs.running, tasks.ScriptRun{
			ID: int64(i + 1), Kind: tasks.RunKindCheck, StartedAt: recordStart,
			TaskKey: key, CancelRequested: i == 0,
		})
	}
	live := holdWorkflow(t, h.base, workflowIdentity{ID: 1, Kind: tasks.RunKindCheck, TaskKey: "DEV-1", StartedAt: recordStart})
	marker := filepath.Join(filepath.Dir(live.Name()), "run.stop")
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(h.base, "tasks", "DEV-2", "runs", "2", "run.state")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	h.start()
	if !testutil.WaitFor(3*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return h.jobs.cancelCalls >= 3
	}) {
		t.Fatal("did not retry unreadable state")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	waitFile(t, marker)
	h.jobs.mu.Lock()
	if h.jobs.pendingCalls != 0 || len(h.jobs.interrupted) != 0 {
		t.Error("uncertain observation authorized scheduling or recovery")
	}
	h.jobs.mu.Unlock()
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	h.awaitCompletion(3, 5*time.Second)
	live.Close()
}

func TestSupervisorDoesNotLoseNewWatchWhileRetryingBothTables(t *testing.T) {
	t.Parallel()
	h := newHarness(t,
		spacedWatch(2, "DEV-2", "scripts/stubborn.sh", time.Hour),
		spacedWatch(3, "DEV-3", "scripts/pass.sh", time.Hour),
		checkJob(4, "DEV-4", "scripts/pass.sh"))
	sources := newFakeSources(sourceJob(h, "scripts/items.sh"))
	sources.nextID = 1
	h.sup.Sources = sources
	h.sup.Parallel = 3
	now, _ := time.Parse(time.RFC3339Nano, recordStart)
	var hours atomic.Int64
	h.sup.Clock = func() time.Time { return now.Add(time.Duration(hours.Load()) * time.Hour) }
	h.jobs.running = []tasks.ScriptRun{{Kind: tasks.RunKindWatch, ID: 1, StartedAt: recordStart, TaskKey: "DEV-1", WorkflowName: "demo"}}
	sources.running = []tasks.SourceRun{{ID: 1, StartedAt: recordStart, Queue: "DEV", Source: "old"}}
	h.jobs.completeFail[1] = 1 << 30
	sources.completeFail[1] = true
	for _, id := range []workflowIdentity{
		{Kind: tasks.RunKindWatch, ID: 1, StartedAt: recordStart, TaskKey: "DEV-1"},
		{Kind: tasks.RunKindSource, ID: 1, StartedAt: recordStart, Queue: "DEV", Source: "old"},
	} {
		sealWorkflow(t, holdWorkflow(t, h.base, id), id.Kind, workflowCompletion{
			Verdict: Verdict{Kind: tasks.VerdictQuiet}, ExitCode: new(111), FinishedAt: now,
		})
	}
	h.start()
	h.awaitCompletion(4, 5*time.Second)
	sources.await(t, 2)
	if _, ok := h.jobs.claimTime(2); ok {
		t.Fatal("original start spacing lost")
	}
	hours.Store(1)
	h.awaitStart(2)
	hours.Store(2)
	h.jobs.mu.Lock()
	h.jobs.completeFail[1] = 0
	h.jobs.mu.Unlock()
	h.awaitCompletion(1, 5*time.Second)
	sources.mu.Lock()
	after := sources.attempts[1]
	sources.mu.Unlock()
	if !testutil.WaitFor(3*time.Second, func() bool {
		sources.mu.Lock()
		defer sources.mu.Unlock()
		return sources.attempts[1] >= after+2
	}) {
		t.Fatal("failed source not retried")
	}
	h.stop()
	if h.jobs.attempts[1] < 2 || h.jobs.claimed[3] != "" {
		t.Fatalf("watch attempts %v, claims %v", h.jobs.attempts, h.jobs.claimed)
	}
}

func TestSupervisorShutdownRecoversReleasedRecorder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	id := workflowIdentity{Kind: tasks.RunKindWatch, ID: 1, TaskKey: "DEV-1", StartedAt: recordStart}
	state := holdWorkflow(t, h.base, id)
	pid := orphan(t, "TARIBOY_RESULT_FILE="+filepath.Join(filepath.Dir(state.Name()), "result.json")).Process.Pid
	if err := recordWorkflowPID(state, pid); err != nil {
		t.Fatal(err)
	}
	state.Close()
	h.jobs.running = []tasks.ScriptRun{{Kind: id.Kind, ID: id.ID, TaskKey: id.TaskKey, StartedAt: id.StartedAt}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.sup.Run(ctx)
	if _, ok := h.jobs.interrupted[id.ID]; !ok || h.jobs.pids[id.ID] != pid {
		t.Error("shutdown missed the lost recorder")
	}
	checkRecoveredOrphan(t, pid)
}

func TestSupervisorShutdownBeforeInitialEnumeration(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, "echo ready > \"$FIXTURE_DIR/ready\"; exec sleep 15")
	cmd := launchRecorder(t, spec, state)
	waitRecorderFile(t, filepath.Join(spec.BaseDir, "ready"))
	h := newHarness(t)
	h.sup.BaseDir = spec.BaseDir
	h.jobs.running = []tasks.ScriptRun{{Kind: id.Kind, ID: id.ID, TaskKey: id.TaskKey, StartedAt: id.StartedAt}}
	h.jobs.listFail = 1
	h.jobs.interruptFail = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.sup.Run(ctx)
	done := awaitRecorder(t, cmd, id, spec)
	if !done.Interrupted || len(h.jobs.interrupted) != 0 {
		t.Fatal("stop missed active run or discarded failed persistence")
	}
	h.jobs.interruptFail = false
	h.start()
	h.awaitRecovered()
	h.stop()
	if h.jobs.interrupted[id.ID] != done.FinishedAt {
		t.Fatal("successor replaced the recorded interruption time")
	}
}

func TestSupervisorHandoffKeepsHeldAndExitedRecordsWithoutRuntime(t *testing.T) {
	t.Parallel()
	h := newHarness(t, checkJob(1, "DEV-1", "scripts/stubborn.sh"), checkJob(2, "DEV-2", "scripts/pass.sh"))
	id := workflowIdentity{Kind: tasks.RunKindCheck, ID: 1, TaskKey: "DEV-1"}
	t.Cleanup(func() {
		if seen, err := id.probe(h.base); err == nil && seen.Held {
			_ = id.requestStop(h.base, workflowShutdown)
			releasedWorkflowRecord(t, h.base, id)
		}
	})
	h.jobs.completeBlock[2] = make(chan struct{})
	h.startWithReason(workflowHandoff)
	h.awaitStart(1)
	waitFile(t, filepath.Join(h.marks, "stubborn-started"))
	if !testutil.WaitFor(5*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return h.jobs.attempts[2] == 1
	}) {
		t.Fatal("never tried completion")
	}
	start := time.Now()
	h.stop()
	if time.Since(start) > time.Second {
		t.Fatal("handoff waited on persistence or execution")
	}
	for _, job := range h.jobs.jobs {
		row := job.Run
		row.StartedAt = modkit.FormatTime(h.jobs.claimedAt[row.ID])
		row.Holder = "gone"
		row.RunAs = "agent"
		row.CancelRequested = row.ID == 1
		h.jobs.running = append(h.jobs.running, row)
	}
	id.StartedAt = h.jobs.running[0].StartedAt
	if seen, err := id.probe(h.base); err != nil || !seen.Held || seen.PID != h.jobs.pids[1] {
		t.Fatalf("handoff lost active recorder: %+v %v", seen, err)
	}
	id2 := workflowIdentity{Kind: tasks.RunKindCheck, ID: 2, TaskKey: "DEV-2", StartedAt: h.jobs.running[1].StartedAt}
	recorded := releasedWorkflowRecord(t, h.base, id2).Done
	if recorded == nil || recorded.Kind != tasks.VerdictPass {
		t.Fatal("missing recorded result")
	}
	h.sup.AgentRuntime = func(context.Context, string) (string, []string, error) {
		t.Error("looked up removed agent")
		return "", nil, nil
	}
	h.sup.BaseEnv = func(context.Context) ([]string, error) { t.Error("rebuilt environment"); return nil, nil }
	delete(h.jobs.completeBlock, 2)
	h.start()
	if done := h.awaitCompletion(2, 5*time.Second); done.FinishedAt != recorded.FinishedAt || done.Verdict != tasks.VerdictPass {
		t.Fatalf("delayed completion %+v", done)
	}
	if done := h.awaitCompletion(1, 5*time.Second); done.Verdict != tasks.VerdictFailure || done.Message != "the run was cancelled" {
		t.Fatalf("cancelled completion %+v", done)
	}
	h.stop()
	groupGone(t, h.jobs.pids[1])
	if len(h.jobs.interrupted) != 0 || h.jobs.attempts[2] != 2 {
		t.Fatalf("unexpected recovery %v or retries %v", h.jobs.interrupted, h.jobs.attempts)
	}
}

func TestSupervisorShutdownPreservesSourceLogBeforeFirstObservation(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindSource, "echo ready > \"$FIXTURE_DIR/ready\"; exec sleep 15")
	cmd := launchRecorder(t, spec, state)
	waitRecorderFile(t, filepath.Join(spec.BaseDir, "ready"))
	h := newHarness(t)
	h.sup.BaseDir = spec.BaseDir
	sources := newFakeSources()
	h.sup.Sources = sources
	sources.pidFail = true
	sources.running = []tasks.SourceRun{{ID: id.ID, Queue: id.Queue, Source: id.Source, StartedAt: id.StartedAt}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.sup.Run(ctx)
	done := awaitRecorder(t, cmd, id, spec)
	if !done.Interrupted || done.FinishedAt != sources.interrupted[id.ID] || sources.logs[id.ID] != filepath.Join(spec.RunDir, "run.log") {
		t.Fatalf("interrupted source lost its log or time: %v, %v", sources.logs, sources.interrupted)
	}
}

func TestSupervisorSourceSetupOwnsClaimThroughHandoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sources := newFakeSources(sourceJob(h, "scripts/items.sh"))
	h.sup.Sources = sources
	entered, leaving := make(chan struct{}), make(chan struct{})
	h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
		close(entered)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("setup outlived handoff")
		}
		defer close(leaving)
		return nil, nil
	}
	h.startWithReason(workflowHandoff)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("setup not reached")
	}
	if !testutil.WaitFor(2*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return h.jobs.cancelCalls >= 3
	}) {
		t.Fatal("worker stopped observing")
	}
	h.stop()
	select {
	case <-leaving:
	default:
		t.Fatal("setup still active after handoff")
	}
	if sources.nextID != 1 || len(sources.interrupted)+len(sources.done)+len(sources.pids) != 0 {
		t.Fatal("claim observed as lost or launched after cancellation")
	}
	if _, err := os.Stat(tasks.SourceRunDir(h.base, "DEV", "pull-requests", 1)); !os.IsNotExist(err) {
		t.Fatal("cancelled setup created files")
	}
	sources.running = []tasks.SourceRun{{ID: 1, Queue: "DEV", Source: "pull-requests", StartedAt: recordStart}}
	h.start()
	if !testutil.WaitFor(3*time.Second, func() bool {
		sources.mu.Lock()
		defer sources.mu.Unlock()
		_, ok := sources.interrupted[1]
		return ok
	}) {
		t.Fatal("successor failed to recover abandoned claim")
	}
}

func TestSupervisorRecoversSourceLogAfterPIDWriteFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sources := newFakeSources()
	h.sup.Sources = sources
	sources.pidFail = true
	id := workflowIdentity{Kind: tasks.RunKindSource, ID: 1, Queue: "DEV", Source: "pull-requests", StartedAt: recordStart}
	sources.running = []tasks.SourceRun{{ID: id.ID, Queue: id.Queue, Source: id.Source, StartedAt: id.StartedAt}}
	state := holdWorkflow(t, h.base, id)
	if err := recordWorkflowPID(state, 4242); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	sealWorkflow(t, state, id.Kind, workflowCompletion{Interrupted: true, FinishedAt: finished})
	h.start()
	if !testutil.WaitFor(3*time.Second, func() bool {
		sources.mu.Lock()
		defer sources.mu.Unlock()
		return sources.interrupted[id.ID] == finished
	}) {
		t.Fatal("failed to interrupt source after failed PID update")
	}
	h.stop()
	if sources.logs[id.ID] != filepath.Join(filepath.Dir(state.Name()), "run.log") {
		t.Fatal("source interrupted without its log")
	}
}

func TestSupervisorHandoffDuringTransfer(t *testing.T) {
	// Sequential because the recorder inherits the test's working directory.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("block-transfer", nil, 0600); err != nil {
		t.Fatal(err)
	}
	job := watchJob(1, "DEV-1", "scripts/quiet.sh")
	job.WorkflowEnv["LARGE"] = strings.Repeat("x", 2<<20)
	h := newHarness(t, job)
	h.startWithReason(workflowHandoff)
	waitRecorderFile(t, "transferring")
	h.stop()
	row := job.Run
	row.StartedAt = modkit.FormatTime(h.jobs.claimedAt[row.ID])
	h.jobs.running = []tasks.ScriptRun{row}
	h.start()
	if !testutil.WaitFor(5*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return len(h.jobs.completions)+len(h.jobs.interrupted) > 0
	}) {
		t.Fatal("successor did not recover the abandoned transfer")
	}
	h.stop()
	if _, ok := h.jobs.interrupted[row.ID]; !ok || len(h.jobs.completions)+len(h.jobs.pids) != 0 {
		t.Fatalf("abandoned transfer became a script result: %+v", h.jobs.completions)
	}
}

func TestSupervisorStartupFailureSurvivesHandoff(t *testing.T) {
	t.Parallel()
	job := checkJob(1, "DEV-1", "scripts/pass.sh")
	job.QueueSecrets["TOKEN"] = "workflow"
	h := newHarness(t, job)
	dir := filepath.Join(h.base, "tasks", "DEV-1", "runs", "1")
	if err := os.MkdirAll(filepath.Join(dir, "task.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.jobs.completeBlock[1] = make(chan struct{})
	h.startWithReason(workflowHandoff)
	if !testutil.WaitFor(3*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return h.jobs.attempts[1] == 1
	}) {
		t.Fatal("missing startup failure")
	}
	h.stop()
	row := job.Run
	row.StartedAt = modkit.FormatTime(h.jobs.claimedAt[1])
	id := workflowIdentity{Kind: row.Kind, ID: row.ID, TaskKey: row.TaskKey, StartedAt: row.StartedAt}
	recorded := releasedWorkflowRecord(t, h.base, id).Done
	if recorded == nil || recorded.Kind != tasks.VerdictFailure || recorded.Message != "cannot start [redacted] recorder" {
		t.Fatal("missing redacted startup failure")
	}
	h.jobs.running = []tasks.ScriptRun{row}
	delete(h.jobs.completeBlock, 1)
	h.start()
	done := h.awaitCompletion(1, 3*time.Second)
	h.stop()
	if done.Verdict != recorded.Kind || done.Message != recorded.Message || done.FinishedAt != recorded.FinishedAt || len(h.jobs.interrupted) != 0 || len(h.jobs.pids) != 0 {
		t.Fatalf("startup failure changed after handoff: %+v", done)
	}
}
