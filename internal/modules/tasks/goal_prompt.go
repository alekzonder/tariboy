package tasksmodule

import (
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// The texts of the two prompt slots the module fills, copied from the loop
// until the loop asks the module for them and its originals are deleted:
// the mode decision and texts (internal/loop/iteration_mode.go), the
// flexible Goal and the guidance (FormatRuntimeGoal and
// FormatRuntimeGoalGuidance, internal/loop/prompt_v2.go), the letter-task Goal
// (letterTaskGoal, internal/loop/iteration_task.go) and the part of
// FormatTaskProcessingOrder that turns a Goal text into the text under
// "## Goal". Their output must stay byte for byte what the loop writes: the
// golden files under testdata/prepare pin it.

// The modes of an iteration with a focus; modproto.ModeRequest is the mode
// without one.
const (
	// modeWorkflow: the goal task follows a workflow.
	modeWorkflow = "workflow"
	// modeFlexible: the goal task has no workflow.
	modeFlexible = "flexible"
)

// iterationModeFor derives the mode from the selected goal task row alone;
// whether its workflow data loads does not change it.
func iterationModeFor(task tasks.Task, hasGoal bool) string {
	switch {
	case !hasGoal:
		return modproto.ModeRequest
	case task.WorkflowDigest != "":
		return modeWorkflow
	default:
		return modeFlexible
	}
}

// iterationModeText is the text after "Iteration mode: `<mode>`. " in the
// mode line: the slot modproto.SlotMode.
var iterationModeText = map[string]string{
	modeWorkflow:         "The goal task follows a workflow: the status instructions in the Goal section set the process.",
	modeFlexible:         "The goal task has no workflow: your image instructions set the process.",
	modproto.ModeRequest: "No goal task is selected: work from the one-shot instruction or the messages.",
}

// goalHeading heads a Goal text; the text under "## Goal" goes without it.
const goalHeading = "# Agent Goal\n\n"

func formatRuntimeGoal(task tasks.Task) string {
	return fmt.Sprintf("# Agent Goal\n\nA selected task is active work: complete it through its Native Task workflow. If it is `wait_customer`, wait for the customer answer recorded on the task before resuming. After recording a Pull request, set the task status to Wait customer and monitor it; do not merge it yourself.\n\nkey: %s\ntitle: %s\npriority: %s\nstatus: %s\ndescription: %s",
		task.Key, task.Title, task.Priority, task.Status, task.Description)
}

func formatRuntimeGoalGuidance() string {
	return "# Agent Goal\n\nUse the Native Task workflow for selected work. If a task is `wait_customer`, wait for the customer answer recorded on the task before resuming. After recording a Pull request, set the task status to Wait customer and monitor it; do not merge it yourself."
}

// letterTaskGoal is the Goal block of a request iteration whose letters are
// about a task the agent does not work as a Goal.
func letterTaskGoal(key string) string {
	return "No goal selected for this iteration. Letters of this iteration are about task `" + key + "`.\n\n" +
		strings.TrimPrefix(formatRuntimeGoalGuidance(), goalHeading)
}

// goalSlot is the text under "## Goal" for a Goal text: the text without its
// heading, or, for no text, the notice that no goal is selected followed by
// the guidance (the Goal part of FormatTaskProcessingOrder).
func goalSlot(goal string) string {
	text := strings.TrimPrefix(goal, goalHeading)
	if strings.TrimSpace(text) == "" {
		text = "No goal selected for this iteration.\n\n" + strings.TrimPrefix(formatRuntimeGoalGuidance(), goalHeading)
	}
	return text
}
