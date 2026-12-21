package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/config"
)

func navModel(t *testing.T) *workspace {
	return newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
}
func typeKeys(m *workspace, text string) {
	for _, r := range text {
		m.key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}
func pressKey(m *workspace, code rune, mods ...tea.KeyMod) tea.Cmd {
	var mod tea.KeyMod
	for _, v := range mods {
		mod |= v
	}
	return m.key(tea.KeyPressMsg{Code: code, Mod: mod})
}

func TestTUIMenuNavigation(t *testing.T) {
	m := navModel(t)
	m.sections()
	p := m.top()
	pressKey(m, tea.KeyUp)
	if p.cursor != len(p.items)-1 {
		t.Fatal("up did not wrap")
	}
	pressKey(m, tea.KeyDown)
	if p.cursor != 0 {
		t.Fatal("down did not wrap")
	}
	typeKeys(m, "/zzzzz")
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "No matches") {
		t.Fatal("missing empty result")
	}
	pressKey(m, tea.KeyEscape)
	if m.top() != p || p.cursor != 0 {
		t.Fatal("lost original selection")
	}
	typeKeys(m, "/AGENTS")
	pressKey(m, tea.KeyEnter)
	if m.top().title != "Agents" {
		t.Fatal(m.top().title)
	}
	typeKeys(m, "/agent update")
	pressKey(m, tea.KeyEnter)
	if m.top().form == nil || m.top().form.key != "agent update" {
		t.Fatal(m.top().title)
	}
}

func TestTUIPaneFocus(t *testing.T) {
	m := navModel(t)
	m.sections()
	typeKeys(m, "/mail")
	p := m.top()
	pressKey(m, tea.KeyTab)
	pressKey(m, tea.KeyDown)
	typeKeys(m, "/other")
	if m.filter != "other" || m.top() != p {
		t.Fatal("sidebar did not take focus")
	}
	pressKey(m, tea.KeyTab, tea.ModShift)
	pressKey(m, tea.KeyEnter)
	if m.top().title != "Mail" {
		t.Fatal("lost right-hand search", m.top().title)
	}
	m.form("agent create", nil)
	p = m.top()
	typeKeys(m, "draft")
	pressKey(m, tea.KeyTab)
	m.Update(tea.PasteMsg{Content: "not a field value"})
	pressKey(m, tea.KeyTab)
	if p.cursor != 0 || p.form.input.Value() != "draft" {
		t.Fatal("lost draft or changed field")
	}
}

func TestTUIFormNavigation(t *testing.T) {
	m := navModel(t)
	m.form("agent create", nil)
	p := m.top()
	n := len(p.form.def.Fields)
	pressKey(m, tea.KeyUp)
	if p.cursor != n+1 || !strings.Contains(m.View().Content, "Create agent") {
		t.Fatal("missing last action")
	}
	pressKey(m, tea.KeyDown)
	if p.cursor != 0 {
		t.Fatal("no wrap")
	}
	typeKeys(m, "/permission_mode")
	pressKey(m, tea.KeyEnter)
	if m.top() != p || p.form.def.Fields[p.cursor].Key != "permission_mode" {
		t.Fatal("field search")
	}
	typeKeys(m, "/cwd")
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "/tmp/example")
	pressKey(m, tea.KeyEscape)
	if m.top() != p || p.form.input.Value() != "" {
		t.Fatal("Esc should only undo the field edit")
	}
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "/tmp/example")
	pressKey(m, tea.KeyDown)
	if p.form.values["cwd"] != "/tmp/example" {
		t.Fatal(p.form.values)
	}
	pressKey(m, tea.KeyEnd)
	if cmd := pressKey(m, tea.KeyEnter); cmd != nil || m.notice == "" {
		t.Fatal("missing validation")
	}
	pressKey(m, tea.KeyUp)
	pressKey(m, tea.KeyEnter)
	if m.top() != nil {
		t.Fatal("Cancel")
	}
}
func TestTUIFormSave(t *testing.T) {
	for _, key := range []string{"button", "ctrl", "cmd", "click"} {
		t.Run(key, func(t *testing.T) {
			m := navModel(t)
			m.resize(115, 38)
			m.form("agent update", map[string]string{"name": "alice"})
			var cmd tea.Cmd
			switch key {
			case "ctrl":
				cmd = pressKey(m, 's', tea.ModCtrl)
			case "cmd":
				cmd = pressKey(m, 's', tea.ModSuper)
			case "button":
				typeKeys(m, "/save")
				pressKey(m, tea.KeyEnter)
				if m.busy {
					t.Fatal("search submitted a form")
				}
				cmd = pressKey(m, tea.KeyEnter)
			case "click":
				for y, line := range strings.Split(m.View().Content, "\n") {
					if strings.Contains(line, "Save changes") {
						cmd = m.click(42, y)
						break
					}
				}
			}
			if cmd == nil || !m.busy {
				t.Fatal("did not submit", m.notice)
			}
		})
	}
}
func TestTUIChoiceSearch(t *testing.T) {
	m := navModel(t)
	m.form("thread create", nil)
	p := m.top()
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "/codeX")
	pressKey(m, tea.KeyEnter)
	if m.top() != p || p.form.input.Value() != "codex" {
		t.Fatal("did not choose harness")
	}
}

func TestTUIPendingPageFocus(t *testing.T) {
	m := navModel(t)
	m.sections()
	cmd := m.loadPage("Choices", func() apply { return func() tea.Cmd { return m.showText("Choices", "Ready") } })
	pressKey(m, tea.KeyTab)
	typeKeys(m, "/desk")
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyF1)
	m.Update(cmd())
	if m.top().title != "Keyboard" {
		t.Fatal("covered help")
	}
	pressKey(m, tea.KeyEscape)
	if !m.onSide() || m.top().text.GetContent() != "Ready" {
		t.Fatal("lost sidebar focus or delayed result")
	}
}
