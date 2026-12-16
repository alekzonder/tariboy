package agent

import (
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	goalDeliveryOne = "2026-12-11T10:00:00.123456789Z"
	goalDeliveryTwo = "2026-12-11T11:00:00.987654321Z"
)

func TestGoalRevisionChangesOnlyOnGoalEnabledTransitions(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	if err := st.Create(Agent{Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCurrentGoal("worker", "TASK-old"); err != nil {
		t.Fatal(err)
	}
	a, err := st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 0 {
		t.Fatalf("initial revision = %d; want 0", a.GoalConfigRevision)
	}

	a.UserPrompt = "unrelated update"
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 0 {
		t.Fatalf("revision after unrelated update = %d; want 0", a.GoalConfigRevision)
	}

	a.GoalEnabled = false
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 1 || a.CurrentGoalTaskKey != "" {
		t.Fatalf("after disable: revision=%d key=%q; want 1 and empty", a.GoalConfigRevision, a.CurrentGoalTaskKey)
	}
	a.UserPrompt = "another unrelated update"
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 1 {
		t.Fatalf("revision after repeated disabled update = %d; want 1", a.GoalConfigRevision)
	}

	a.GoalEnabled = true
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 2 {
		t.Fatalf("revision after re-enable = %d; want 2", a.GoalConfigRevision)
	}
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.GoalConfigRevision != 2 {
		t.Fatalf("revision after repeated enabled update = %d; want 2", a.GoalConfigRevision)
	}
}

func TestGoalProjectionRejectsStaleRevisionAcrossDisableAndReenable(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	if err := st.Create(Agent{Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	initial := modproto.AgentFieldProjectionRequest{
		Value: "TASK-old", LastDeliveryAt: goalDeliveryOne, GoalConfigRevision: 0,
	}
	view, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, initial)
	if err != nil {
		t.Fatal(err)
	}
	if view.CurrentGoalTaskKey != "TASK-old" || view.LastGoalDeliveryAt != goalDeliveryOne || view.GoalConfigRevision != 0 {
		t.Fatalf("initial projection = %+v", view)
	}

	a, err := st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	a.GoalEnabled = false
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, initial); !errors.Is(err, ErrProjectionConflict) {
		t.Fatalf("stale projection after disable = %v; want ErrProjectionConflict", err)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.CurrentGoalTaskKey != "" || a.LastGoalDeliveryAt != goalDeliveryOne {
		t.Fatalf("stale write changed disabled projection: %+v", a)
	}

	a.GoalEnabled = true
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, initial); !errors.Is(err, ErrProjectionConflict) {
		t.Fatalf("stale projection after re-enable = %v; want ErrProjectionConflict", err)
	}
	current := modproto.AgentFieldProjectionRequest{
		Value: "TASK-new", LastDeliveryAt: goalDeliveryTwo, GoalConfigRevision: 2,
	}
	view, err = st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, current)
	if err != nil {
		t.Fatal(err)
	}
	if view.CurrentGoalTaskKey != "TASK-new" || view.LastGoalDeliveryAt != goalDeliveryTwo || view.GoalConfigRevision != 2 {
		t.Fatalf("current projection = %+v", view)
	}
	a, err = st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if a.CurrentGoalTaskKey != "TASK-new" || a.LastGoalDeliveryAt != goalDeliveryTwo || a.GoalConfigRevision != 2 {
		t.Fatalf("stored projection = %+v", a)
	}
}

func TestGoalProjectionAllowsCurrentEmptyClearAndValidatesStateAndTime(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	if err := st.Create(Agent{Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	a, err := st.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	a.GoalEnabled = false
	if err := st.Update(a); err != nil {
		t.Fatal(err)
	}

	disabled := modproto.AgentFieldProjectionRequest{
		Value: "TASK-no", LastDeliveryAt: goalDeliveryTwo, GoalConfigRevision: 1,
	}
	if _, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, disabled); !errors.Is(err, ErrGoalDisabled) {
		t.Fatalf("non-empty projection while disabled = %v; want ErrGoalDisabled", err)
	}
	disabled.Value = ""
	view, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, disabled)
	if err != nil {
		t.Fatal(err)
	}
	if view.CurrentGoalTaskKey != "" || view.LastGoalDeliveryAt != goalDeliveryTwo || view.GoalConfigRevision != 1 {
		t.Fatalf("empty clear = %+v", view)
	}

	badTime := disabled
	badTime.LastDeliveryAt = "2026-12-11T11:00:00Z"
	if _, err := st.ProjectAgentField("worker", modproto.AgentFieldCurrentGoalTaskKey, badTime); !errors.Is(err, store.ErrBadTime) {
		t.Fatalf("non-canonical delivery time = %v; want store.ErrBadTime", err)
	}
	if _, err := st.ProjectAgentField("ghost", modproto.AgentFieldCurrentGoalTaskKey, disabled); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing agent = %v; want ErrNotFound", err)
	}
}

func TestGoalProjectionRollsBackOnFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, setup string
		missing     bool
	}{
		{"missing identity", `DELETE FROM agent_identities WHERE name='worker'`, true},
		{"invalid identity after update", `CREATE TRIGGER damage_identity AFTER UPDATE ON agents BEGIN
			UPDATE agent_identities SET incarnation='invalid' WHERE name=NEW.name;
		END`, false},
		{"commit rejected", `CREATE TABLE deferred_check (
			name TEXT REFERENCES agents(name) DEFERRABLE INITIALLY DEFERRED
		);
		CREATE TRIGGER reject_commit AFTER UPDATE ON agents BEGIN
			INSERT INTO deferred_check VALUES ('missing');
		END`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openStore(t)
			if err := st.Create(Agent{Name: "worker"}); err != nil {
				t.Fatal(err)
			}
			const field = modproto.AgentFieldCurrentGoalTaskKey
			before, err := st.ProjectAgentField("worker", field, modproto.AgentFieldProjectionRequest{
				Value: "TASK-current", LastDeliveryAt: goalDeliveryOne,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.db.Exec(tc.setup); err != nil {
				t.Fatal(err)
			}
			got, err := st.ProjectAgentField("worker", field, modproto.AgentFieldProjectionRequest{
				Value: "TASK-bad", LastDeliveryAt: goalDeliveryTwo,
			})
			if err == nil || errors.Is(err, ErrNotFound) || got != (modproto.AgentView{}) {
				t.Fatalf("failed projection returned %+v, %v", got, err)
			}
			var key, stamp, id string
			err = st.db.QueryRow(`SELECT current_goal_task_key, last_goal_delivery_at, COALESCE(incarnation, '')
				FROM agents LEFT JOIN agent_identities USING(name) WHERE name='worker'`).Scan(&key, &stamp, &id)
			if err != nil {
				t.Fatal(err)
			}
			if key != before.CurrentGoalTaskKey || stamp != before.LastGoalDeliveryAt {
				t.Fatalf("failed projection changed pair to (%q, %q)", key, stamp)
			}
			if (tc.missing && id != "") || (!tc.missing && id != before.Incarnation) {
				t.Fatalf("failed projection changed identity to %q", id)
			}
		})
	}
}
