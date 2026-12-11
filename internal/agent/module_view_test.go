package agent

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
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
