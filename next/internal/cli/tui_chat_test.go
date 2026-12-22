package cli

import (
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIChatMarkdown(t *testing.T) {
	const input = "## Answer\n- **bold** and *italic* with `a*b`\n```go\n  **literal**\n```\n2 * 3 * 4\n\x1b]52;bad"
	for _, kind := range []string{"delta", "message"} {
		got := eventLine(harnesskit.Event{Kind: kind, Text: input}, false, 80)
		if !strings.Contains(ansi.Strip(got), "Answer\n• bold and italic with a*b\n    **literal**\n2 * 3 * 4") || strings.Contains(got, "\x1b]52") {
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
	if !strings.Contains(got, "$ pwd && printf hello && git\n       status") || strings.Contains(got, "bash") || !strings.Contains(got, "failed · exit 1") {
		t.Fatal(got)
	}
	expanded := ansi.Strip(eventLine(e, true, 40))
	if !strings.Contains(strings.ReplaceAll(expanded, "\n       ", ""), e.Command) || !strings.Contains(expanded, "Output unavailable") || !strings.Contains(expanded, e.ItemID) {
		t.Fatal(expanded)
	}
}
