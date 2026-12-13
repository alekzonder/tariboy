package tasksmodule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestSupervisorSkipsSourceUnboundDuringPreparation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sources := newFakeSources(sourceJob(h, "scripts/items.sh"))
	h.sup.Sources = sources
	entered, cancelled := make(chan struct{}), make(chan struct{})
	h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}
	h.start()
	awaitBarrier(t, entered)
	sources.setJobs()
	h.nudge()
	awaitBarrier(t, cancelled)
	h.stop()
	if sources.nextID != 0 {
		t.Fatal("claimed a source using a binding read before shell setup")
	}
}

func awaitBarrier(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not reach barrier")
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

func TestSupervisorSourcePreparationLeavesNoClaimOnHandoff(t *testing.T) {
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
	if sources.nextID != 0 || len(sources.interrupted)+len(sources.done)+len(sources.pids) != 0 {
		t.Fatal("blocked preparation claimed a source")
	}
}

// FilePath runs after the source claim and before the recorder takes ownership.
type blockingImageFiles struct {
	ImageFiles
	entered, release chan struct{}
}

func (b blockingImageFiles) FilePath(name, digest, rel string) (string, error) {
	close(b.entered)
	<-b.release
	return b.ImageFiles.FilePath(name, digest, rel)
}

func TestSupervisorSourceSetupOwnsClaimThroughHandoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sources := newFakeSources(sourceJob(h, "scripts/items.sh"))
	h.sup.Sources = sources
	files := blockingImageFiles{h.sup.Images, make(chan struct{}), make(chan struct{})}
	h.sup.Images = files
	h.startWithReason(workflowHandoff)
	release := sync.OnceFunc(func() { close(files.release) })
	t.Cleanup(release)
	awaitBarrier(t, files.entered)
	h.jobs.mu.Lock()
	before := h.jobs.cancelCalls
	h.jobs.mu.Unlock()
	if !testutil.WaitFor(2*time.Second, func() bool {
		h.jobs.mu.Lock()
		defer h.jobs.mu.Unlock()
		return h.jobs.cancelCalls >= before+2
	}) {
		t.Fatal("worker stopped observing")
	}
	h.cancel()
	release()
	h.stop()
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

func TestSupervisorDefersUnavailablePreparationUntilNextPoll(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"agent", "queue", "watch", "source"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var jobs []tasks.RunJob
			if mode != "source" {
				job := checkJob(1, "DEV-1", "scripts/pass.sh")
				switch mode {
				case "agent":
					job.Run.RunAs, job.Holder = "agent", "worker"
				case "watch":
					job = spacedWatch(1, "DEV-1", "scripts/quiet.sh", time.Hour)
				}
				jobs = append(jobs, job)
			}
			h := newHarness(t, jobs...)
			sources := newFakeSources()
			if mode == "source" {
				sources.setJobs(sourceJob(h, "scripts/items.sh"))
				h.sup.Sources = sources
			}
			// Advance the clock only after several nudges and poll passes.
			now := time.Now()
			var ticks, calls atomic.Int32
			processed := make(chan struct{})
			h.sup.Clock = func() time.Time { return now.Add(time.Duration(ticks.Load()) * h.sup.Interval) }
			baseline := h.sup.BaseEnv
			h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
				if calls.Add(1) == 1 {
					context.AfterFunc(ctx, func() { close(processed) })
					return nil, errors.New("temporary unavailability")
				}
				return baseline(ctx)
			}
			h.sup.AgentRuntime = func(ctx context.Context, _ string) (string, []string, error) {
				env, err := h.sup.BaseEnv(ctx)
				return h.base, env, err
			}
			h.start()
			awaitBarrier(t, processed)
			h.jobs.mu.Lock()
			before := h.jobs.cancelCalls
			h.jobs.mu.Unlock()
			if !testutil.WaitFor(3*time.Second, func() bool {
				h.nudge()
				h.jobs.mu.Lock()
				defer h.jobs.mu.Unlock()
				return h.jobs.cancelCalls >= before+3
			}) {
				t.Fatal("worker stopped observing")
			}
			_, claimed := h.jobs.claimTime(1)
			sources.mu.Lock()
			started := sources.nextID
			sources.mu.Unlock()
			if calls.Load() != 1 || claimed || started != 0 {
				t.Fatal("transient lookup claimed work or bypassed retry interval")
			}
			ticks.Store(1)
			h.nudge()
			switch mode {
			case "source":
				if sources.await(t, 1).Verdict != tasks.VerdictItems {
					t.Fatal("source retry failed")
				}
			case "watch":
				if h.awaitCompletion(1, 5*time.Second).Verdict != tasks.VerdictQuiet {
					t.Fatal("watch retry failed")
				}
			default:
				if h.awaitCompletion(1, 5*time.Second).Verdict != tasks.VerdictPass {
					t.Fatal("check retry failed")
				}
			}
			h.stop()
			if calls.Load() != 2 {
				t.Fatalf("environment calls %d, want 2", calls.Load())
			}
		})
	}
}

func TestSupervisorSlowRetriesYieldOneSlot(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"checks", "watches", "sources", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var jobs []tasks.RunJob
			switch mode {
			case "checks", "mixed":
				jobs = append(jobs, checkJob(1, "DEV-1", "scripts/pass.sh"), checkJob(2, "DEV-2", "scripts/pass.sh"))
				if mode == "checks" {
					jobs = append(jobs, checkJob(3, "DEV-3", "scripts/pass.sh"))
				}
			case "watches":
				jobs = append(jobs, watchJob(1, "DEV-1", "scripts/quiet.sh"), watchJob(2, "DEV-2", "scripts/quiet.sh"), watchJob(3, "DEV-3", "scripts/quiet.sh"))
			}
			h := newHarness(t, jobs...)
			sources := newFakeSources()
			if mode == "sources" || mode == "mixed" {
				next := sourceJob(h, "scripts/items.sh")
				next.Queue = "NEXT"
				sources.setJobs(next)
				if mode == "sources" {
					a, b := next, next
					a.Queue, b.Queue = "ONE", "TWO"
					sources.setJobs(a, b, next)
				}
				h.sup.Sources = sources
			}
			h.sup.Parallel = 1
			baseline := h.sup.BaseEnv
			now := time.Now()
			var calls atomic.Int32
			h.sup.Clock = func() time.Time { return now.Add(time.Duration(calls.Load()) * 2 * h.sup.Interval) }
			h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
				// Each read takes longer than the previous job's retry interval.
				switch calls.Add(1) {
				case 1, 2:
					return nil, context.DeadlineExceeded
				case 3:
					return baseline(ctx)
				default:
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			h.start()
			if h.sup.Sources != nil {
				done := sources.await(t, 1)
				if len(done.Items) != 1 || done.Items[0].Description != "NEXT" {
					t.Fatal("slow retries starved the fresh source")
				}
			} else {
				select {
				case id := <-h.jobs.completed:
					if id != 3 {
						t.Fatalf("retried job %d before a fresh job", id)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("fresh script starved")
				}
			}
			h.stop()
		})
	}
}

func TestSupervisorObservesAndDispatchesWhileCheckPrepares(t *testing.T) {
	t.Parallel()
	a := checkJob(1, "DEV-1", "scripts/pass.sh")
	a.Holder, a.Run.RunAs = "worker", "agent"
	h := newHarness(t, a, checkJob(2, "DEV-2", "scripts/pass.sh"))
	h.sup.Parallel = 3
	id := workflowIdentity{Kind: tasks.RunKindWatch, ID: 3, TaskKey: "DEV-3", StartedAt: recordStart}
	state := holdWorkflow(t, h.base, id)
	h.jobs.running = []tasks.ScriptRun{{Kind: id.Kind, ID: id.ID, TaskKey: id.TaskKey, StartedAt: id.StartedAt}}
	entered, cancelled := make(chan struct{}), make(chan struct{})
	h.sup.AgentRuntime = func(ctx context.Context, _ string) (string, []string, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		return "", nil, ctx.Err()
	}
	h.start()
	awaitBarrier(t, entered)
	sealWorkflow(t, state, id.Kind, workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictQuiet}, ExitCode: new(111), FinishedAt: time.Now()})
	h.nudge()
	h.awaitCompletion(3, 5*time.Second)
	h.awaitCompletion(2, 5*time.Second)
	h.jobs.mu.Lock()
	replacement := h.jobs.jobs[0]
	replacement.Run.ID = 4
	replacement.Run.RunAs, replacement.Holder = "queue", ""
	h.jobs.jobs = []tasks.RunJob{replacement}
	h.jobs.mu.Unlock()
	h.nudge()
	awaitBarrier(t, cancelled)
	h.awaitCompletion(4, 5*time.Second)
	h.stop()
	if _, claimed := h.jobs.claimTime(1); claimed {
		t.Fatal("claimed replaced job")
	}
}

func TestSupervisorDiscardsPreparationAfterDigestChange(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	current := sourceJob(h, "scripts/items.sh")
	old := current
	old.WorkflowDigest = "old"
	sources := newFakeSources(old)
	h.sup.Sources = sources
	h.sup.Parallel = 1
	entered := make(chan struct{})
	var calls atomic.Int32
	baseline := h.sup.BaseEnv
	h.sup.BaseEnv = func(ctx context.Context) ([]string, error) {
		switch calls.Add(1) {
		case 1:
			close(entered)
			<-ctx.Done()
			return nil, nil // A late result must not apply to the new binding.
		case 2:
			rotated := current
			rotated.QueueSecrets = map[string]string{"LONG_SECRET": "rotated-test-value"}
			sources.setJobs(rotated)
		}
		return baseline(ctx)
	}
	h.start()
	awaitBarrier(t, entered)
	sources.setJobs(current)
	h.nudge()
	done := sources.await(t, 1)
	h.stop()
	if calls.Load() != 2 || sources.nextID != 1 || len(done.Items) != 1 || done.Items[0].Title != "t [redacted]" {
		t.Fatal("stale claim, duplicate preparation, or inconsistent redaction")
	}
}

// A run takes longer than the other source's interval, so there is always
// another healthy source due by the time the slot opens again.
type recurringSources struct {
	*fakeSources
	starts atomic.Int32
}

func (s *recurringSources) StartSourceRun(ctx context.Context, job tasks.SourceJob, at time.Time) (int64, error) {
	id, err := s.fakeSources.StartSourceRun(ctx, job, at)
	if err != nil {
		return 0, err
	}
	s.starts.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		s.jobs[i].Due = s.jobs[i].Key() != job.Key()
	}
	return id, nil
}

func TestSupervisorRecurringSourcesYieldToCheckRetry(t *testing.T) {
	t.Parallel()
	job := checkJob(1, "DEV-1", "scripts/pass.sh")
	job.Run.RunAs, job.Holder = "agent", "worker"
	h := newHarness(t, job)
	a := sourceJob(h, "scripts/items.sh")
	b := a
	b.Queue = "NEXT"
	sources := &recurringSources{fakeSources: newFakeSources(a, b)}
	h.sup.Sources = sources
	h.sup.Parallel = 1
	now := time.Now()
	h.sup.Clock = func() time.Time { return now.Add(time.Duration(sources.starts.Load()) * time.Minute) }
	var calls atomic.Int32
	h.sup.AgentRuntime = func(ctx context.Context, _ string) (string, []string, error) {
		if calls.Add(1) == 1 {
			return "", nil, context.DeadlineExceeded
		}
		if n := sources.starts.Load(); n != 2 {
			t.Errorf("check retried after %d source starts, want both already waiting sources first", n)
		}
		env, err := h.sup.BaseEnv(ctx)
		return h.base, env, err
	}
	h.start()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case id := <-sources.completed:
			if id > 2 && calls.Load() < 2 {
				t.Fatal("recurring source overtook an overdue retry")
			}
		case <-h.jobs.completed:
			h.stop()
			if h.jobs.completions[1].Verdict != tasks.VerdictPass || calls.Load() != 2 {
				t.Fatal("check did not recover")
			}
			return
		case <-deadline:
			t.Fatal("check retry starved")
		}
	}
}
