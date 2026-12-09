package tasksmodule

import (
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// The core refuses a reply to a task question and shows its prompt hint from
// these kinds; the texts are the ones the core wrote before they moved here.
func TestTasksManifestMailKinds(t *testing.T) {
	t.Parallel()
	want := []modproto.MailKind{
		{
			Kind: "task.question",
			Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
				Code:    "answer_on_task",
				Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
			}},
			PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
		},
		{Kind: "task.answered"},
		{Kind: "task.assigned"},
		{Kind: "task.triage"},
		{Kind: "task.goal"},
		{Kind: "task.budget_exhausted"},
	}
	got := Manifest("0.200.0").Mail.Kinds
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mail kinds = %+v\nwant %+v", got, want)
	}
	// The parsed manifest keeps them: an installation reads them the same way.
	if parsed := parsedManifest(t).Mail.Kinds; !reflect.DeepEqual(parsed, want) {
		t.Fatalf("parsed mail kinds = %+v\nwant %+v", parsed, want)
	}
}
