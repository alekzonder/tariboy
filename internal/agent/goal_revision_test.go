package agent

import (
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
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
