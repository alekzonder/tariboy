package tasksmodule

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// projectionCore is a narrow fake of the two core reads and the guarded field
// write. Project counts a write only when both guards match, so
// the tests can distinguish an attempted stale PUT from a published write.
type projectionCore struct {
	mu          sync.Mutex
	views       map[string]modproto.AgentView
	list        []modproto.AgentView
	calls       []string
	requests    []modproto.AgentFieldProjectionRequest
	errors      []error
	writes      int
	agentCalls  int
	agentsCalls int
	projectHook func(call int, req modproto.AgentFieldProjectionRequest)
	notify      chan struct{}
}

func newProjectionCore() *projectionCore {
	return &projectionCore{views: map[string]modproto.AgentView{}, notify: make(chan struct{}, 16)}
}

func (c *projectionCore) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agentCalls++
	c.calls = append(c.calls, "agent")
	return c.views[name], nil
}

func (c *projectionCore) Agents(context.Context) ([]modproto.AgentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agentsCalls++
	c.calls = append(c.calls, "agents")
	return append([]modproto.AgentView(nil), c.list...), nil
}

func (c *projectionCore) Project(_ context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	c.mu.Lock()
	call := len(c.requests) + 1
	c.calls = append(c.calls, "project")
	c.requests = append(c.requests, req)
	hook := c.projectHook
	view := c.views[agent]
	var err error
	if call <= len(c.errors) {
		err = c.errors[call-1]
	}
	if err == nil && (req.GoalConfigRevision != view.GoalConfigRevision || req.Incarnation != view.Incarnation) {
		err = &modkit.CoreError{Status: 409, Code: "projection_conflict", Msg: "projection_conflict"}
	}
	if err == nil {
		c.writes++
	}
	c.mu.Unlock()
	if hook != nil {
		hook(call, req)
	}
	select {
	case c.notify <- struct{}{}:
	default:
	}
	return view, err
}

func (c *projectionCore) snapshot() (calls []string, requests []modproto.AgentFieldProjectionRequest, writes, agentCalls, agentsCalls int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...), append([]modproto.AgentFieldProjectionRequest(nil), c.requests...), c.writes, c.agentCalls, c.agentsCalls
}

// TestProjectionSyncCapturesViewBeforeDrain pins the fail-closed order: the
// one Agent read happens before BeforeSync, and a configuration transition
// after that read cannot make the worker refresh into the new generation.
func TestProjectionSyncCapturesViewBeforeDrain(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	view.GoalConfigRevision = 4
	if goal, err := s.ReconcileAgent(context.Background(), view, goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("Goal = %#v, %v", goal, err)
	}
	core := newProjectionCore()
	core.views["worker"] = view
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
	worker.BeforeSync = func(context.Context) error {
		core.mu.Lock()
		changed := core.views["worker"]
		changed.GoalConfigRevision = 5
		core.views["worker"] = changed
		core.calls = append(core.calls, "before")
		core.mu.Unlock()
		return nil
	}

	err := worker.Sync(context.Background(), "worker")
	if err == nil || !strings.Contains(err.Error(), "projection_conflict") {
		t.Fatalf("Sync error = %v; want projection_conflict", err)
	}
	calls, requests, writes, agentCalls, _ := core.snapshot()
	if got := strings.Join(calls, ","); got != "agent,before,project" {
		t.Fatalf("calls = %s; want one captured read before the drain and no refresh", got)
	}
	if agentCalls != 1 || len(requests) != 1 || requests[0].GoalConfigRevision != 4 || requests[0].Incarnation != view.Incarnation {
		t.Fatalf("Agent calls %d, requests %+v; want one captured revision 4", agentCalls, requests)
	}
	if writes != 0 {
		t.Fatal("a stale revision published a Goal")
	}
}

// TestProjectionSyncAllSeedsMissingRowsWithCapturedViews proves that old
// archives are seeded only after all views were captured, and no second core
// read replaces those views after the barrier.
func TestProjectionSyncAllSeedsMissingRowsWithCapturedViews(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	view.CurrentGoalTaskKey = "T-1"
	view.LastGoalDeliveryAt = "2026-12-11T10:00:00.000000000Z"
	view.GoalConfigRevision = 9
	core := newProjectionCore()
	core.views["worker"] = view
	core.list = []modproto.AgentView{view}
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
	worker.BeforeSync = func(context.Context) error {
		core.mu.Lock()
		changed := core.views["worker"]
		changed.CurrentGoalTaskKey = "T-other"
		core.views["worker"] = changed
		core.calls = append(core.calls, "before")
		core.mu.Unlock()
		return nil
	}
	if err := worker.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRowForProjection(t, s, "T-1", view.LastGoalDeliveryAt)
	calls, requests, _, agentCalls, agentsCalls := core.snapshot()
	if got := strings.Join(calls, ","); got != "agents,before,project" {
		t.Fatalf("calls = %s; want all views captured before the barrier", got)
	}
	if agentCalls != 0 || agentsCalls != 1 || len(requests) != 1 {
		t.Fatalf("reads Agent=%d Agents=%d, requests=%d", agentCalls, agentsCalls, len(requests))
	}
	req := requests[0]
	if req.Value != "T-1" || req.LastDeliveryAt != view.LastGoalDeliveryAt || req.GoalConfigRevision != 9 || req.Incarnation != view.Incarnation {
		t.Fatalf("projection request = %+v; want the captured pair and revision", req)
	}
}

func assertGoalStateRowForProjection(t *testing.T, s *GoalStore, wantKey, wantDelivery string) {
	t.Helper()
	var key, delivery string
	if err := s.db.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = 'worker'`).Scan(&key, &delivery); err != nil {
		t.Fatal(err)
	}
	if key != wantKey || delivery != wantDelivery {
		t.Fatalf("owned Goal state = (%q, %q); want (%q, %q)", key, delivery, wantKey, wantDelivery)
	}
}

// TestProjectionSyncBeforeSyncErrorSkipsProjection proves a failed drain
// aborts this attempt instead of publishing state whose events were not applied.
func TestProjectionSyncBeforeSyncErrorSkipsProjection(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	view := testGoalView(t, base, "worker")
	core := newProjectionCore()
	core.views["worker"] = view
	core.list = []modproto.AgentView{view}
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project,
		BeforeSync: func(context.Context) error { return errors.New("drain failed") }}
	if err := worker.Sync(context.Background(), "worker"); err == nil || !strings.Contains(err.Error(), "drain failed") {
		t.Fatalf("Sync error = %v; want the drain failure", err)
	}
	if err := worker.SyncAll(t.Context()); err == nil || !strings.Contains(err.Error(), "drain failed") {
		t.Fatalf("SyncAll error = %v; want the drain failure", err)
	}
	assertNoProjectionSeed(t, s)
	_, requests, _, agentCalls, _ := core.snapshot()
	if agentCalls != 1 || len(requests) != 0 {
		t.Fatalf("Agent calls %d, projection calls %d; want captured read and no PUT", agentCalls, len(requests))
	}
}

// TestProjectionWorkerRetriesOnlyTheLatestCommittedPair exercises Run with an
// injected retry clock. The first attempt fails after the T-1 commit. T-2 and
// its delivery commit before the one-second retry, which publishes exactly
// that newest pair once; the superseded value is never published.
func TestProjectionWorkerRetriesOnlyTheLatestCommittedPair(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	view.GoalConfigRevision = 7
	core := newProjectionCore()
	core.views["worker"] = view
	core.errors = []error{modkit.ErrCoreNotReady, nil}
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
	s.SetProjectionSink(worker)

	retry := make(chan time.Time, 1)
	armed := make(chan struct{})
	var firstArm sync.Once
	var delay time.Duration
	var clockMu sync.Mutex
	current := goalNow
	worker.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return current
	}
	// Committing a new Goal can rearm the retry before the clock advances.
	worker.after = func(d time.Duration) <-chan time.Time {
		firstArm.Do(func() {
			delay = d
			close(armed)
		})
		return retry
	}
	wait := func(ch <-chan struct{}, event string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", event)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	stop := func() {
		cancel()
		wait(done, "projection worker shutdown")
	}
	t.Cleanup(stop)
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	if goal, err := s.ReconcileAgent(ctx, view, goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("initial Goal = %#v, %v", goal, err)
	}
	wait(core.notify, "initial projection")
	wait(armed, "retry timer")
	if delay != time.Second {
		t.Fatalf("unreachable retry delay = %s; want 1s", delay)
	}
	_, first, _, _, _ := core.snapshot()
	if len(first) != 1 || first[0].Value != "T-1" {
		t.Fatalf("first projection = %+v; want committed T-1", first)
	}

	seedTask(t, s, "T-2", "agent:worker", "P0", "open", "2026-09-02T00:00:00Z")
	if goal, err := s.ReconcileAgent(ctx, view, goalNow); err != nil || goal.TaskKey != "T-2" {
		t.Fatalf("latest Goal = %#v, %v", goal, err)
	}
	if err := s.MarkGoalDelivered(ctx, view, goalNow); err != nil {
		t.Fatal(err)
	}
	clockMu.Lock()
	current = current.Add(time.Second)
	clockMu.Unlock()
	retry <- current
	wait(core.notify, "retried projection")
	stop()

	_, requests, _, _, _ := core.snapshot()
	if len(requests) != 2 {
		t.Fatalf("projection calls = %d; want one failure and one latest success", len(requests))
	}
	latest := requests[1]
	if latest.Value != "T-2" || latest.LastDeliveryAt != "2026-09-03T12:00:00.000000000Z" || latest.GoalConfigRevision != 7 {
		t.Fatalf("latest projection = %+v; want T-2 with its delivery and captured revision", latest)
	}
}

// stubAgentReader answers one configured Agent error, or a bare view.
type stubAgentReader struct{ agentErr error }

func (r stubAgentReader) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	if r.agentErr != nil {
		return modproto.AgentView{}, r.agentErr
	}
	return modproto.AgentView{Name: name, Incarnation: "0123456789abcdef0123456789abcdef", Enabled: true, Image: "basic:latest", GoalEnabled: true}, nil
}

func (r stubAgentReader) Agents(context.Context) ([]modproto.AgentView, error) { return nil, nil }

// A pending entry for a deleted agent is dropped on 404, not retried and
// warned about every minute: whether the 404 comes from reading the agent
// or from projecting onto it, the generation and its retry leave the
// worker, and no warning is logged.
func TestProjectionWorkerDropsDeletedAgentPending(t *testing.T) {
	t.Parallel()
	notFound := &modkit.CoreError{Status: 404, Code: "not_found", Msg: "agent gone does not exist"}
	cases := []struct {
		name    string
		reader  stubAgentReader
		project func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
	}{
		{"agent read answers 404", stubAgentReader{agentErr: notFound},
			func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
				t.Fatal("Project was called for a deleted agent whose read already answered 404")
				return modproto.AgentView{}, nil
			}},
		{"projection write answers 404", stubAgentReader{},
			func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
				return modproto.AgentView{}, notFound
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := goalStore(t, goalNow)
			var logs strings.Builder
			worker := &ProjectionWorker{Store: s, Agents: tc.reader, Project: tc.project,
				Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
			worker.Enqueue("gone")
			worker.syncReady(context.Background())
			worker.mu.Lock()
			_, pending := worker.pending["gone"]
			_, retry := worker.retryAt["gone"]
			worker.mu.Unlock()
			if pending || retry {
				t.Fatalf("pending=%v retry=%v after a 404; want the deleted agent's entry dropped", pending, retry)
			}
			if _, ok := worker.nextDelay(); ok {
				t.Fatal("a retry is scheduled for a deleted agent")
			}
			if strings.Contains(logs.String(), "level=WARN") {
				t.Fatalf("logs = %q; want no warning for a dropped deleted agent", logs.String())
			}
		})
	}
}

// TestProjectionWorkerBoundsCoreAnswerRetry checks the non-transport failure
// cadence without waiting a real minute.
func TestProjectionWorkerBoundsCoreAnswerRetry(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	core := newProjectionCore()
	core.views["worker"] = view
	core.errors = []error{errors.New("core answered 409 projection_conflict")}
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
	s.SetProjectionSink(worker)
	worker.now = func() time.Time { return goalNow }
	after := make(chan time.Duration, 1)
	worker.after = func(d time.Duration) <-chan time.Time {
		after <- d
		return make(chan time.Time)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	if _, err := s.ReconcileAgent(ctx, view, goalNow); err != nil {
		t.Fatal(err)
	}
	<-core.notify
	if delay := <-after; delay != time.Minute {
		t.Fatalf("core-answer retry delay = %s; want one minute", delay)
	}
	cancel()
	<-done
}

func assertNoProjectionSeed(t *testing.T, s *GoalStore) {
	t.Helper()
	var rows int
	if err := s.db.QueryRow("SELECT count(*) FROM task_agent_goals").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("owned rows = %d, %v; want no seed", rows, err)
	}
}

func TestProjectionRejectsInvalidCaptureBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, agent, incarnation string
	}{
		{"missing incarnation", "worker", ""},
		{"invalid incarnation", "worker", "abcd"},
		{"missing name", "", "0123456789abcdef0123456789abcdef"},
		{"blank name", " ", "0123456789abcdef0123456789abcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, base := goalStore(t, goalNow)
			seedAgent(t, base, "first", goalNow)
			core := newProjectionCore()
			bad := modproto.AgentView{Name: tc.agent, Incarnation: tc.incarnation}
			core.views[tc.agent] = bad
			core.list = []modproto.AgentView{testGoalView(t, base, "first"), bad}
			w := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
			if err := w.Sync(t.Context(), tc.agent); err == nil {
				t.Error("Sync accepted invalid view")
			}
			if err := w.SyncAll(t.Context()); err == nil {
				t.Error("SyncAll accepted invalid second view")
			}
			_, requests, _, _, _ := core.snapshot()
			if len(requests) != 0 {
				t.Errorf("projection attempted with invalid capture: %+v", requests)
			}
			assertNoProjectionSeed(t, s)
		})
	}
}

func TestProjectionRejectsMismatchedAgent(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	core := newProjectionCore()
	core.views["other"] = testGoalView(t, base, "worker")
	w := &ProjectionWorker{Store: s, Agents: core, Project: core.Project}
	err := w.Sync(t.Context(), "other")
	_, requests, _, _, _ := core.snapshot()
	if err == nil || len(requests) != 0 {
		t.Fatalf("mismatched view: err %v, requests %+v", err, requests)
	}
}

func TestProjectionRejectsReplacementDuringDrain(t *testing.T) {
	t.Parallel()
	for _, all := range []bool{false, true} {
		name := "Sync"
		if all {
			name = "SyncAll"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, base := openGoalStore(t)
			seedAgent(t, base, "worker", goalNow)
			old := testGoalView(t, base, "worker")
			agents := agent.NewStore(base)
			tokens, token := embeddedTasksToken(t)
			api := moduleapi.New(moduleapi.Config{Tokens: tokens, Agents: moduleapi.NewStoreReader(agents, nil), Fields: agents})
			t.Cleanup(api.StopOperations)
			var reads atomic.Int32
			core := &lateCore{}
			core.bind(moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					reads.Add(1)
				}
				api.ServeHTTP(w, r)
			}), token))
			w := &ProjectionWorker{Store: s, Agents: core, Project: core.ProjectAgentField}
			syncGoal := func() error { return w.Sync(t.Context(), "worker") }
			if all {
				syncGoal = func() error { return w.SyncAll(t.Context()) }
			}
			const stamp = "2026-12-11T10:00:00.123456789Z"
			var next modproto.AgentView
			w.BeforeSync = func(context.Context) error {
				if reads.Load() != 1 {
					t.Fatalf("reads before drain = %d, want one", reads.Load())
				}
				if err := agents.Delete("worker"); err != nil {
					return err
				}
				seedAgent(t, base, "worker", goalNow)
				if _, err := base.DB.Exec(`UPDATE agents SET current_goal_task_key='T-new', last_goal_delivery_at=? WHERE name='worker'`, stamp); err != nil {
					return err
				}
				next = testGoalView(t, base, "worker")
				if next.Incarnation == old.Incarnation || next.GoalConfigRevision != old.GoalConfigRevision {
					t.Fatal("expected a replacement at the same revision")
				}
				// The replacement already owns a row, so no lazy seed can affect this test.
				_, err := s.db.Exec(`INSERT INTO task_agent_goals(agent,current_task_key,last_delivery_at) VALUES ('worker','T-local','')`)
				return err
			}
			err := syncGoal()
			var conflict *modkit.CoreError
			if !errors.As(err, &conflict) || conflict.Status != 409 || conflict.Code != "projection_conflict" {
				t.Errorf("stale projection = %v, want 409 projection_conflict", err)
			}
			if got := testGoalView(t, base, "worker"); got != next || reads.Load() != 1 {
				t.Fatalf("replacement after stale write = %+v, reads=%d; want %+v and one read", got, reads.Load(), next)
			}
			assertGoalStateRowForProjection(t, s, "T-local", "")
			// A later pass must read both the new identity and the latest owned
			// pair. An explicit clear still overrides the projected task key.
			const delivered = "2026-12-11T11:00:00.987654321Z"
			if _, err := s.db.Exec(`UPDATE task_agent_goals SET current_task_key='',last_delivery_at=? WHERE agent='worker'`, delivered); err != nil {
				t.Fatal(err)
			}
			w.BeforeSync = nil
			if err := syncGoal(); err != nil {
				t.Fatal(err)
			}
			next.CurrentGoalTaskKey, next.LastGoalDeliveryAt = "", delivered
			if got := testGoalView(t, base, "worker"); got != next || reads.Load() != 2 {
				t.Fatalf("retry = %+v, reads=%d; want %+v and two reads", got, reads.Load(), next)
			}
		})
	}
}
