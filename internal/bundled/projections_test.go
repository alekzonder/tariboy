package bundled

import (
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestProjectionBindings(t *testing.T) {
	if GoalField != modproto.AgentFieldCurrentGoalTaskKey || LetterFocusPath != "$.task_key" {
		t.Fatal("incompatible agent or mail projection")
	}
	value, parent := LeaseLabels(modproto.IterationLabels{TaskID: "one", EpicID: "two"})
	if BudgetLabel != "task_id" || value != "one" || ParentLabel != "epic_id" || parent != "two" {
		t.Fatal("incompatible lease labels")
	}
}
