package scheduler

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
)

// A one-shot keeps its exact instant and becomes due by time order within
// the same second: not at 10ns, but at 11ns.
func TestScheduleDueComparesSameSecondByTime(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	st := newStore(t, now)
	fire := now.Add(time.Minute + 11)
	sch, err := st.Add(Schedule{Agent: "alice", Incarnation: alice.Incarnation, Kind: "oneshot",
		Spec: fire.In(time.FixedZone("x", 3600)).Format(time.RFC3339Nano), Recipient: "agent:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if sch.NextFireAt != modkit.FormatTime(fire) || sch.CreatedAt != modkit.FormatTime(now) {
		t.Fatalf("added = %+v", sch)
	}
	if due, err := st.DueBefore(now.Add(time.Minute + 10)); err != nil || len(due) != 0 {
		t.Fatalf("due at 10ns = %+v err=%v", due, err)
	}
	if due, err := st.DueBefore(fire); err != nil || len(due) != 1 {
		t.Fatalf("due at 11ns = %+v err=%v", due, err)
	}
}

func TestNextAfterIsCanonical(t *testing.T) {
	next, ok := NextAfter("*/5 * * * *", time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC))
	if !ok || next != "2026-07-06T10:05:00.000000000Z" {
		t.Fatalf("NextAfter = %q ok=%v", next, ok)
	}
}

func newStore(t *testing.T, now time.Time) *Store {
	t.Helper()
	st, err := Open(t.TempDir(), func() time.Time { return now })
	check(t, err)
	t.Cleanup(func() { st.Close() })
	return st
}

func TestScheduleOneshotFires(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	st := newStore(t, now)
	fireAt := now.Add(time.Minute).Format(time.RFC3339)
	sch, err := st.Add(Schedule{Agent: "alice", Incarnation: alice.Incarnation, Kind: "oneshot", Spec: fireAt,
		Recipient: "agent:alice", MessageTemplate: `{"type":"wake","text":"rise"}`})
	if err != nil {
		t.Fatal(err)
	}
	if sch.ID == "" || sch.NextFireAt != modkit.FormatTime(now.Add(time.Minute)) || !sch.Enabled {
		t.Fatalf("added = %+v", sch)
	}
	// Not due yet.
	if due, _ := st.DueBefore(now); len(due) != 0 {
		t.Fatalf("premature due: %+v", due)
	}
	// Due after the fire time.
	due, err := st.DueBefore(now.Add(2 * time.Minute))
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %+v err=%v", due, err)
	}
	// Firing a oneshot disables it.
	h := &host{owner: alice}
	st.clock = func() time.Time { return now.Add(2 * time.Minute) }
	proc := &process{Store: st, core: h}
	check(t, proc.fire(t.Context(), due[0]))
	if len(h.mails) != 1 || h.mails[0].Kind != "wake" || h.mails[0].Text != "rise" || h.mails[0].Notice || h.mails[0].To != "agent:alice" {
		t.Fatal(h.mails)
	}
	if due, _ := st.DueBefore(now.Add(time.Hour)); len(due) != 0 {
		t.Fatalf("disabled oneshot still due: %+v", due)
	}
}

// TestScheduleAddSameInstantDistinctIDs uses a frozen clock (returns the SAME
// instant on every call) to prove Add cannot rely on wall-clock resolution for
// id uniqueness: two Add calls for the same agent at the same clock instant
// must still succeed with distinct ids, and both rows must persist.
func TestScheduleAddSameInstantDistinctIDs(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	st := newStore(t, now)
	fireAt := now.Add(time.Minute).Format(time.RFC3339)

	sch1, err := st.Add(Schedule{Agent: "alice", Incarnation: alice.Incarnation, Kind: "oneshot", Spec: fireAt,
		Recipient: "agent:alice", MessageTemplate: `{"type":"wake","text":"rise"}`})
	if err != nil {
		t.Fatal(err)
	}
	sch2, err := st.Add(Schedule{Agent: "alice", Incarnation: alice.Incarnation, Kind: "oneshot", Spec: fireAt,
		Recipient: "agent:alice", MessageTemplate: `{"type":"wake","text":"rise"}`})
	if err != nil {
		t.Fatal(err)
	}
	if sch1.ID == sch2.ID {
		t.Fatalf("same-instant Add calls collided on id: %s", sch1.ID)
	}
	list, err := st.List("alice", alice.Incarnation)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected both rows to persist, got %+v", list)
	}
}

func TestScheduleCronRecurs(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	st := newStore(t, now)
	sch, err := st.Add(Schedule{Agent: "alice", Incarnation: alice.Incarnation, Kind: "cron", Spec: "*/5 * * * *",
		Recipient: "agent:alice", MessageTemplate: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if sch.NextFireAt != "2026-07-06T10:05:00.000000000Z" {
		t.Fatalf("initial next_fire_at = %q", sch.NextFireAt)
	}
	// List and Cancel.
	list, _ := st.List("alice", alice.Incarnation)
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	// A different agent cannot cancel this agent's schedule.
	if err := st.Cancel("other", alice.Incarnation, sch.ID); err != ErrNotFound {
		t.Fatalf("cross-agent cancel = %v, want ErrNotFound", err)
	}
	if err := st.Cancel("alice", alice.Incarnation, sch.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.List("alice", alice.Incarnation); len(list) != 0 {
		t.Fatalf("cancel failed: %+v", list)
	}
}
