package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

var (
	beforeRemoval = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	removalTime   = time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	afterRemoval  = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
)

// finishedScript creates a one-shot script of agent at the clock's time and
// ends its run, so it has a definition, a run and an unpublished result.
func finishedScript(t *testing.T, st *Store, agent, name string) Run {
	t.Helper()
	_, run, err := st.CreateOnce(agent, CreateOnce{Name: name, Description: "d", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	code := 0
	if _, err := st.CompleteRun(agent, run.ID, Completion{Status: RunSucceeded, ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	return run
}

func removalEvent(seq int64, agent, mode string, at time.Time) modproto.Event {
	return modproto.Event{Seq: seq, Type: modproto.EventAgentRemoved, Agent: agent, TS: modkit.FormatTime(at),
		Data: map[string]any{"name": agent, "mode": mode}}
}

func agentRowCounts(t *testing.T, st *Store, agent string) [3]int {
	t.Helper()
	return [3]int{countAgentRows(t, st, "scripts", agent), countAgentRows(t, st, "script_runs", agent),
		countAgentRows(t, st, "script_result_outbox", agent)}
}

// TestRemovalEventDeletesOnlyOlderRows: remove and purge delete the agent's
// rows created at or before the event; rows of an agent created again under
// the same name after it, and rows of other agents, stay.
func TestRemovalEventDeletesOnlyOlderRows(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"remove", "purge"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			hs := newHarness(t)
			hs.clock.set(beforeRemoval)
			old := finishedScript(t, hs.st, "worker", "old")
			finishedScript(t, hs.st, "other", "other")
			hs.clock.set(afterRemoval)
			fresh := finishedScript(t, hs.st, "worker", "fresh")
			m, sup := harnessModule(t, hs)
			if err := m.onEvent(hs.st, sup, removalEvent(1, "worker", mode, removalTime)); err != nil {
				t.Fatal(err)
			}
			if _, err := hs.st.GetRun("worker", old.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("old run = %v", err)
			}
			if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{1, 1, 1} {
				t.Fatalf("worker rows after removal = %v, want only the fresh ones", got)
			}
			if _, err := hs.st.GetRun("worker", fresh.ID); err != nil {
				t.Fatalf("fresh run = %v", err)
			}
			if got := agentRowCounts(t, hs.st, "other"); got != [3]int{1, 1, 1} {
				t.Fatalf("other rows = %v", got)
			}
			// The event again changes nothing.
			if err := m.onEvent(hs.st, sup, removalEvent(1, "worker", mode, removalTime)); err != nil {
				t.Fatal(err)
			}
			if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{1, 1, 1} {
				t.Fatalf("worker rows after a repeat = %v", got)
			}
		})
	}
}

// TestRemovalEventEndsARunningScript: the active run of a removed agent is
// ended and its rows go.
func TestRemovalEventEndsARunningScript(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.grace = scriptCancelGrace / 10
	m, sup := harnessModule(t, hs)
	run := hs.runUntilLogged(t, sup, "echo started; sleep 30", "started")
	if err := m.onEvent(hs.st, sup, removalEvent(1, "worker", "remove", time.Now().Add(time.Second))); err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(5*time.Second, func() bool { return !groupAlive(*run.PID) }) {
		t.Fatal("the script of the removed agent still runs")
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{} {
		t.Fatalf("worker rows = %v", got)
	}
}

// TestRemovalEventKeepModeKeepsEverything: compose down keeps the rows.
func TestRemovalEventKeepModeKeepsEverything(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.clock.set(beforeRemoval)
	finishedScript(t, hs.st, "worker", "old")
	m, sup := harnessModule(t, hs)
	for _, e := range []modproto.Event{removalEvent(1, "worker", "keep", removalTime), removalEvent(2, "worker", "", removalTime),
		{Seq: 3, Type: modproto.EventAgentCreated, Agent: "worker", TS: modkit.FormatTime(removalTime)}} {
		if err := m.onEvent(hs.st, sup, e); err != nil {
			t.Fatal(err)
		}
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{1, 1, 1} {
		t.Fatalf("worker rows = %v", got)
	}
}

// TestRemovalDeletesAResultThatOutlivedItsScript: a result whose script was
// removed before it was sent goes with the agent.
func TestRemovalDeletesAResultThatOutlivedItsScript(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.clock.set(beforeRemoval)
	run := finishedScript(t, hs.st, "worker", "old")
	if err := hs.st.RemoveDefinition("worker", run.ScriptID); err != nil {
		t.Fatal(err)
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{0, 0, 1} {
		t.Fatalf("rows before = %v", got)
	}
	m, sup := harnessModule(t, hs)
	if err := m.onEvent(hs.st, sup, removalEvent(1, "worker", "remove", removalTime)); err != nil {
		t.Fatal(err)
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{} {
		t.Fatalf("rows after = %v", got)
	}
}

// TestExpiredCursorRemovesAgentsTheCoreNoLongerHas is Review Focus 3: after
// cursor_expired the module removes the scripts of agents absent from the
// core, and keeps the others.
func TestExpiredCursorRemovesAgentsTheCoreNoLongerHas(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	finishedScript(t, hs.st, "worker", "kept")
	finishedScript(t, hs.st, "gone", "lost")
	m, sup := harnessModule(t, hs)
	if err := m.onExpired(context.Background(), hs.core, hs.st, sup); err != nil {
		t.Fatal(err)
	}
	if got := agentRowCounts(t, hs.st, "gone"); got != [3]int{} {
		t.Fatalf("rows of the gone agent = %v", got)
	}
	if got := agentRowCounts(t, hs.st, "worker"); got != [3]int{1, 1, 1} {
		t.Fatalf("rows of the live agent = %v", got)
	}
	hs.core.mu.Lock()
	hs.core.agentsErr = errors.New("core down")
	hs.core.mu.Unlock()
	if err := m.onExpired(context.Background(), hs.core, hs.st, sup); err == nil {
		t.Fatal("onExpired ignored a failing agent list")
	}
}

// startModule runs Start on a workdir with core until the test ends and
// returns the module once it serves.
func startModule(t *testing.T, core *fakeCore, workdir string) (*Module, chan error) {
	t.Helper()
	m := New(Config{Version: "0.116.0", Self: "/nonexistent/tariboy-module-scripts", Log: discardLog()})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, modkit.Env{Workdir: workdir, Core: core}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Start did not return after its context ended")
		}
	})
	return m, done
}

// TestStartFollowsRemovalEvents: Start takes the legacy tables over, serves,
// and applies a removal event from the core's log, saving the cursor.
func TestStartFollowsRemovalEvents(t *testing.T) {
	t.Parallel()
	workdir := t.TempDir()
	clock := &testClock{}
	clock.set(beforeRemoval)
	st, err := OpenStore(filepath.Join(workdir, "scripts.db"), clock.now)
	if err != nil {
		t.Fatal(err)
	}
	finishedScript(t, st, "worker", "old")
	finishedScript(t, st, "other", "kept")
	st.Close()

	core := newFakeCore()
	core.addAgent("other", t.TempDir(), t.TempDir())
	core.addEvent(removalEvent(7, "worker", "purge", removalTime))
	m, done := startModule(t, core, workdir)
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("Start returned %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("module not ready")
	}
	for _, table := range legacyTables {
		if !core.isDone(table) {
			t.Fatalf("handover of %s not confirmed", table)
		}
	}
	h := m.Handler()
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, env := callCommand(t, h, "script.ls", map[string]any{"name": "other"})
		var list AgentScriptList
		_ = jsonUnmarshal(env.Result, &list)
		cursor := ""
		_, _ = m.with(func(s *state) (any, error) {
			cursor, _, _ = s.st.Meta(eventsCursorKey)
			return nil, nil
		})
		return list.Count == 1 && cursor == "7"
	}) {
		t.Fatal("the removal event was not applied")
	}
	_, _ = m.with(func(s *state) (any, error) {
		if got := agentRowCounts(t, s.st, "worker"); got != [3]int{} {
			t.Errorf("worker rows = %v", got)
		}
		return nil, nil
	})
}

// TestStartCleansUpAfterAnExpiredCursor: a cursor_expired answer makes Start
// remove the rows of agents the core no longer has.
func TestStartCleansUpAfterAnExpiredCursor(t *testing.T) {
	t.Parallel()
	workdir := t.TempDir()
	st, err := OpenStore(filepath.Join(workdir, "scripts.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	finishedScript(t, st, "gone", "lost")
	if err := st.SetMeta(eventsCursorKey, "3"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	core := newFakeCore()
	core.eventsErr = []error{&modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, Msg: "expired", FirstSeq: 40}}
	m, _ := startModule(t, core, workdir)
	<-m.Ready()
	if !testutil.WaitFor(10*time.Second, func() bool {
		n := -1
		_, _ = m.with(func(s *state) (any, error) {
			n = countAgentRows(t, s.st, "script_result_outbox", "gone") + countAgentRows(t, s.st, "scripts", "gone")
			return nil, nil
		})
		return n == 0
	}) {
		t.Fatal("the rows of the gone agent stayed")
	}
}

// cursorAheadWorkdir makes a module database whose event cursor is cursor,
// with a finished script of the agent gone.
func cursorAheadWorkdir(t *testing.T, cursor string) string {
	t.Helper()
	workdir := t.TempDir()
	st, err := OpenStore(filepath.Join(workdir, "scripts.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	finishedScript(t, st, "gone", "lost")
	if cursor != "" {
		if err := st.SetMeta(eventsCursorKey, cursor); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	return workdir
}

// waitCursor waits until the module's saved event cursor is want.
func waitCursor(t *testing.T, m *Module, want string) {
	t.Helper()
	var got string
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, _ = m.with(func(s *state) (any, error) {
			got, _, _ = s.st.Meta(eventsCursorKey)
			return nil, nil
		})
		return got == want
	}) {
		t.Fatalf("event cursor = %q, want %q", got, want)
	}
}

// TestStartReconcilesACursorAheadOfTheLog: the daemon database went back to
// an older copy, so the module's cursor is ahead of the log. The module
// reconciles once against the agent list, removing the rows of an agent the
// core no longer has, and reads the log from its start.
func TestStartReconcilesACursorAheadOfTheLog(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.cursorRule = true
	core.addAgent("alive", t.TempDir(), t.TempDir())
	core.addEvent(modproto.Event{Seq: 1, Type: modproto.EventAgentRemoved, Agent: "old", TS: "2026-08-01T00:00:00Z",
		Data: map[string]any{"name": "old", "mode": "keep"}})
	core.addEvent(modproto.Event{Seq: 2, Type: modproto.EventAgentRemoved, Agent: "old", TS: "2026-08-01T00:00:00Z",
		Data: map[string]any{"name": "old", "mode": "keep"}})
	m, _ := startModule(t, core, cursorAheadWorkdir(t, "12"))
	<-m.Ready()
	waitCursor(t, m, "2")
	_, _ = m.with(func(s *state) (any, error) {
		if n := countAgentRows(t, s.st, "scripts", "gone"); n != 0 {
			t.Errorf("scripts of the gone agent = %d, want 0", n)
		}
		return nil, nil
	})
	if n := core.countCalls("Agents"); n != 1 {
		t.Fatalf("reconciliations = %d, want 1", n)
	}
}

// TestStartCursorAheadOfAnEmptyLogDoesNotLoop: a cursor ahead of a log that
// never had an event expires once and goes on from 0; a fresh module (cursor
// 0, empty log) never expires.
func TestStartCursorAheadOfAnEmptyLogDoesNotLoop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, cursor string
		reconciles   int
	}{
		{"ahead", "5", 1},
		{"fresh", "", 0},
	} {
		core := newFakeCore()
		core.cursorRule = true
		m, _ := startModule(t, core, cursorAheadWorkdir(t, tc.cursor))
		<-m.Ready()
		if tc.cursor != "" {
			waitCursor(t, m, "0")
		}
		// The follower polls the empty log meanwhile; a new event arrives.
		core.addEvent(modproto.Event{Seq: 1, Type: modproto.EventAgentRemoved, Agent: "old", TS: "2026-08-01T00:00:00Z",
			Data: map[string]any{"name": "old", "mode": "keep"}})
		waitCursor(t, m, "1")
		if n := core.countCalls("Agents"); n != tc.reconciles {
			t.Fatalf("%s: reconciliations = %d, want %d", tc.name, n, tc.reconciles)
		}
	}
}

// TestStartFailsWhenTheImportFails: no serving before the legacy rows are in.
func TestStartFailsWhenTheImportFails(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.handoverErr["scripts"] = errors.New("core down")
	m := New(Config{Version: "0.116.0", Self: "/x", Log: discardLog()})
	err := m.Start(context.Background(), modkit.Env{Workdir: t.TempDir(), Core: core})
	if err == nil {
		t.Fatal("Start served without the legacy rows")
	}
	select {
	case <-m.Ready():
		t.Fatal("ready after a failed import")
	default:
	}
	if status, env := callCommand(t, m.Handler(), "script.ls", map[string]any{"name": "worker"}); status != 503 {
		t.Fatalf("ls = %d %+v", status, env.Error)
	}
}

// pendingWorkdir makes a module database with a pending one-shot run of
// worker created before removalTime: the supervisor would start it at once.
func pendingWorkdir(t *testing.T) string {
	t.Helper()
	workdir := t.TempDir()
	clock := &testClock{}
	clock.set(beforeRemoval)
	st, err := OpenStore(filepath.Join(workdir, "scripts.db"), clock.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateOnce("worker", CreateOnce{Name: "due", Description: "d", Command: "true"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	return workdir
}

// TestStartAppliesPendingRemovalsBeforeAnyRun: a removal the module missed
// while it was down is applied before the supervisor starts, so the run of
// the removed agent never starts.
func TestStartAppliesPendingRemovalsBeforeAnyRun(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.addAgent("worker", t.TempDir(), t.TempDir())
	core.addEvent(removalEvent(5, "worker", "remove", removalTime))
	m, done := startModule(t, core, pendingWorkdir(t))
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("Start returned %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("module not ready")
	}
	_, _ = m.with(func(s *state) (any, error) {
		if got := agentRowCounts(t, s.st, "worker"); got != [3]int{} {
			t.Errorf("worker rows when ready = %v", got)
		}
		if cursor, _, _ := s.st.Meta(eventsCursorKey); cursor != "5" {
			t.Errorf("cursor = %q", cursor)
		}
		return nil, nil
	})
	if n := core.countCalls("Runtime worker"); n != 0 {
		t.Fatalf("the removed agent's run asked for a runtime %d times", n)
	}
}

// TestStartFailsWhenTheEventLogCannotBeRead: no supervisor before the
// catch-up; an unreachable core fails Start like a failed import.
func TestStartFailsWhenTheEventLogCannotBeRead(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.eventsErr = []error{&modkit.CoreError{Status: http.StatusInternalServerError, Code: "internal", Msg: "internal error"}}
	m := New(Config{Version: "0.116.0", Self: "/x", Log: discardLog()})
	if err := m.Start(context.Background(), modkit.Env{Workdir: pendingWorkdir(t), Core: core}); err == nil {
		t.Fatal("Start served without catching up on the event log")
	}
	select {
	case <-m.Ready():
		t.Fatal("ready after a failed catch-up")
	default:
	}
	if n := core.countCalls("Runtime worker"); n != 0 {
		t.Fatalf("a run started: %d runtime requests", n)
	}
}

// TestStartWaitsForAnUnreachableCore: the daemon starts its modules before
// its socket listens, so an unreachable core during the catch-up is waited
// for, and Start serves once the core answers.
func TestStartWaitsForAnUnreachableCore(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.eventsErr = []error{unreachableErr(t), unreachableErr(t)}
	m := New(Config{Version: "0.116.0", Self: "/x", Log: discardLog()})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, modkit.Env{Workdir: pendingWorkdir(t), Core: core}) }()
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("Start = %v before serving, want it to wait for the core", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Start never served")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Start = %v after the context ended", err)
	}
}

// TestStartEndsCleanlyWhileWaitingForTheCore: a module stopped while it waits
// for the core returns nil, not the end of its context as an error.
func TestStartEndsCleanlyWhileWaitingForTheCore(t *testing.T) {
	t.Parallel()
	core := modkit.NewClient(filepath.Join(testutil.ShortDir(t), "missing.sock"), "token")
	m := New(Config{Version: "0.116.0", Self: "/x", Log: discardLog()})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := m.Start(ctx, modkit.Env{Workdir: pendingWorkdir(t), Core: core}); err != nil {
		t.Fatalf("Start = %v, want nil once the context ended", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Start took %s after its context ended", d)
	}
}

// TestStartAfterTheStopHookStartsNoSupervisor: module.stop came before Start
// brought the supervisor up; Start returns cleanly without starting it.
func TestStartAfterTheStopHookStartsNoSupervisor(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.addAgent("worker", t.TempDir(), t.TempDir())
	m := New(Config{Version: "0.116.0", Self: "/x", Log: discardLog()})
	if status, env := callHook(t, m.Handler(), modproto.HookModuleStop, modproto.StopRequest{Reason: modproto.StopReasonStop}); status != 200 {
		t.Fatalf("stop = %d %+v", status, env.Error)
	}
	done := make(chan error, 1)
	go func() { done <- m.Start(context.Background(), modkit.Env{Workdir: pendingWorkdir(t), Core: core}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Start kept running after the stop hook")
	}
	if n := core.countCalls("Runtime worker"); n != 0 {
		t.Fatalf("a run started: %d runtime requests", n)
	}
}

func jsonUnmarshal(raw []byte, v any) error {
	if len(raw) == 0 {
		return errors.New("empty")
	}
	return json.Unmarshal(raw, v)
}

// TestLateRemovalEventKeepsRestoredRows: the operator removes an agent (event
// at T1) and restores it under the same name at T2 before the module read the
// event. The restored rows keep the archive's created_at, older than T1, yet
// the late event leaves them alone; a removal at T3 after the restore deletes
// them and drops the record of the restore.
func TestLateRemovalEventKeepsRestoredRows(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m, sup := harnessModule(t, hs)
	hs.clock.set(afterRemoval) // T2: the restore
	if status, env := importLegacy(t, m.Handler(), "bot", "", t.TempDir(), legacyArchiveTables(t)); status != 200 {
		t.Fatalf("import = %d %+v", status, env.Error)
	}
	if v, ok, err := hs.st.Meta(restoredKey("bot")); err != nil || !ok || v != modkit.FormatTime(afterRemoval) {
		t.Fatalf("restore record = %q %v %v", v, ok, err)
	}
	if err := m.onEvent(hs.st, sup, removalEvent(1, "bot", "remove", removalTime)); err != nil { // T1 < T2
		t.Fatal(err)
	}
	if got := agentRowCounts(t, hs.st, "bot"); got != [3]int{1, 1, 1} {
		t.Fatalf("restored rows after a late removal event = %v, want kept", got)
	}
	if err := m.onEvent(hs.st, sup, removalEvent(2, "bot", "remove", afterRemoval.Add(time.Hour))); err != nil { // T3 > T2
		t.Fatal(err)
	}
	if got := agentRowCounts(t, hs.st, "bot"); got != [3]int{} {
		t.Fatalf("rows after a removal following the restore = %v, want none", got)
	}
	if _, ok, err := hs.st.Meta(restoredKey("bot")); err != nil || ok {
		t.Fatalf("restore record after the removal: present=%v err=%v", ok, err)
	}
}
