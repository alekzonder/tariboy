package bundled

import modproto "github.com/alekzonder/tariboy/sdk/protocol"

// Protocol 2 binds these projections to fixed storage. A manifest cannot
// select a new field, JSON path or spending dimension.
const (
	GoalField       = modproto.AgentFieldCurrentGoalTaskKey
	LetterFocusPath = "$.task_key"
	BudgetLabel     = "task_id"
	ParentLabel     = "epic_id"
)

// LeaseLabels supplies the budget and parent values for both iteration
// preparation and a later change of focus.
func LeaseLabels(labels modproto.IterationLabels) (value, parent string) {
	return labels.TaskID, labels.EpicID
}
