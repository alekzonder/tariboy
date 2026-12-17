package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The runner the manager builds asks mail.tidy, through the manager's own
// hook, before it reads the letters of a preparation.
func TestManagerPassesTidyMailToItsRunners(t *testing.T) {
	t.Parallel()
	var asked []string
	m := NewManager(ManagerConfig{TidyMail: func(_ context.Context, agentName string) (bool, error) {
		asked = append(asked, agentName)
		return true, nil
	}})
	runner := m.runnerFor(agent.Agent{}).(*ShimRunner)
	if runner.cfg.TidyMail == nil {
		t.Fatal("the runner has no TidyMail")
	}
	if _, err := runner.cfg.TidyMail(context.Background(), "alice"); err != nil || strings.Join(asked, ",") != "alice" {
		t.Fatalf("tidy = %v, asked %v; want the manager's hook", err, asked)
	}
}

// After the terminal write of an iteration committed, the focus memory
// forgets it; an entry of another iteration of the agent stays.
func TestIterationFinishedForgetsTheFocusOfThatIteration(t *testing.T) {
	t.Parallel()
	m := NewManager(ManagerConfig{})
	m.noteIterationGoal("alice", "alice-2", "DEV-1", time.Now())
	m.iterationFinished("alice", "alice-1")
	if key, ok := m.iterationTask("alice", "alice-2"); !ok || key != "DEV-1" {
		t.Fatalf("memory = %q, %v; the end of another iteration removed it", key, ok)
	}
	m.iterationFinished("alice", "alice-2")
	if _, ok := m.iterationTask("alice", "alice-2"); ok {
		t.Fatal("the memory still holds a finished iteration")
	}
}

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

// finishedStatuses is the statuses of the iteration.finished events of
// iteration id, joined by commas: one terminal write gives one status.
func finishedStatuses(t *testing.T, s *store.Store, id string) string {
	t.Helper()
	var out []string
	for _, e := range finishedEvents(t, s) {
		if e.data.Iteration == id {
			out = append(out, e.data.Status)
		}
	}
	return strings.Join(out, ",")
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
// a Goal mid-iteration (the tasks module's POST iterations/focus on a live
// lease of tokens), then ends with the outcome or the error. Later iterations
// wait for their context.
type focusRunner struct {
	m          *Manager
	tokens     *aiproxy.TokenRegistry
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
		if _, err := r.tokens.Mint(aiproxy.Attribution{Agent: ag.Name, Iteration: id}); err != nil {
			return Outcome{}, err
		}
		if leases, set := r.m.SetIterationFocus(ag.Name, id, r.selected, r.selected, r.selected); leases != 1 || !set.Key {
			return Outcome{}, fmt.Errorf("iteration focus = %d %+v", leases, set)
		}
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
// returns its iteration.finished event and its row. Once the terminal write
// committed, the focus memory forgot the iteration.
func runFocused(t *testing.T, r *focusRunner) (finishedEvent, agent.Iteration) {
	t.Helper()
	m, as, _, s := newManager(t, r)
	r.m = m
	if r.selected != "" {
		r.tokens = aiproxy.NewTokenRegistry(nil)
		m.cfg.Proxy = aiproxy.New(aiproxy.Config{Tokens: r.tokens})
	}
	if _, err := m.Run(dispatch.RunSpec{ImageRef: "basic:latest", Name: "smoke", Harness: "stub", Capabilities: []string{"context"}}); err != nil {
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
	if !testutil.WaitFor(5*time.Second, func() bool { _, ok := m.iterationTask("smoke", id); return !ok }) {
		t.Fatalf("the focus memory still holds %s after its end", id)
	}
	it, err := as.GetIteration("smoke", id)
	if err != nil {
		t.Fatal(err)
	}
	return ev, it
}

func TestIterationFinishedEventCarriesTheFocus(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 123456789, time.UTC)
	ev, it := runFocused(t, &focusRunner{key: "K", at: at, outcome: Outcome{Status: "done", DoneFlag: true}})
	want := modproto.IterationFinished{Iteration: it.ID, FocusKey: "K", PreparedAt: "2026-12-09T10:00:00.123456789Z",
		FinishedAt: it.EndedAt, Status: "done"}
	if ev.agent != "smoke" || ev.data != want {
		t.Fatalf("event = %+v, want agent smoke and %+v", ev, want)
	}
}

func TestIterationFinishedEventCarriesAGoalSelectedMidIteration(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ev, _ := runFocused(t, &focusRunner{at: at, selected: "DEV-2", outcome: Outcome{Status: "done", DoneFlag: true}})
	if ev.data.FocusKey != "DEV-2" || ev.data.Status != "done" {
		t.Fatalf("event = %+v, want the selected focus DEV-2", ev)
	}
}

func TestIterationFinishedEventOfARunnerError(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ev, it := runFocused(t, &focusRunner{key: "K", at: at, err: errors.New("harness did not start")})
	if ev.data.FocusKey != "K" || ev.data.Status != "harness_error" || ev.data.FinishedAt != it.EndedAt {
		t.Fatalf("event = %+v, row %+v; want harness_error with the focus K", ev, it)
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
	ag = persistedAgent(t, as, ag.Name)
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
// that iteration id, or none; after the commit the memory forgot that
// iteration and kept an entry of another.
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
				owner := persistedAgent(t, as, "smoke").ModuleView().Incarnation
				if err := path.run(m, l, agentdir.LiveIteration{Agent: "smoke", ID: "it-1", ShimSock: l.ShimSock()}, owner); err != nil {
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
				if _, ok := m.iterationTask("smoke", "it-1"); ok {
					t.Fatal("the memory still holds it-1 after its terminal write")
				}
				if key, ok := m.iterationTask("smoke", "it-0"); !remembered && (!ok || key != "OLD") {
					t.Fatalf("memory of it-0 = %q, %v; the end of it-1 removed it", key, ok)
				}
			})
		}
	}
}

func TestIterationOwnerCannotFinalizeAfterReplacement(t *testing.T) {
	t.Parallel()
	for _, path := range finalizePaths {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			m, as, dir, s := newManager(t, &fakeRunner{})
			ag := baseAgent()
			if err := as.Create(ag); err != nil {
				t.Fatal(err)
			}
			owner := persistedAgent(t, as, ag.Name).ModuleView().Incarnation
			if err := as.Remove(ag.Name); err != nil {
				t.Fatal(err)
			}
			if err := as.Create(ag); err != nil {
				t.Fatal(err)
			}
			l := agentdir.New(dir, ag.Name).WithRuntime(m.cfg.RuntimeDir)
			li := agentdir.LiveIteration{Agent: ag.Name, ID: "it-1", ShimSock: l.ShimSock()}
			if err := as.CreateIteration(agent.Iteration{ID: li.ID, Agent: ag.Name, Status: agent.IterationRunning}); err != nil {
				t.Fatal(err)
			}
			m.noteIterationGoal(li.Agent, li.ID, "NEW", time.Now())
			if err := path.run(m, l, li, owner); err != nil {
				t.Fatal(err)
			}
			if it, err := as.GetIteration(li.Agent, li.ID); err != nil || it.Status != agent.IterationRunning {
				t.Fatalf("replacement row = %+v, %v", it, err)
			}
			if key, ok := m.iterationTask(li.Agent, li.ID); !ok || key != "NEW" || len(finishedEvents(t, s)) != 0 {
				t.Fatal("stale worker cleared focus or signaled completion")
			}
		})
	}
}
