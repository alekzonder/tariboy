package mail_test

import (
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// kindRules is a rule set of fixed kinds, as a module manifest declares them.
type kindRules map[string]modproto.MailKind

func (r kindRules) MailKindRule(kind string) (modproto.MailKind, bool) {
	k, ok := r[kind]
	return k, ok
}

// taskRules holds the task.question rule the tasks module declares
// (TestTasksManifestMailKinds pins the manifest's copy).
func taskRules() kindRules {
	return kindRules{"task.question": {
		Kind: "task.question",
		Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
			Code:    "answer_on_task",
			Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
		}},
		PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
	}}
}

func TestRefusalRendersPlaceholders(t *testing.T) {
	t.Parallel()
	m := newFixture(t).m
	m.SetKindRules(taskRules())
	err := m.RefusalFor(mail.Letter{ID: "m-1", Kind: "task.question", Data: map[string]any{"task_key": "DEV-1"}})
	wantStatus(t, err, "answer_on_task", http.StatusConflict)
	if want := `letter m-1 is a task question; answer it on the task: ttasks comment DEV-1 "<answer>"`; err.Error() != want {
		t.Fatalf("message = %q; want %q", err.Error(), want)
	}
	err = m.RefusalFor(mail.Letter{ID: "m-2", Kind: "task.question", Data: map[string]any{"task_key": 7}})
	wantStatus(t, err, "answer_on_task", http.StatusConflict)
	if want := `letter m-2 is a task question; answer it on the task: ttasks comment  "<answer>"`; err.Error() != want {
		t.Fatalf("message = %q; want %q", err.Error(), want)
	}
	if err := m.RefusalFor(mail.Letter{ID: "m-3", Kind: "message"}); err != nil {
		t.Fatalf("a kind without a rule refused: %v", err)
	}
	none := kindRules{"task.goal": {Kind: "task.goal", PromptHint: "x"}}
	m.SetKindRules(none)
	if err := m.RefusalFor(mail.Letter{ID: "m-4", Kind: "task.goal"}); err != nil {
		t.Fatalf("a kind without a reply rule refused: %v", err)
	}
	if err := newFixture(t).m.RefusalFor(mail.Letter{ID: "m-5", Kind: "task.question"}); err != nil {
		t.Fatalf("refused without a rule set: %v", err)
	}
}

// A data value with a line break cannot leave the hint's line, where it would
// open a heading of the prompt.
func TestPromptHintStaysOneLine(t *testing.T) {
	t.Parallel()
	m := newFixture(t).m
	m.SetKindRules(taskRules())
	got := m.PromptHint(mail.Letter{ID: "m-1", Kind: "task.question",
		Data: map[string]any{"task_key": "DEV-1\n## heading\r\nmore"}})
	if want := `answer: ttasks comment DEV-1 ## heading more "<answer>"`; got != want {
		t.Fatalf("PromptHint = %q; want %q", got, want)
	}
}

func TestPromptHintOmittedWithoutData(t *testing.T) {
	t.Parallel()
	m := newFixture(t).m
	m.SetKindRules(taskRules())
	for _, tc := range []struct {
		l    mail.Letter
		want string
	}{
		{mail.Letter{ID: "m-1", Kind: "task.question", Data: map[string]any{"task_key": "DEV-1"}}, `answer: ttasks comment DEV-1 "<answer>"`},
		{mail.Letter{ID: "m-2", Kind: "task.question", Data: map[string]any{}}, ""},
		{mail.Letter{ID: "m-3", Kind: "task.question", Data: map[string]any{"task_key": ""}}, ""},
		{mail.Letter{ID: "m-4", Kind: "task.question", Data: map[string]any{"task_key": 7}}, ""},
		{mail.Letter{ID: "m-5", Kind: "message", Data: map[string]any{"task_key": "DEV-1"}}, ""},
	} {
		if got := m.PromptHint(tc.l); got != tc.want {
			t.Errorf("PromptHint(%s) = %q; want %q", tc.l.ID, got, tc.want)
		}
	}
	m.SetKindRules(kindRules{"note": {Kind: "note", PromptHint: "see {letter.id}"}})
	if got := m.PromptHint(mail.Letter{ID: "m-6", Kind: "note"}); got != "see m-6" {
		t.Errorf("PromptHint with {letter.id} = %q", got)
	}
	if got := newFixture(t).m.PromptHint(mail.Letter{ID: "m-7", Kind: "task.question",
		Data: map[string]any{"task_key": "DEV-1"}}); got != "" {
		t.Errorf("PromptHint without a rule set = %q; want empty", got)
	}
}
