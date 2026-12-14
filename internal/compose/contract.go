// Package compose reconciles a Compose file through the daemon client.
package compose

import composefile "github.com/alekzonder/tariboy/internal/composefile"

// The planner works directly with the shared YAML types.
type (
	File          = composefile.File
	AgentSpec     = composefile.AgentSpec
	BudgetSpec    = composefile.BudgetSpec
	GoalSpec      = composefile.GoalSpec
	GroupSpec     = composefile.GroupSpec
	HarnessSpec   = composefile.HarnessSpec
	ImageSpec     = composefile.ImageSpec
	LoopSpec      = composefile.LoopSpec
	RetentionSpec = composefile.RetentionSpec
	SecretSpec    = composefile.SecretSpec
	SourceSpec    = composefile.SourceSpec
	StoreSpec     = composefile.StoreSpec
	TariboySpec   = composefile.TariboySpec
	TaskQueueSpec = composefile.TaskQueueSpec
	TriggerSpec   = composefile.TriggerSpec
	WorkflowRef   = composefile.WorkflowRef
	WorkflowSpec  = composefile.WorkflowSpec
)

func Parse(b []byte) (File, error) { return composefile.Parse(b) }

func ParseWorkflowRef(s string) (WorkflowRef, error) { return composefile.ParseWorkflowRef(s) }

func normalizeAgentNames(names []string) []string { return composefile.NormalizeAgentNames(names) }

// queueWorkflowRef returns the workflow of a queue; in version 2 a bare NAME
// takes the tag of its workflows entry, so the queue follows that tag.
func queueWorkflowRef(q TaskQueueSpec, entries map[string]WorkflowSpec) (WorkflowRef, bool, error) {
	ref, declared, err := q.WorkflowRef()
	if entry, ok := entries[ref.Name]; ok && ref.Store == "" && ref.Tag == "" {
		ref.Tag = entry.Tag
	}
	return ref, declared, err
}
