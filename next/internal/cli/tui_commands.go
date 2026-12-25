package cli

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const centerHelp = `↑ ↓        Move
→ enter    Open
esc        Back
/          Search
tab        Filter
^g         Group by
shift+↑ ↓  Jump group
n          New session
F2         Actions
F6         Settings
^k         Workspace
?          Close help`

const chatHelp = `Keyboard shortcuts
/     Commands      ^j    New line
←     Sessions      ^x a  Focus list
^x o  Hide list     ^k    Workspace
F2    Actions       F6    Settings
^t    Tool details  F1    All keys`

func (m *workspace) commandsMenu() tea.Cmd {
	items := []choice{
		{"/new", "New thread", func() tea.Cmd { return m.form("thread create", nil) }},
		{"/agent", "New agent", func() tea.Cmd { return m.form("agent create", nil) }},
		{"/sessions", "Open Command Center", m.center},
		{"/actions", "Session actions", m.actions},
		{"/settings", "Session settings", m.settings},
		{"/workspace", "Workspace", m.sections},
		{"/help", "Keyboard shortcuts", func() tea.Cmd { return m.showText("Keyboard", tuiHelp) }},
	}
	m.pages = append(m.pages, &page{title: "Commands", items: items, all: items, slash: true})
	return nil
}

func (m *workspace) center() tea.Cmd {
	m.help = false
	if m.collapsed {
		m.collapsed = false
		m.resize(m.width, m.height)
	}
	if m.selected.id != "" && !m.pointAt(m.selected) {
		m.filter = ""
		if !m.pointAt(m.selected) {
			m.tab = 0
			m.pointAt(m.selected)
		}
	}
	return m.focus(true)
}

func (m *workspace) hideCenter() tea.Cmd {
	if m.selected.id == "" {
		return nil
	}
	m.collapsed = true
	m.pointAt(m.selected)
	cmd := m.focus(false)
	m.resize(m.width, m.height)
	return cmd
}

func (m *workspace) workspaceShortcut(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	if m.help {
		m.help = false
		if key == "?" || key == "esc" {
			return nil, true
		}
	}
	if time.Now().Before(m.chord) {
		m.chord = time.Time{}
		switch key {
		case "a":
			return m.center(), true
		case "o":
			return m.hideCenter(), true
		case "esc":
			return nil, true
		}
	}
	if key == "ctrl+x" {
		m.chord = time.Now().Add(1800 * time.Millisecond)
		return nil, true
	}
	if key == "?" && !m.search && (m.onSide() || m.input.Value() == "") {
		if m.onSide() {
			return m.showText("Task shortcuts", centerHelp), true
		}
		m.help = true
		return nil, true
	}
	return nil, false
}

func (m *workspace) escape() tea.Cmd {
	m.notice = ""
	if m.onSide() {
		if m.search || m.filter != "" {
			m.search = false
			m.filter = ""
			m.cursor = 0
			return nil
		}
		if m.top() != nil {
			return m.switchPane()
		}
		if m.selected.id == "" {
			m.tab = 0
			return nil
		}
		return m.hideCenter()
	}
	if m.toolFocus > 0 {
		return m.leaveTool()
	}
	if key, id := m.stopAction(); key != "" && m.input.Value() == "" {
		return m.action(key, id).run()
	}
	return m.center()
}

func (m *workspace) centerClick(x, y int) tea.Cmd {
	if m.help {
		m.help = false
		return nil
	}
	if y == m.filterRow() {
		if tab, ok := m.filterHits[x]; ok {
			m.focus(true)
			m.changeGroup(tab, m.byProject)
		}
		return nil
	}
	if i, ok := m.sideHits[y]; ok {
		rows := m.filtered()
		if i < len(rows) {
			m.cursor = i
			return m.selectSession(rows[i].target)
		}
	}
	if y >= m.height-2 {
		return m.sections()
	}
	return nil
}

func (m *workspace) helpView() string {
	lines := strings.Split(chatHelp, "\n")
	for i, line := range lines {
		lines[i] = short(line, m.bodyWidth())
	}
	return strings.Join(lines, "\n")
}
