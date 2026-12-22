package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/charmbracelet/x/ansi"
)

func TestTUITerminalText(t *testing.T) {
	const raw = "\x1b[?2026h\x1b]0;title\a\x1b[2m  готово\x1b[0m\x1b[?25h\n\x1b]52;c;secret\x1b\\done\x1b[?2026l"

	data, _ := json.Marshal(raw)
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.resize(80, 24)
	m.journal = raw
	m.renderFeed()
	if got := m.feed.GetContent(); got != "  готово\ndone" {
		t.Errorf("preview: %q", got)
	}
	for _, key := range []string{"iteration screen", "iteration logs"} {
		m.result(key, data)
		got := ansi.Strip(m.top().text.View())
		if !strings.HasPrefix(got, "  готово") || !strings.Contains(got, "\ndone") || strings.ContainsAny(got, "[]") {
			t.Errorf("%s: %q", key, got)
		}
	}
}
