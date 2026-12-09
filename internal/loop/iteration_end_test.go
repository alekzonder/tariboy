package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/agentdir"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestManagerReportsTheIterationEndBeforeTheGoalWake(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	finish := start.Add(5 * time.Minute)
	var calls []string
	var ends []tasks.IterationEnd
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return finish },
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			calls = append(calls, "end")
			ends = append(ends, end)
			return errors.New("logged, not fatal")
		},
		IterationCompleted: func(string, string) { calls = append(calls, "completed") },
	})
	runner := m.runnerFor(agent.Agent{}).(*ShimRunner)
	runner.cfg.GoalRead("alice", "alice-1", "DEV-1", start)

	m.iterationCompleted("alice", "alice-1")
	want := tasks.IterationEnd{Agent: "alice", IterationID: "alice-1", GoalTaskKey: "DEV-1", StartedAt: start, FinishedAt: finish}
	if strings.Join(calls, ",") != "end,completed" || len(ends) != 1 || ends[0] != want {
		t.Fatalf("calls = %v ends = %#v; want the end %#v before the goal wake", calls, ends, want)
	}
	// The Goal is reported once: another completion of the same iteration, or
	// of an iteration the runner did not prepare, ran with no known Goal.
	m.iterationCompleted("alice", "alice-1")
	runner.cfg.GoalRead("alice", "alice-2", "DEV-1", start)
	m.iterationCompleted("alice", "alice-3")
	if len(ends) != 3 || ends[1].GoalTaskKey != "" || ends[2].GoalTaskKey != "" || ends[2].IterationID != "alice-3" {
		t.Fatalf("ends = %#v", ends)
	}
}

func TestManagerReportsAHarnessErrorAsAHarnessErrorEnd(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	var ends []tasks.IterationEnd
	completed := 0
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return start.Add(time.Minute) },
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			ends = append(ends, end)
			return nil
		},
		IterationCompleted: func(string, string) { completed++ },
	})
	st := &stubIterationStore{it: agent.Iteration{ID: "alice-1", Agent: "alice", Status: "harness_error"}}
	m.cfg.iterationStore = st
	m.noteIterationGoal("alice", "alice-1", "DEV-1", start)
	m.iterationCompleted("alice", "alice-1")
	// The end closes the Goal letter the harness never handled, so it does not
	// block the next Goal delivery; it is not an idle iteration.
	if len(ends) != 1 || !ends[0].HarnessError || ends[0].GoalTaskKey != "DEV-1" || completed != 1 {
		t.Fatalf("ends = %#v completed %d; want one harness-error end", ends, completed)
	}
	st.it = agent.Iteration{ID: "alice-2", Agent: "alice", Status: "done"}
	m.noteIterationGoal("alice", "alice-2", "DEV-1", start)
	m.iterationCompleted("alice", "alice-2")
	if len(ends) != 2 || ends[1].IterationID != "alice-2" || ends[1].HarnessError {
		t.Fatalf("ends = %#v", ends)
	}
}

func TestManagerReportsAGoalSelectedDuringTheIteration(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	var ends []tasks.IterationEnd
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return start.Add(time.Minute) },
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			ends = append(ends, end)
			return nil
		},
	})
	m.noteIterationGoal("alice", "alice-1", "", start)
	m.noteSelectedGoal("alice", "alice-1", "DEV-2")
	// A Goal already attached is not replaced.
	m.noteSelectedGoal("alice", "alice-1", "DEV-3")
	m.iterationCompleted("alice", "alice-1")
	if len(ends) != 1 || ends[0].GoalTaskKey != "DEV-2" || !ends[0].StartedAt.Equal(start) {
		t.Fatalf("ends = %#v", ends)
	}
}

// An iteration end whose close could not reach the core is logged at Debug;
// any other error, even beside an unreachable core, at Warn.
func TestManagerLogsAnUnreachableCoreAtIterationEndAtDebug(t *testing.T) {
	t.Parallel()
	unreachable := fmt.Errorf("close the notices of iteration alice-1: %w", unreachableErr{})
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"unreachable", errors.Join(unreachable), "level=DEBUG"},
		{"refused", errors.New("core answered 403"), "level=WARN"},
		{"unreachable and a real error", errors.Join(unreachable, errors.New("database is locked")), "level=WARN"},
	} {
		var buf bytes.Buffer
		m := NewManager(ManagerConfig{
			Clock: time.Now,
			Log:   slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			RecordIterationEnd: func(context.Context, tasks.IterationEnd) error {
				return tc.err
			},
		})
		m.noteIterationGoal("alice", "alice-1", "DEV-1", time.Now())
		m.recordIterationEnd("alice", "alice-1")
		if !strings.Contains(buf.String(), "record iteration end") || !strings.Contains(buf.String(), tc.want) {
			t.Errorf("%s: log = %q; want %s", tc.name, buf.String(), tc.want)
		}
	}
}

// unreachableErr is an error of a core that is not listening, as the module
// SDK reports it.
type unreachableErr struct{}

func (unreachableErr) Error() string         { return "core unreachable" }
func (unreachableErr) CoreUnreachable() bool { return true }

// finishedEvent is one iteration.finished event as the log holds it.
type finishedEvent struct {
	agent string
	data  modproto.IterationFinished
}

// finishedEvents returns the iteration.finished events of the log in order.
func finishedEvents(t *testing.T, s *store.Store) []finishedEvent {
	t.Helper()
	rows, err := s.DB.Query(`SELECT agent, data FROM module_events WHERE type=? ORDER BY seq`, modproto.EventIterationFinished)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []finishedEvent
	for rows.Next() {
		var e finishedEvent
		var data string
		if err := rows.Scan(&e.agent, &data); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(data), &e.data); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// awaitFinishedEvent waits for the iteration.finished event of iteration id.
func awaitFinishedEvent(t *testing.T, s *store.Store, id string) finishedEvent {
	t.Helper()
	var got finishedEvent
	if !testutil.WaitFor(5*time.Second, func() bool {
		for _, e := range finishedEvents(t, s) {
			if e.data.Iteration == id {
				got = e
				return true
			}
		}
		return false
	}) {
		t.Fatalf("no iteration.finished event for %s; events %+v", id, finishedEvents(t, s))
	}
	return got
}

// focusRunner is a runner whose first iteration is prepared with a focus: it
// reports the focus as the shim runner's GoalRead does, lets the agent select
// a Goal mid-iteration, then ends with the outcome or the error. Later
// iterations wait for their context.
type focusRunner struct {
	m          *Manager
	key        string
	at         time.Time
	selected   string
	outcome    Outcome
	err        error
	mu         sync.Mutex
	iterations []string
}

func (r *focusRunner) Run(ctx context.Context, ag agent.Agent, _, id, _ string) (Outcome, error) {
	r.mu.Lock()
	r.iterations = append(r.iterations, id)
	first := len(r.iterations) == 1
	r.mu.Unlock()
	if !first {
		<-ctx.Done()
		return Outcome{}, ctx.Err()
	}
	r.m.noteIterationGoal(ag.Name, id, r.key, r.at)
	if r.selected != "" {
		r.m.noteSelectedGoal(ag.Name, id, r.selected)
	}
	return r.outcome, r.err
}

func (r *focusRunner) first() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.iterations) == 0 {
		return ""
	}
	return r.iterations[0]
}

// runFocused runs one manual iteration of a new agent through the manager and
// returns its iteration.finished event, its row and the recorded Goal reports.
func runFocused(t *testing.T, r *focusRunner) (finishedEvent, agent.Iteration, []tasks.IterationEnd) {
	t.Helper()
	m, as, _, s := newManager(t, r)
	r.m = m
	var mu sync.Mutex
	var ends []tasks.IterationEnd
	m.cfg.RecordIterationEnd = func(_ context.Context, end tasks.IterationEnd) error {
		mu.Lock()
		ends = append(ends, end)
		mu.Unlock()
		return nil
	}
	if _, err := m.Run(registry.RunSpec{ImageRef: "basic:latest", Name: "smoke", Harness: "stub", Plugins: []string{"context"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	if _, err := m.Exec("smoke", ""); err != nil {
		t.Fatal(err)
	}
	var id string
	if !testutil.WaitFor(5*time.Second, func() bool { id = r.first(); return id != "" }) {
		t.Fatal("the iteration did not reach the runner")
	}
	ev := awaitFinishedEvent(t, s, id)
	if !testutil.WaitFor(5*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(ends) > 0 }) {
		t.Fatal("the iteration end was not recorded")
	}
	it, err := as.GetIteration("smoke", id)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return ev, it, slices.Clone(ends)
}

func TestIterationFinishedEventCarriesTheFocus(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 123456789, time.UTC)
	ev, it, ends := runFocused(t, &focusRunner{key: "K", at: at, outcome: Outcome{Status: "done", DoneFlag: true}})
	want := modproto.IterationFinished{Iteration: it.ID, FocusKey: "K", PreparedAt: "2026-12-09T10:00:00.123456789Z",
		FinishedAt: it.EndedAt, Status: "done"}
	if ev.agent != "smoke" || ev.data != want {
		t.Fatalf("event = %+v, want agent smoke and %+v", ev, want)
	}
	// The direct report stays until the module reads the event.
	if len(ends) != 1 || ends[0].GoalTaskKey != "K" || !ends[0].StartedAt.Equal(at) {
		t.Fatalf("recorded ends = %+v", ends)
	}
}

func TestIterationFinishedEventCarriesAGoalSelectedMidIteration(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ev, _, ends := runFocused(t, &focusRunner{at: at, selected: "DEV-2", outcome: Outcome{Status: "done", DoneFlag: true}})
	if ev.data.FocusKey != "DEV-2" || ev.data.Status != "done" {
		t.Fatalf("event = %+v, want the selected focus DEV-2", ev)
	}
	if len(ends) != 1 || ends[0].GoalTaskKey != "DEV-2" {
		t.Fatalf("recorded ends = %+v", ends)
	}
}

func TestIterationFinishedEventOfARunnerError(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ev, it, ends := runFocused(t, &focusRunner{key: "K", at: at, err: errors.New("harness did not start")})
	if ev.data.FocusKey != "K" || ev.data.Status != "harness_error" || ev.data.FinishedAt != it.EndedAt {
		t.Fatalf("event = %+v, row %+v; want harness_error with the focus K", ev, it)
	}
	if len(ends) != 1 || !ends[0].HarnessError || ends[0].GoalTaskKey != "K" {
		t.Fatalf("recorded ends = %+v", ends)
	}
}

// A manual run that collides with a live session creates its row already
// failed: the event has the status failed and no focus.
func TestIterationFinishedEventOfAManualCollision(t *testing.T) {
	t.Parallel()
	ag := baseAgent()
	ag.Interactive = true
	s := storetest.Open(t)
	as := agent.NewStore(s)
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(ag, as, &blockingRunner{}, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now)
	if res := e.runOnce(context.Background(), "manual", ""); res != TickError {
		t.Fatalf("runOnce = %q, want tick_error", res)
	}
	ev := finishedEvents(t, s)
	if len(ev) != 1 || ev[0].agent != "smoke" || ev[0].data.Status != "failed" || ev[0].data.FocusKey != "" ||
		ev[0].data.PreparedAt != "" || ev[0].data.FinishedAt == "" {
		t.Fatalf("events = %+v, want one failed event without a focus", ev)
	}
}

// The manager's own terminal writes (an adopted iteration's result, a shim
// that vanished, the stale-shim kill) carry the focus the memory holds for
// that iteration id, or none.
func TestIterationFinishedEventOfAManagerFinalization(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	for _, path := range finalizePaths {
		for _, remembered := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/remembered=%v", path.name, remembered), func(t *testing.T) {
				t.Parallel()
				m, as, agentsDir, s := newManager(t, &fakeRunner{})
				if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
					t.Fatal(err)
				}
				if err := as.CreateIteration(agent.Iteration{ID: "it-1", Agent: "smoke", Status: "running",
					StartedAt: store.FormatTime(at)}); err != nil {
					t.Fatal(err)
				}
				l := agentdir.New(agentsDir, "smoke")
				if err := os.MkdirAll(filepath.Dir(l.ShimSock()), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(l.ShimSock(), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if remembered {
					m.noteIterationGoal("smoke", "it-1", "K", at)
				} else {
					// The memory holds another iteration of the agent.
					m.noteIterationGoal("smoke", "it-0", "OLD", at)
				}
				if err := path.run(m, l, agentdir.LiveIteration{Agent: "smoke", ID: "it-1", ShimSock: l.ShimSock()}); err != nil {
					t.Fatal(err)
				}
				ev := finishedEvents(t, s)
				want := modproto.IterationFinished{Iteration: "it-1"}
				if remembered {
					want.FocusKey, want.PreparedAt = "K", "2026-12-09T10:00:00Z"
				}
				if len(ev) != 1 || ev[0].agent != "smoke" || ev[0].data.Iteration != want.Iteration ||
					ev[0].data.FocusKey != want.FocusKey || ev[0].data.PreparedAt != want.PreparedAt {
					t.Fatalf("events = %+v, want one with %+v", ev, want)
				}
			})
		}
	}
}
