package cli

import (
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIRichMarkdown(t *testing.T) {
	const input = "## Итог\n\n> [docs](https://example.org)\n\n1. ~~old~~\n   - 新ое\n\n| Key | Value |\n|---|---|\n| 試 | **да** |\n\n```go\nfunc test() {\n  // **raw**\n}\n```\n\x1b]52;bad"
	var stream timeline
	for _, s := range []string{input[:93], input[93:115], input[115:]} {
		stream.add([]harnesskit.Event{{Kind: "delta", Text: s}})
		_ = eventLine(stream[0], false, 40)
	}
	for _, w := range []int{40, 80} {
		got := eventLine(stream[0], false, w)
		if got != eventLine(harnesskit.Event{Kind: "message", Text: input}, false, w) || strings.Contains(got, "\x1b]52") {
			t.Fatal(got)
		}
		plain := ansi.Strip(got)
		for _, want := range []string{"## Итог", "│ docs", "https://example.org", "1. old", "  • 新ое", "┌", "┘", "試", "да", "  // **raw**"} {
			if !strings.Contains(plain, want) {
				t.Errorf("missing %q in %s", want, plain)
				break
			}
		}
	}
}

func TestTUIReplyTableAlignment(t *testing.T) {
	out := ansi.Strip(eventLine(harnesskit.Event{Kind: "message", Text: "| x | y |\n|---|---|\n| 1 | 2 |"}, false, 40))
	if !strings.Contains(out, "• ┌") || !strings.Contains(out, "\n  └") {
		t.Fatal(out)
	}
}
