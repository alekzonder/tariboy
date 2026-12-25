package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIChatMarkdown(t *testing.T) {
	const input = "## Answer\n- **bold** and *italic* with `a*b`\n```go\n  **literal**\n```\n2 * 3 * 4\n\x1b]52;bad"
	for _, kind := range []string{"delta", "message"} {
		got := eventLine(harnesskit.Event{Kind: kind, Text: input}, false, 80)
		if !strings.Contains(ansi.Strip(got), "Answer\n  • bold and italic with a*b\n      **literal**\n  \n  2 * 3 * 4") || strings.Contains(got, "\x1b]52") {
			t.Fatal(got)
		}
	}
}

func TestTUIChatEvents(t *testing.T) {
	for _, tc := range []struct {
		event harnesskit.Event
		want  string
	}{
		{harnesskit.Event{Kind: "started"}, ""},
		{harnesskit.Event{Kind: "done", Status: "completed"}, "Turn completed"},
		{harnesskit.Event{Kind: "permission", Text: "execute", Choices: []string{"allow", "deny"}}, "Permission requested · execute"},
	} {
		if got := strings.TrimSpace(ansi.Strip(eventLine(tc.event, false, 80))); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestTUIChatShellPreview(t *testing.T) {
	code := 1
	e := harnesskit.Event{Kind: "result", Command: "/bin/bash -lc 'pwd && printf hello && git status --short'", Status: "failed", ExitCode: &code, ItemID: "call-id"}
	got := ansi.Strip(eventLine(e, false, 40))
	if !strings.Contains(got, "Ran pwd &&  failed · exit 1\n       printf hello && git status") || strings.Contains(got, "bash") || !strings.Contains(got, "failed · exit 1") {
		t.Fatal(got)
	}
	expanded := ansi.Strip(eventLine(e, true, 40))
	if !strings.Contains(strings.ReplaceAll(expanded, "\n       ", ""), "git status --short") || !strings.Contains(expanded, "Output unavailable") || strings.Contains(expanded, e.ItemID) {
		t.Fatal(expanded)
	}
}

func TestTUICommandOutput(t *testing.T) {
	code, duration := 0, int64(21)
	e := harnesskit.Event{Kind: "result", Command: `/bin/bash -lc "printf \"line %s\\n\" {1..25}"`, ItemID: "call-id", RequestID: "turn-id", Status: "completed", ExitCode: &code, DurationMS: &duration, OutputPreview: "first\n…\nlast\x1b]52;bad"}
	for _, expanded := range []bool{false, true} {
		got := ansi.Strip(eventLine(e, expanded, 44))
		first, _, _ := strings.Cut(got, "\n")
		if !strings.Contains(first, "printf") || strings.Contains(first, "exit 0") != expanded || strings.Contains(first, "completed") != expanded || strings.Contains(got, "bash") || strings.Contains(got, "call-id") || strings.Contains(got, "turn-id") {
			t.Fatal(got)
		}
		if !strings.Contains(got, "first") || strings.Contains(got, "last") != expanded || !strings.Contains(got, "21ms") || strings.Contains(got, "\x1b]52") {
			t.Fatal(got)
		}
	}
	m := navModel(t)
	m.open(target{"thread", "abc"})
	m.events = timeline{e}
	m.renderFeed()
	pressKey(m, tea.KeyUp, tea.ModAlt)
	pressKey(m, 'd', tea.ModAlt)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, e.Command) || !strings.Contains(got, e.ItemID) || !strings.Contains(got, e.RequestID) {
		t.Fatal(got)
	}
}

func TestTUICommandMissingOutput(t *testing.T) {
	code := 0
	e := harnesskit.Event{Kind: "result", Detail: "$ pwd", Status: "completed", ExitCode: &code}
	if got := ansi.Strip(eventLine(e, true, 80)); !strings.Contains(got, "exit 0") || !strings.Contains(got, "Output unavailable") {
		t.Fatal(got)
	}
}
