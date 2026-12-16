package loop

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/mail"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestTaskProcessingOrderIndependentOfTemplate(t *testing.T) {
	t.Parallel()
	for _, names := range [][]string{nil, {"goal", "awaiting-replies", "messages", "one-shot"}, {"messages"}} {
		template := image.PromptTemplate{SchemaVersion: 2}
		for _, name := range names {
			template.Entries = append(template.Entries, image.TemplateEntry{Kind: "runtime", Runtime: name})
		}
		template.SHA256 = promptTemplateSHA(t, template)
		msg := mail.Letter{ID: "message-1", From: "agent:sender", Subject: "subject value", Body: "message body\n# literal message heading", Kind: "message", NeedsReply: true, InReplyTo: "parent-1", Deadline: "2026-09-11T12:00:00Z", Data: map[string]any{"data": "value"}, Attempts: 1}
		got, err := RenderPromptTemplate(template, t.TempDir(), RuntimePromptValues{
			OneShot:         "one-shot body\n# literal one-shot heading",
			Messages:        FormatMessages([]mail.Letter{msg}, nil),
			AwaitingReplies: FormatAwaitingReplies([]mail.Letter{{ID: "awaiting-1", To: "agent:other", CreatedAt: "2026-09-11T10:00:00.000000000Z", Deadline: "2026-09-11T12:00:00Z"}}, time.Date(2026, 9, 11, 10, 1, 0, 0, time.UTC)),
			Goal:            "key: TEST-1\ntitle: goal title\ngoal body\n# literal goal heading",
			Mode:            "flexible", ModeText: "Flexible text.",
		})
		if err != nil {
			t.Fatal(err)
		}
		last := -1
		for _, want := range []string{"# Task Processing Order\n", "one-shot, then messages, then goal", "## One-shot\n", "one-shot body\n# literal one-shot heading", "## Messages\n", "  message body\n  # literal message heading", "### Awaiting replies\n", "## Goal\n", "key: TEST-1\ntitle: goal title\ngoal body\n# literal goal heading"} {
			at := strings.Index(got, want)
			if at <= last || strings.Count(got, want) != 1 {
				t.Fatalf("missing, duplicated or misordered %q in %s", want, got)
			}
			last = at
		}
		for _, want := range []string{"id message-1  from agent:sender  kind message  attempts 1", "in_reply_to: parent-1", "deadline: 2026-09-11T12:00:00Z", "subject: subject value", `data: {"data":"value"}`, mailInstruction, "id awaiting-1  to agent:other  age 1m0s  deadline 2026-09-11T12:00:00Z"} {
			if !strings.Contains(got, want) {
				t.Fatalf("lost %q in %s", want, got)
			}
		}
		for _, old := range []string{"# [runtime: goal]", "# [runtime: messages]", "# [runtime: awaiting-replies]", "# [runtime: one-shot]", "\n# Agent Goal\n", "\n# Messages\n", "\n# Awaiting replies\n"} {
			if strings.Contains(got, old) {
				t.Fatalf("old standalone section %q in %s", old, got)
			}
		}
	}
}

func TestTaskProcessingOrderEmptyInputs(t *testing.T) {
	t.Parallel()
	for _, awaiting := range []string{"", "# Awaiting replies\nwaiting"} {
		got, err := RenderPromptTemplate(runtimeTemplate(t, "identity"), t.TempDir(), RuntimePromptValues{AwaitingReplies: awaiting, Mode: modproto.ModeRequest})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"# Task Processing Order", "No one-shot instruction for this iteration.", "No incoming messages for this iteration.", "\n\n## Goal\n\nNo goal selected for this iteration.\n", "do not run commands merely to look for that absent input"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %s", want, got)
			}
		}
		if awaiting != "" && !strings.Contains(got, "### Awaiting replies\nwaiting") {
			t.Fatal(got)
		}
	}
}

// The mode line is the mode's name and its text; the request mode without a
// text gets the core's text, and a mode without a text ends at its name.
func TestTaskProcessingOrderModeLine(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ mode, text, line string }{
		{modproto.ModeRequest, "", coreRequestModeLine},
		{modproto.ModeRequest, "The module's request text.", "Iteration mode: `request`. The module's request text."},
		{"flexible", "The goal task has no workflow.", "Iteration mode: `flexible`. The goal task has no workflow."},
		{"bogus", "", "Iteration mode: `bogus`."},
	} {
		for _, names := range [][]string{{"identity"}, {"goal", "messages", "one-shot"}} {
			template := image.PromptTemplate{SchemaVersion: 2}
			for _, name := range names {
				template.Entries = append(template.Entries, image.TemplateEntry{Kind: "runtime", Runtime: name})
			}
			template.SHA256 = promptTemplateSHA(t, template)
			got, err := RenderPromptTemplate(template, t.TempDir(), RuntimePromptValues{Mode: tt.mode, ModeText: tt.text, Goal: "key: MODE-1"})
			if err != nil {
				t.Fatal(err)
			}
			assertModeText(t, got, tt.line)
		}
		got, err := AssemblePrompt(PromptParts{Agent: "a", Cwd: "/w", Mode: tt.mode, ModeText: tt.text, ImagePrompt: "BODY"})
		if err != nil {
			t.Fatal(err)
		}
		assertModeText(t, got, tt.line)
	}
}

func TestTaskProcessingOrderModeNotSet(t *testing.T) {
	t.Parallel()
	got, err := RenderPromptTemplate(runtimeTemplate(t, "identity"), t.TempDir(), RuntimePromptValues{ModeText: "text without a mode"})
	if !errors.Is(err, ErrIterationModeNotSet) || got != "" {
		t.Fatalf("v2: prompt %q, err %v", got, err)
	}
	got, err = AssemblePrompt(PromptParts{Agent: "a", ModeText: "text without a mode"})
	if !errors.Is(err, ErrIterationModeNotSet) || got != "" {
		t.Fatalf("v1: prompt %q, err %v", got, err)
	}
	if err.Error() != "iteration mode is not set" {
		t.Fatalf("error text = %q", err)
	}
}

func TestLegacyTaskProcessingOrder(t *testing.T) {
	t.Parallel()
	got, err := AssemblePrompt(PromptParts{OneShot: "run first", Messages: "message second", AwaitingReplies: "# Awaiting replies\nreply state", Goal: "key: LEGACY-1\ndescription: selected legacy task", Mode: "flexible", ModeText: "Flexible text.", Tail: "finish"})
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, want := range []string{"# Task Processing Order", "## One-shot", "run first", "## Messages", "message second", "### Awaiting replies", "## Goal", "key: LEGACY-1\ndescription: selected legacy task", "finish"} {
		at := strings.Index(got, want)
		if at <= last {
			t.Fatalf("missing or misordered %q in %s", want, got)
		}
		last = at
	}
}

// The Goal slot is written as it is: a heading at its start is not removed.
func TestTaskProcessingOrderKeepsTheGoalSlotWhole(t *testing.T) {
	t.Parallel()
	const goal = "# Agent Goal\n\nkey: KEEP-1"
	got, err := AssemblePrompt(PromptParts{Agent: "a", Cwd: "/w", Mode: "flexible", Goal: goal})
	if err != nil {
		t.Fatal(err)
	}
	assertGoalSection(t, got, goal)
}
