package agent

import (
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestAgentViewIncludesGoalProjection(t *testing.T) {
	t.Parallel()
	a := Agent{
		Name: "alice", Enabled: true, Group: "team", ImageRef: "basic:1",
		GoalEnabled: true, GoalWaitCustomerTimeoutS: 123, GoalDeliveryCooldownS: 45,
		CurrentGoalTaskKey: "TASK-a1", LastGoalDeliveryAt: "2026-12-11T10:00:00.000000000Z",
	}
	want := modproto.AgentView{
		Name: "alice", Enabled: true, Group: "team", Image: "basic:1",
		GoalEnabled: true, GoalWaitCustomerTimeoutS: 123, GoalDeliveryCooldownS: 45,
		CurrentGoalTaskKey: "TASK-a1", LastGoalDeliveryAt: "2026-12-11T10:00:00.000000000Z",
	}
	if got := a.ModuleView(); got != want {
		t.Fatalf("ModuleView = %+v; want %+v", got, want)
	}
}

func TestAgentViewDistinguishesPolicyAndAnyHalt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		errorReason  string
		status       string
		policyHalted bool
		halted       bool
	}{
		{name: "error only", errorReason: "stop on error", policyHalted: true, halted: true},
		{name: "idle only", status: IdleStopPrefix + ": 3 idle iterations", halted: true},
		{name: "both", errorReason: "stop on error", status: IdleStopPrefix + ": 3 idle iterations", policyHalted: true, halted: true},
		{name: "ordinary status", status: "working on TASK-a1"},
		{name: "no status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Agent{ErrorReason: tc.errorReason, StatusMessage: tc.status}
			got := a.ModuleView()
			if got.PolicyHalted != tc.policyHalted || got.Halted != tc.halted {
				t.Fatalf("halts = policy:%t halted:%t; want policy:%t halted:%t",
					got.PolicyHalted, got.Halted, tc.policyHalted, tc.halted)
			}
		})
	}
}

func TestAgentViewInvalidIdentityFailsEntireList(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	for _, name := range []string{"alice", "bob"} {
		if err := s.Create(Agent{Name: name, Group: "team"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"", "bad", "0123456789abcdef0123456789abcdeF", "0123456789abcdef0123456789abcdeg"} {
		if _, err := st.DB.Exec(`UPDATE agent_identities SET incarnation=? WHERE name='bob'`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get("bob"); err == nil || err == ErrNotFound {
			t.Errorf("Get with invalid incarnation %q = %v", id, err)
		}
		if got, err := s.List(); err == nil || got != nil {
			t.Errorf("List with invalid incarnation %q = %d rows, %v", id, len(got), err)
		}
		if got, err := s.ListByGroup("team"); err == nil || got != nil {
			t.Errorf("ListByGroup with invalid incarnation %q = %d rows, %v", id, len(got), err)
		}
	}
}

func TestAgentViewDuringReplacement(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	if err := s.Create(Agent{Name: "alice", ImageRef: "old", Group: "team"}); err != nil {
		t.Fatal(err)
	}
	first := readIdentity(t, st, "alice")

	checkReads := func(image string, want storedIdentity) {
		t.Helper()
		one, err := s.ModuleAgent("alice")
		if err != nil {
			t.Fatal(err)
		}
		view := one.ModuleView()
		if view.Image != image || view.Incarnation != want.id || view.EventAfter != want.after {
			t.Fatalf("ModuleAgent = %+v, want %s and %+v", view, image, want)
		}
		list, err := s.List()
		if err != nil || len(list) != 1 || list[0].ModuleView() != view {
			t.Fatalf("List = %+v, %v, want [%+v]", list, err, view)
		}
		runtime, _, err := s.RuntimeSnapshot(t.Context(), "alice")
		if err != nil || runtime.ModuleView() != view {
			t.Fatalf("RuntimeSnapshot = %+v, %v, want %+v", runtime.ModuleView(), err, view)
		}
	}

	// Hold the only writer during the read. All three readers must still
	// return the complete old snapshot until the replacement commits.
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM agents WHERE name='alice';
		INSERT INTO agents(name, image_ref, "group") VALUES ('alice', 'new', 'team')`); err != nil {
		t.Fatal(err)
	}
	checkReads("old", first)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	next := readIdentity(t, st, "alice")
	if next.id == first.id || next.after != 1 {
		t.Fatalf("replacement identity = %+v, previous = %+v", next, first)
	}
	checkReads("new", next)
	members, err := s.ListByGroup("team")
	if err != nil || len(members) != 1 {
		t.Fatalf("ListByGroup = %+v, %v", members, err)
	}
	if view := members[0].ModuleView(); view.Incarnation != next.id || view.EventAfter != next.after {
		t.Fatalf("ListByGroup = %+v, want %+v", view, next)
	}
}
