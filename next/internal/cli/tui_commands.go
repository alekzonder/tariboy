package cli

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const centerHelp = `↑ ↓        Move
→ enter    Open
t          Agent threads
A Archive  a Move / restore
esc        Back
/          Search
tab        Filter
^g         Group by
shift+↑ ↓  Jump group
n          New session
F2 Actions F6 Settings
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
	if m.selected.id != "" && !m.archive {
		m.showThreads(m.current().owner)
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
		if m.archive {
			m.toggleArchive()
			return nil
		}
		if m.owner != "" {
			m.showThreads("")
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
	if y == 0 && m.archive {
		m.toggleArchive()
		return nil
	}
	if y == 0 && m.owner != "" {
		m.showThreads("")
		return m.focus(true)
	}
	if y == filterRow {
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
			prev, ok := m.sideHits[y-1]
			if link := rows[i].threadLink(); link != "" && (!ok || prev != i) && x >= m.sideWidth()-2-ansi.StringWidth(link) {
				m.showThreads(rows[i].id)
				return m.focus(true)
			}
			return m.selectSession(rows[i].target)
		}
	}
	if y == m.height-1 && !m.onSide() {
		if m.top() == nil && x >= m.sideWidth()-2-len(chatOnlyHint) {
			return m.hideCenter()
		}
		return m.switchPane()
	}
	return nil
}

func (m *workspace) helpView() string {
	if m.bodyWidth() < 36 {
		return `Keyboard shortcuts
/ Commands  ^J New line
← Sessions  ^X O Chat only
F2 Actions  F6 Settings
^T Tools    ^K Workspace
F1 All keys`
	}
	return chatHelp
}

// Leave the status, three composer rows and two footer rows below the menu.
func (m *workspace) suggestionStart(count int) int {
	return m.height - 6 - count
}

func (m *workspace) commandLines(p *page) string {
	if len(p.items) == 0 {
		return muted.Render("No matches")
	}
	var lines []string
	for i, item := range p.items {
		label := fmt.Sprintf("%-12s", item.label)
		detail := short(item.detail, m.bodyWidth()-14)
		if i == p.cursor && !p.side {
			lines = append(lines, highlight.Render("› "+label+detail))
		} else {
			lines = append(lines, "  "+label+muted.Render(detail))
		}
	}
	return strings.Join(lines, "\n")
}

func (m *workspace) withSuggestions(header, subtitle, feed, menu string) string {
	room := m.suggestionStart(strings.Count(menu, "\n") + 1)
	if room < 2 {
		return strings.Repeat("\n", max(0, room)) + menu
	}
	history := strings.Split(strings.TrimRight(feed, " \n"), "\n")
	history = history[max(0, len(history)-(room-2)):]
	lines := append([]string{header, subtitle}, history...)
	return strings.Join(lines, "\n") + strings.Repeat("\n", room-len(lines)+1) + menu
}
