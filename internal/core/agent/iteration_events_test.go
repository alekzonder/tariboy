package agent

import (
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// eventsOfType returns the logged events of one type.
func eventsOfType(t *testing.T, st *store.Store, typ string) []loggedEvent {
	t.Helper()
	var out []loggedEvent
	for _, e := range loggedEvents(t, st) {
		if e.typ == typ {
			out = append(out, e)
		}
	}
	return out
}

// runningIteration creates the agent alice and one running iteration of it.
func runningIteration(t *testing.T, s *Store) (Iteration, string) {
	t.Helper()
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	ag, err := s.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	owner := ag.ModuleView().Incarnation
	it := Iteration{ID: "alice-1", Agent: "alice", Trigger: "interval", Status: IterationRunning,
		StartedAt: "2026-12-08T09:00:00.000Z"}
	if err := s.CreateOwnedIteration(it, owner); err != nil {
		t.Fatal(err)
	}
	return it, owner
}

func TestFinalizeRunningIterationWritesIterationEventOnce(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	it, owner := runningIteration(t, s)
	if n := len(eventsOfType(t, st, modproto.EventIterationFinished)); n != 0 {
		t.Fatalf("a running row wrote %d iteration.finished events", n)
	}
	before := *calls
	prepared := time.Date(2026, time.December, 8, 9, 0, 1, 123456789, time.UTC)
	it.Status = IterationDone
	it.EndedAt = "2026-12-08T09:05:00.000Z"
	committed, err := s.FinalizeRunningIteration(it, IterationEnd{FocusKey: "DEV-1", PreparedAt: prepared}, owner)
	if err != nil || !committed {
		t.Fatalf("FinalizeRunningIteration = %v, %v; want committed", committed, err)
	}
	ev := eventsOfType(t, st, modproto.EventIterationFinished)
	if len(ev) != 1 {
		t.Fatalf("events = %+v, want one iteration.finished", ev)
	}
	row, err := s.GetIteration("alice", "alice-1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"iteration": "alice-1", "focus_key": "DEV-1",
		"prepared_at": "2026-12-08T09:00:01.123456789Z", "finished_at": row.EndedAt, "status": "done"}
	got := ev[0]
	if got.agent != "alice" || len(got.data) != len(want) {
		t.Fatalf("event = %+v, want agent alice and data %v", got, want)
	}
	for k, v := range want {
		if got.data[k] != v {
			t.Fatalf("event data %s = %v, want %v (data %v)", k, got.data[k], v, got.data)
		}
	}
	if *calls != before+1 {
		t.Fatalf("hook calls = %d, want %d", *calls, before+1)
	}

	it.Status = IterationKilled
	committed, err = s.FinalizeRunningIteration(it, IterationEnd{FocusKey: "DEV-1"}, owner)
	if err != nil || committed {
		t.Fatalf("second FinalizeRunningIteration = %v, %v; want not committed", committed, err)
	}
	if n := len(eventsOfType(t, st, modproto.EventIterationFinished)); n != 1 || *calls != before+1 {
		t.Fatalf("events = %d, hook calls = %d after a lost terminal write; want 1 and %d", n, *calls, before+1)
	}
}

func TestIterationEventWithoutPreparationHasNoPreparedAt(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	it, owner := runningIteration(t, s)
	it.Status = IterationHarnessError
	it.EndedAt = "2026-12-08T09:05:00.000Z"
	if _, err := s.FinalizeRunningIteration(it, IterationEnd{}, owner); err != nil {
		t.Fatal(err)
	}
	ev := eventsOfType(t, st, modproto.EventIterationFinished)
	if len(ev) != 1 {
		t.Fatalf("events = %+v", ev)
	}
	if _, ok := ev[0].data["prepared_at"]; ok || ev[0].data["focus_key"] != "" || ev[0].data["status"] != "harness_error" {
		t.Fatalf("event data = %v; want no prepared_at, an empty focus key and harness_error", ev[0].data)
	}
}

func TestIterationEventFailureKeepsTheRowRunning(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	it, owner := runningIteration(t, s)
	if _, err := st.DB.Exec(`CREATE TRIGGER refuse_events BEFORE INSERT ON module_events
		BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	before := *calls
	it.Status = IterationDone
	it.EndedAt = "2026-12-08T09:05:00.000Z"
	if committed, err := s.FinalizeRunningIteration(it, IterationEnd{FocusKey: "DEV-1"}, owner); err == nil || committed {
		t.Fatalf("FinalizeRunningIteration = %v, %v; want an error", committed, err)
	}
	row, err := s.GetIteration("alice", "alice-1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != IterationRunning || row.EndedAt != "" {
		t.Fatalf("row = %s ended %q; want still running", row.Status, row.EndedAt)
	}
	failed := Iteration{ID: "alice-2", Agent: it.Agent, Trigger: "manual", Status: IterationFailed}
	if err := s.CreateOwnedIteration(failed, owner); err == nil {
		t.Fatal("terminal insert succeeded after event failure")
	}
	if _, err := s.GetIteration(it.Agent, failed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal insert was not rolled back: %v", err)
	}
	if *calls != before {
		t.Fatalf("hook called after a failed terminal write")
	}
}

func TestCreateIterationEventOnlyForATerminalRow(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	_, owner := runningIteration(t, s)
	if n := len(eventsOfType(t, st, modproto.EventIterationFinished)); n != 0 {
		t.Fatalf("a running row wrote %d events", n)
	}
	before := *calls
	failed := Iteration{ID: "alice-2", Agent: "alice", Trigger: "manual", Status: IterationFailed,
		StartedAt: "2026-12-08T09:06:00.000Z", EndedAt: "2026-12-08T09:06:00.000Z"}
	if err := s.CreateOwnedIteration(failed, owner); err != nil {
		t.Fatal(err)
	}
	ev := eventsOfType(t, st, modproto.EventIterationFinished)
	if len(ev) != 1 {
		t.Fatalf("events = %+v, want one", ev)
	}
	d := ev[0].data
	if ev[0].agent != "alice" || d["iteration"] != "alice-2" || d["focus_key"] != "" ||
		d["finished_at"] != failed.EndedAt || d["status"] != "failed" {
		t.Fatalf("event = %+v", ev[0])
	}
	if _, ok := d["prepared_at"]; ok {
		t.Fatalf("event data = %v; want no prepared_at", d)
	}
	if *calls != before+1 {
		t.Fatalf("hook calls = %d, want %d", *calls, before+1)
	}
}

func TestAppendChangedWritesAgentChanged(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	if err := s.AppendChanged("alice", "stop"); err != nil {
		t.Fatal(err)
	}
	ev := eventsOfType(t, st, modproto.EventAgentChanged)
	if len(ev) != 1 || ev[0].agent != "alice" || ev[0].data["reason"] != "stop" || len(ev[0].data) != 1 {
		t.Fatalf("events = %+v", ev)
	}
	if *calls != 1 {
		t.Fatalf("hook calls = %d, want 1", *calls)
	}
}

func TestIterationOwnerRemovedOrRecreated(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"removed", "recreated", "empty"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s, st, calls := eventStore(t)
			it, owner := runningIteration(t, s)
			if state == "empty" {
				owner = ""
			} else if err := s.Remove(it.Agent); err != nil {
				t.Fatal(err)
			}
			if state == "recreated" {
				if err := s.Create(Agent{Name: it.Agent, ImageRef: "i:latest"}); err != nil {
					t.Fatal(err)
				}
			}
			before := *calls
			failed := Iteration{ID: "alice-2", Agent: it.Agent, Trigger: "manual", Status: IterationFailed}
			if err := s.CreateOwnedIteration(failed, owner); !errors.Is(err, store.ErrAgentChanged) {
				t.Errorf("stale insert = %v, want ErrAgentChanged", err)
			}
			if _, err := s.GetIteration(it.Agent, failed.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("stale insert lookup = %v, want ErrNotFound", err)
			}
			it.Status, it.EndedAt = IterationDone, "2026-12-08T09:05:00.000Z"
			if committed, err := s.FinalizeRunningIteration(it, IterationEnd{}, owner); err != nil || committed {
				t.Errorf("stale finalize = %v, %v", committed, err)
			}
			if row, err := s.GetIteration(it.Agent, it.ID); err != nil || row.Status != IterationRunning {
				t.Errorf("retained iteration = %+v, %v", row, err)
			}
			if n := len(eventsOfType(t, st, modproto.EventIterationFinished)); n != 0 || *calls != before {
				t.Fatalf("stale writer emitted %d events and %d wakes", n, *calls-before)
			}
		})
	}
}

func TestAutomaticIterationReceipt(t *testing.T) {
	s, st, _ := eventStore(t)
	it, owner := runningIteration(t, s)
	effect := store.ModuleEffect{Publisher: "scheduler", Incarnation: owner, Effect: "iteration", Occurrence: "one", Digest: "digest"}
	valid := func(Agent) bool { return true }
	if s.CreateAutomaticIteration(it, effect, valid) == nil {
		t.Fatal("duplicate id accepted")
	}
	if done, err := effect.Recorded(st.Reader()); done || err != nil {
		t.Fatal(done, err)
	}
	it.ID = "alice-2"
	if err := s.CreateAutomaticIteration(it, effect, valid); err != nil {
		t.Fatal(err)
	}
	it.ID = "alice-3"
	if s.CreateAutomaticIteration(it, effect, valid) == nil {
		t.Fatal("repeat accepted")
	}
	if done, err := effect.Recorded(st.Reader()); !done || err != nil {
		t.Fatal(done, err)
	}
}
