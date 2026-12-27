package cli

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

func TestTUISidebarContext(t *testing.T) {
	m := navModel(t)
	for i := 1; i <= 16; i++ {
		var th core.Thread
		th.ID, th.CWD, th.Status = fmt.Sprintf("session-%d", i), "/code", "ready"
		th.Title = fmt.Sprintf("tariboy • issue %02d • review ветки main", i)
		m.sessions = append(m.sessions, threadRow(th))
	}
	view := ansi.Strip(m.sidebar(m.sideWidth()))
	for _, number := range []string{"01", "02", "08", "11"} {
		if !strings.Contains(view, number) {
			t.Fatalf("missing %s in %s", number, view)
		}
	}
	typeKeys(m, "/08")
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, m.sessions[7].title) || !strings.Contains(view, "/code") ||
		!strings.Contains(view, "1/16") || !strings.Contains(view, "Esc Clear") {
		t.Fatal(view)
	}
	for y, i := range m.sideHits {
		if i == 0 && !strings.Contains(strings.Split(view, "\n")[y], "08") {
			t.Fatal("match hidden in result", view)
		}
	}
	pressKey(m, tea.KeyEsc)
	if m.filter != "" || m.search {
		t.Fatal("filter still active")
	}
}

func TestTUICompactFooter(t *testing.T) {
	m := navModel(t)
	m.resize(48, 16)
	m.form("agent create", nil)
	m.notice = "Validation failed"
	view := ansi.Strip(m.View().Content)
	lines := strings.Split(view, "\n")
	if len(lines) > m.height || lipgloss.Width(view) > m.width ||
		!strings.Contains(lines[len(lines)-2], m.notice) ||
		!strings.Contains(lines[len(lines)-1], "Submit") || strings.Contains(lines[len(lines)-1], "…") {
		t.Fatal(view)
	}
}

func TestTUIComposerLayout(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "chat"})
	draft := "one\ntwo\nthree\nfour\nfive\nsix\nseven"
	m.edit(tea.PasteMsg{Content: draft})
	if m.input.MaxHeight > 0 && m.input.MaxHeight < m.input.LineCount() {
		t.Error("textarea wrap cache cannot hold the draft")
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "5–7/7") || !strings.Contains(view, "F8") || !strings.Contains(view, "──") {
		t.Error(view)
	}
	pressKey(m, tea.KeyF8)
	if view = ansi.Strip(m.View().Content); !strings.Contains(view, "one") || !strings.Contains(view, "seven") || m.input.Value() != draft {
		t.Error(view)
	}
	m.resize(48, 16)
	if view = ansi.Strip(m.View().Content); !strings.Contains(view, "seven") || !strings.Contains(view, "2–7/7") {
		t.Error(view)
	}
	pressKey(m, tea.KeyF8)
	m.input.Reset()
	m.events = timeline{{Kind: "tool", ItemID: "cmd", Command: "pwd"}}
	m.renderFeed()
	pressKey(m, tea.KeyUp, tea.ModAlt)
	if view = ansi.Strip(m.View().Content); strings.Count(view, "❯") != 1 || !strings.Contains(view, "Alt+D") {
		t.Error(view)
	}
}

func TestTUITerminalPreview(t *testing.T) {
	m := navModel(t)
	it := core.Iteration{Status: "running", ExecutionMode: "tmux"}
	s := sessionRow{target: target{"agent", "console"}, title: "console", settings: core.Agent{}, latest: it, status: agentActivity(core.Agent{}, it)}
	m.sessions = []sessionRow{s}
	m.open(s.target)
	m.iteration = it
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Keys go to Tariboy") {
		t.Error(view)
	}
	for _, width := range []int{120, 80, 64, 48, 30} {
		m.resize(width, 16)
		view := ansi.Strip(m.View().Content)
		if strings.Contains(view, "Working (") || !strings.Contains(view, "preview") || !strings.Contains(view, "F2 Enter Attach") ||
			!strings.Contains(view, "Ctrl+]") || lipgloss.Width(view) > width || lipgloss.Height(view) > m.height {
			t.Fatal(view)
		}
	}
}

func TestTUIIdenticalTitles(t *testing.T) {
	m := navModel(t)
	for _, id := range []string{"ABCDEF1234", "GHIJKL5678"} {
		var th core.Thread
		th.ID, th.Title, th.Harness, th.CWD = id, "Fix bug", "codex", "/a work tree"
		m.sessions = append(m.sessions, threadRow(th))
	}
	view := ansi.Strip(m.sidebar(m.sideWidth()))
	if !strings.Contains(view, "ABCDEF") || !strings.Contains(view, "GHIJKL") {
		t.Error(view)
	}
	if got := m.sessions[0].meta; got != "codex" {
		t.Error(got)
	}
	m.sessions[0].status = "Starting"
	if view := m.sidebar(m.sideWidth()); lipgloss.Height(view) != m.height-2 || !strings.Contains(strings.Join(strings.Fields(ansi.Strip(view)), " "), "ABCDEF Starting") {
		t.Error(view)
	}
	typeKeys(m, "/ijkl5")
	if view = ansi.Strip(m.sidebar(m.sideWidth())); !strings.Contains(view, "No matches") {
		t.Error(view)
	}
}

func TestTUIReadOnlyHints(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "bot"})
	m.iteration = core.Iteration{ID: "i", Status: "running", ExecutionMode: "exec"}
	view := m.View().Content
	if strings.Contains(view, "Enter Send") || !strings.Contains(view, "Esc Stop") {
		t.Error(view)
	}
}

func TestTUIStopHint(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.RunID, th.RequestID, th.Status = "id", "thread", "run", "request", "generating"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.resize(30, 14)
	if !strings.Contains(m.View().Content, "Esc Stop") {
		t.Fatal(m.View().Content)
	}
	m.input.SetValue("draft")
	if strings.Contains(m.View().Content, "Esc Stop") {
		t.Fatal(m.View().Content)
	}
}

func TestTUICodexLayout(t *testing.T) {
	m := navModel(t)
	a := target{"thread", "abc"}
	m.open(a)
	m.events = timeline{{Kind: "user", Text: "привет"}, {Kind: "message", Text: "ответ"}, {Kind: "tool", Command: "pwd", ItemID: "1"}, {Kind: "result", Status: "completed", Command: "ls", OutputPreview: "first\nsecond", ItemID: "2"}}
	m.renderFeed()
	for _, size := range [][2]int{{120, 32}, {78, 32}, {30, 14}} {
		m.resize(size[0], size[1])
		feed := ansi.Strip(m.feed.GetContent())
		for _, want := range []string{"› привет", "• ответ", "Running", "Ran ls"} {
			if !strings.Contains(feed, want) {
				t.Errorf("missing %q in %s", want, feed)
				break
			}
		}
		view := ansi.Strip(m.View().Content)
		if lipgloss.Width(view) > size[0] || lipgloss.Height(view) > size[1] || strings.Count(view, "────") < 2 || !strings.Contains(view, "Tariboy") {
			t.Error(view)
		}
	}
	m.resize(120, 32)
	m.toggleTool(1)
	m.open(target{"agent", "backend"})
	m.open(a)
	if !strings.Contains(m.feed.GetContent(), "second") {
		t.Error("tool lost expansion")
	}
}

func TestTUIAnchoredComposer(t *testing.T) {
	for _, size := range [][2]int{{120, 32}, {80, 24}, {30, 14}} {
		m := navModel(t)
		m.resize(size[0], size[1])
		m.open(target{"thread", "chat"})
		m.historyInfo = ""
		m.feed.SetContent("Previous answer")
		check := func(prompt, hint string) []string {
			t.Helper()
			view := ansi.Strip(m.View().Content)
			lines := strings.Split(view, "\n")
			if len(lines) != m.height || lipgloss.Width(view) > m.width ||
				!strings.Contains(lines[m.height-4], "› "+prompt) || !strings.Contains(lines[m.height-1], hint) {
				t.Fatalf("%v: expected %q and %q\n%s", size, prompt, hint, view)
			}
			return lines
		}
		check("Message", "?")
		typeKeys(m, "?")
		check("Message", "Esc Close")
		pressKey(m, tea.KeyEsc)
		typeKeys(m, "/")
		lines := check("/", "Choose")
		if !strings.Contains(lines[m.height-7], "/help") || !strings.Contains(lines[m.height-13], "/new") {
			t.Fatal(lines)
		}
		typeKeys(m, "se")
		lines = check("/se", "Choose")
		if !strings.Contains(lines[m.height-8], "/sessions") || !strings.Contains(lines[m.height-7], "/settings") {
			t.Fatal(lines)
		}
		if m.height > 14 && !strings.Contains(strings.Join(lines, "\n"), "Previous answer") {
			t.Fatal("lost history")
		}
		m.click(m.sideWidth()+3, m.height-8)
		if !m.onSide() || m.top() != nil || m.input.Value() != "" {
			t.Fatal("wrong slash menu click")
		}
	}
}

func TestTUIChatContext(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.CWD, th.Model = "chat", "Review", "/work/project", "model"
	m.config.Context = "team"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.historyInfo = ""
	view := func() string { return ansi.Strip(m.View().Content) }
	if strings.Count(view(), th.CWD) != 1 || !strings.Contains(view(), "team") || strings.Contains(view(), "Enter Send") {
		t.Fatal(view())
	}
	typeKeys(m, "draft")
	if !strings.Contains(view(), "Enter Send") || strings.Contains(view(), "Workspace") {
		t.Fatal(view())
	}
	th.CWD = "/work/" + strings.Repeat("проект/", 15) + "project"
	m.sessions[0] = threadRow(th)
	m.resize(30, 14)
	if !strings.Contains(view(), "project") || lipgloss.Width(view()) > 30 {
		t.Fatal(view())
	}
}

func TestTUICompactSuggestions(t *testing.T) {
	m := navModel(t)
	m.resize(30, 14)
	m.open(target{"thread", "chat"})
	pressKey(m, tea.KeyF8)
	typeKeys(m, "?")
	if v := ansi.Strip(m.View().Content); strings.Contains(v, "F8 Shrink") || !strings.Contains(v, "F1") || !strings.Contains(v, "New line") {
		t.Error(v)
	}
	pressKey(m, tea.KeyEscape)
	typeKeys(m, "/")
	m.edit(tea.PasteMsg{Content: strings.Repeat("界", 40) + "\nfinal"})
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "final▏") || !strings.Contains(v, "No matches") || strings.Contains(v, "F8 Shrink") || lipgloss.Height(v) != 14 || lipgloss.Width(v) > 30 {
		t.Error(v)
	}
	pressKey(m, tea.KeyEscape)
	if !m.largeInput || !strings.HasSuffix(m.input.Value(), "\nfinal") {
		t.Fatal("lost literal text or expanded editor")
	}
}

func TestTUIWideWorkspace(t *testing.T) {
	m := navModel(t)
	m.resize(182, 55)
	var th core.Thread
	th.ID, th.Title, th.CWD, th.Status = "one", "Первый", "/code/example", "ready"
	th.Harness, th.Model, th.Effort = "codex", "test-model", "high"
	m.sessions = []sessionRow{threadRow(th)}
	th.ID, th.Title = "two", "Второй"
	m.sessions = append(m.sessions, threadRow(th))
	m.Update(tea.MouseWheelMsg{X: 2, Button: tea.MouseWheelDown})
	view := ansi.Strip(m.View().Content)
	if m.selected.id != "" || m.cursor != 1 || !strings.Contains(ansi.Strip(m.conversation()), "Второй") {
		t.Fatal("wheel should preview without opening", view)
	}
	pressKey(m, tea.KeyEnter)
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(lines) != 55 || !strings.Contains(lines[53], "test-model · high · /code/example") ||
		!strings.Contains(lines[54], "^X A Sessions") || !strings.Contains(lines[54], "? for shortcuts") {
		t.Fatal(strings.Join(lines, "\n"))
	}
	for i, line := range lines {
		if ansi.StringWidth(strings.Split(line, "│")[0]) != 35 || !strings.Contains(line, "│") || ansi.StringWidth(line) > 182 {
			t.Fatalf("row %d: %s", i, line)
		}
	}
	m.click(2, 54)
	if !m.onSide() || m.top() != nil || m.selected.id != "two" {
		t.Fatal("footer should focus the list")
	}
}
