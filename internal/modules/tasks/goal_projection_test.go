package tasksmodule

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// projectionCore is a narrow fake of the two core reads and the guarded field
// write. Project records an attempted write only after its revision check, so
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
	if err == nil && req.GoalConfigRevision == view.GoalConfigRevision {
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
	s := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, s, "worker")
	view.GoalConfigRevision = 4
	if goal, err := s.ReconcileAgent(context.Background(), view, goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("Goal = %#v, %v", goal, err)
	}
	core := newProjectionCore()
	core.views["worker"] = view
	core.errors = []error{errors.New("projection_conflict")}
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
	if agentCalls != 1 || len(requests) != 1 || requests[0].GoalConfigRevision != 4 {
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
	s := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, s, "worker")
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
	if req.Value != "T-1" || req.LastDeliveryAt != view.LastGoalDeliveryAt || req.GoalConfigRevision != 9 {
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
	s := goalStore(t, goalNow)
	view := testGoalView(t, s, "worker")
	core := newProjectionCore()
	core.views["worker"] = view
	worker := &ProjectionWorker{Store: s, Agents: core, Project: core.Project,
		BeforeSync: func(context.Context) error { return errors.New("drain failed") }}
	if err := worker.Sync(context.Background(), "worker"); err == nil || !strings.Contains(err.Error(), "drain failed") {
		t.Fatalf("Sync error = %v; want the drain failure", err)
	}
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
	s := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, s, "worker")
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
	return modproto.AgentView{Name: name, Enabled: true, Image: "basic:latest", GoalEnabled: true}, nil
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
			s := goalStore(t, goalNow)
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
	s := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, s, "worker")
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
