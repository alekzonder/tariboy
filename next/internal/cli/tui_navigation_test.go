package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/charmbracelet/x/ansi"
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
	if cmd := pressKey(m, tea.KeyEnter); cmd != nil || p.cursor != 0 || !strings.Contains(m.View().Content, "Name is required") {
		t.Fatal("missing validation")
	}
	pressKey(m, tea.KeyEnd)
	pressKey(m, tea.KeyUp)
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "Discard changes") {
		t.Fatal("Cancel lost changes")
	}
	pressKey(m, tea.KeyDown)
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

func TestTUIComposerLeft(t *testing.T) {
	for _, kind := range []string{"agent", "thread"} {
		m := navModel(t)
		m.open(target{kind, "a"})
		for _, draft := range []string{"hello", " "} {
			m.input.SetValue(draft)
			pressKey(m, tea.KeyLeft)
			if m.onSide() || m.input.Value() != draft || m.input.Column() != len(draft)-1 {
				t.Fatal("intercepted editing", kind, draft)
			}
		}
		m.input.Reset()
		pressKey(m, tea.KeyLeft)
		if !m.onSide() || m.input.Focused() {
			t.Fatal("empty composer kept focus", kind)
		}
	}
}

func TestTUINestedSwitch(t *testing.T) {
	for _, width := range []int{50, 100} {
		m := navModel(t)
		m.resize(width, 30)
		m.sessions = []sessionRow{
			{target: target{"thread", "a"}, title: "First"},
			{target: target{"agent", "b"}, title: "Second"},
		}
		m.open(m.sessions[0].target)
		pressKey(m, tea.KeyTab)
		typeKeys(m, "/")
		pressKey(m, tea.KeyEsc)
		pressKey(m, tea.KeyRight)
		m.sections()
		m.form("thread create", nil)
		pressKey(m, tea.KeyEnter)
		typeKeys(m, "/cod")
		pressKey(m, tea.KeyTab)
		pressKey(m, tea.KeyDown)
		if !m.onSide() || !strings.Contains(ansi.Strip(m.View().Content), "› ! Second") {
			t.Fatal("missing session cursor", m.View().Content)
		}
		pressKey(m, tea.KeyEnter)
		if m.top() != nil || m.selected != m.sessions[1].target || m.onSide() {
			t.Fatal("could not open agent from nested menu")
		}
		m.showText("Info", "details")
		pressKey(m, tea.KeyTab, tea.ModShift)
		pressKey(m, tea.KeyUp)
		pressKey(m, tea.KeyEnter)
		if m.top() != nil || m.selected != m.sessions[0].target {
			t.Fatal("could not return to thread")
		}
	}
}

func TestTUIConfirmSwitch(t *testing.T) {
	m := navModel(t)
	m.resize(100, 30)
	first, second := target{"thread", "a"}, target{"agent", "b"}
	m.sessions = []sessionRow{{target: first, title: "First"}, {target: second, title: "Second"}}
	m.open(first)
	m.input.SetValue("draft")
	m.form("agent create", nil)
	p := m.top()
	typeKeys(m, "edited")
	pressKey(m, tea.KeyTab)
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEnter)
	if m.selected != first || !strings.Contains(m.View().Content, "Discard changes") {
		t.Fatal("left without confirmation")
	}
	pressKey(m, tea.KeyTab)
	m.click(2, 7)
	pressKey(m, tea.KeyEnter)
	if m.top() != p || m.onSide() || p.form.input.Value() != "edited" || !p.form.input.Focused() {
		t.Fatal("default choice must keep the active edit")
	}
	pressKey(m, tea.KeyDown)
	typeKeys(m, "/cw")
	search := m.top()
	pressKey(m, tea.KeyTab)
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyEscape)
	if m.top() != search || search.query != "cw" || m.onSide() {
		t.Fatal("lost covered form or search")
	}
	pressKey(m, tea.KeyTab)
	pressKey(m, tea.KeyEnter)
	m.sessions[0], m.sessions[1] = m.sessions[1], m.sessions[0]
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEnter)
	if m.top() != nil || m.selected != second || m.drafts[first] != "draft" || m.onSide() {
		t.Fatal("wrong session after confirmation")
	}
}

func TestTUIClickSwitch(t *testing.T) {
	m := navModel(t)
	m.resize(100, 30)
	dest := target{"thread", "a"}
	m.sessions = []sessionRow{{target: dest, title: "First"}}
	m.form("thread create", nil)
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "/codex")
	pressKey(m, tea.KeyEnter)
	for y, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "First") {
			m.click(2, y)
			break
		}
	}
	if !strings.Contains(m.View().Content, "Discard changes") {
		t.Fatal("choice discarded without confirmation")
	}
	m.click(40, 5+m.pageOffset(m.top()))
	if m.selected != dest || m.top() != nil {
		t.Fatal("click did not confirm")
	}
}

func TestTUILeaveForm(t *testing.T) {
	m := navModel(t)
	m.form("thread update", map[string]string{"id": "a", "title": "old"})
	typeKeys(m, "/title")
	pressKey(m, tea.KeyEnter)
	p := m.top()
	p.form.input.SetValue("new")
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEscape)
	if !strings.Contains(m.View().Content, "Discard changes") {
		t.Fatal("Esc lost changes")
	}
	pressKey(m, tea.KeyEscape)
	pressKey(m, tea.KeyUp)
	p.form.input.SetValue("old")
	pressKey(m, tea.KeyEscape)
	if m.top() != nil {
		t.Fatal("restored values prompted")
	}
	m.form("agent create", nil)
	typeKeys(m, "draft")
	if cmd := pressKey(m, 'c', tea.ModCtrl); cmd != nil || !strings.Contains(m.View().Content, "Discard changes") {
		t.Fatal("quit lost changes")
	}
}

func TestTUIFormSurvivesMissingSession(t *testing.T) {
	for _, side := range []bool{false, true} {
		m := navModel(t)
		m.resize(30, 14)
		m.open(target{"thread", "abc"})
		m.form("agent create", nil)
		p := m.top()
		typeKeys(m, "draft")
		if side {
			pressKey(m, tea.KeyTab)
		}
		m.replaceRows(nil)
		if m.top() != p || m.onSide() != side || p.form.input.Value() != "draft" || m.selected.id != "" {
			t.Error("form lost", side)
		}
	}
	m := navModel(t)
	m.open(target{"thread", "abc"})
	m.form("thread update", map[string]string{"id": "abc"})
	m.replaceRows(nil)
	if m.top() != nil {
		t.Error("settings still target removed thread")
	}
}

func TestTUIHiddenActivityAndEmptySlash(t *testing.T) {
	m := navModel(t)
	m.sessions = []sessionRow{{target: target{"agent", "bg"}, status: "Working"}}
	m.open(target{"thread", "abc"})
	m.historyInfo = ""
	if m.tick() != nil {
		t.Error("clock still active for hidden agent")
	}
	typeKeys(m, "/tmp/none")
	if !strings.Contains(m.View().Content, "No matches") {
		t.Error("empty result clipped")
	}
}
