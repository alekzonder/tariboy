package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIHiddenInput(t *testing.T) {
	m := navModel(t)
	m.form("thread remove", map[string]string{"id": "thread_a"})
	p := m.top()
	pressKey(m, tea.KeyDown)
	m.resize(29, 14)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.busy || m.top() != p || p.cursor != 1 {
		t.Fatal("confirmed while hidden")
	}
	m.resize(30, 14)
	pressKey(m, tea.KeyEscape)
	m.form("agent create", nil)
	p = m.top()
	paste := m.paste(func() tea.Msg { return tea.PasteMsg{Content: "late"} })
	m.resize(80, 13)
	m.Update(tea.PasteMsg{Content: "paste"})
	m.Update(paste())
	m.Update(tea.MouseClickMsg{X: 4, Y: 4, Button: tea.MouseLeft})
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.resize(80, 24)
	if p.cursor != 0 || p.form.input.Value() != "" || p.form.problem != "" || p.form.editing {
		t.Fatal("hidden form changed")
	}
}

func TestTUIQuitDrafts(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "first"})
	typeKeys(m, "draft")
	for i := range 2 {
		if i == 1 {
			m.open(target{"thread", "second"})
		}
		if pressKey(m, 'c', tea.ModCtrl) != nil || m.top() == nil || !m.top().confirm || !strings.Contains(m.View().Content, "draft") {
			t.Fatal("missing draft prompt")
		}
		pressKey(m, tea.KeyEscape)
		if m.top() != nil {
			t.Fatal("failed to cancel quit")
		}
	}
	m.open(target{"thread", "first"})
	if m.input.Value() != "draft" {
		t.Fatal("lost original text")
	}
	m.input.Reset()
	if pressKey(m, 'c', tea.ModCtrl) == nil {
		t.Fatal("asked about cleared draft")
	}
}

func TestTUIFormHelpContext(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	m.feed.SetContent("unrelated conversation")
	m.form("thread create", nil)
	p := m.top()
	pressKey(m, 's', tea.ModCtrl)
	pressKey(m, tea.KeyF1)
	if m.top() == p || !strings.Contains(m.View().Content, "Forms") {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyEscape)
	if m.top() != p || p.form.editing || p.form.problem == "" {
		t.Fatal("lost validation")
	}
	typeKeys(m, "/")
	if strings.Contains(m.View().Content, "unrelated conversation") || !strings.Contains(m.View().Content, "New thread") {
		t.Fatal(m.View().Content)
	}
}

func TestTUICompactViews(t *testing.T) {
	m := navModel(t)
	m.resize(30, 14)
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), "F3") || !strings.Contains(view(), "F4") {
		t.Error(view())
	}
	typeKeys(m, "?")
	pressKey(m, tea.KeyPgDown)
	if !strings.Contains(view(), "Workspace") || !strings.Contains(view(), "Esc") {
		t.Error(view())
	}
	pressKey(m, tea.KeyEsc)
	m.form("agent create", nil)
	if !strings.Contains(view(), "Image") || !strings.Contains(view(), "^S") || !strings.Contains(view(), "Esc") || !strings.Contains(view(), "Create agent") {
		t.Error(view())
	}
	m.resize(80, 24)
	p := m.top()
	p.form.move(p, 4)
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(view(), "Create agent") {
		t.Error(view())
	}
	m.resize(30, 14)
	for y, line := range strings.Split(view(), "\n") {
		if strings.Contains(line, "Create agent") {
			m.click(3, y)
		}
	}
	if p.form.problem == "" {
		t.Error("wrong click mapping")
	}
}

func TestTUITitleIDs(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.Title = "Release"
	for _, id := range []string{"thread_abc12300", "thread_abc12301", "thread_def45600"} {
		th.ID = id
		m.sessions = append(m.sessions, threadRow(th))
	}
	for _, filter := range []string{"", "release"} {
		m.filter = filter
		text := ansi.Strip(m.sidebar(36))
		if !strings.Contains(text, "abc12300") || !strings.Contains(text, "abc12301") || !strings.Contains(text, "def456") {
			t.Error(text)
		}
	}
	th.Title = ""
	m.sessions = []sessionRow{threadRow(th)}
	if text := m.threadTarget(th.ID); strings.Count(text, "def456") != 1 {
		t.Error(text)
	}
}

func TestTUIRemovedSession(t *testing.T) {
	for _, early := range []bool{false, true} {
		m := navModel(t)
		var th core.Thread
		th.ID = "thread_abc"
		m.sessions = []sessionRow{threadRow(th)}
		m.open(m.sessions[0].target)
		m.form("thread remove", map[string]string{"id": th.ID})
		pressKey(m, tea.KeyDown)
		pressKey(m, tea.KeyEnter)
		p := m.top()
		if early {
			m.replaceRows(nil)
		}
		m.finish(p, []byte("OK"), nil)
		m.replaceRows(nil)
		if !m.onSide() || m.top() != nil || !strings.Contains(m.notice, "removed") {
			t.Fatal(early, m.notice)
		}
	}
}
