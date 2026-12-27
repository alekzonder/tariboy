package cli

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

var filters = [...]string{"All", "Needs you", "Working", "Ready"}

type listState struct {
	filter                       string
	tab                          int
	byProject, keepOpen, archive bool
}

func (m *workspace) showThreads(owner string) {
	if m.owner == owner {
		return
	}
	previous := m.owner
	m.owner, m.cursor, m.search = owner, 0, false
	if previous != "" {
		m.listState = m.parent
	}
	if owner == "" {
		m.pointAt(target{"agent", previous})
		return
	}
	m.parent, m.listState = m.listState, listState{}
	m.pointAt(m.selected)
}

func project(s sessionRow) string {
	switch v := s.settings.(type) {
	case core.Agent:
		return v.CWD
	case core.Thread:
		return v.CWD
	}
	return ""
}

func (m *workspace) group(s sessionRow) string {
	if m.byProject {
		return project(s)
	}
	if s.kind == "agent" {
		return "Agents"
	}
	return "Threads"
}

func bucket(state string) int {
	switch state {
	case "Starting", "Sending", "Working", "Stopping", "Terminal":
		return 2
	case "Done", "Stopped", "Idle":
		return 3
	default:
		return 1
	}
}

func (m *workspace) matches(s sessionRow) bool {
	if t, ok := s.settings.(core.Thread); ok {
		q := strings.ToLower(strings.TrimSpace(m.filter))
		return strings.Contains(strings.ToLower(t.Title), q) || strings.Contains(strings.ToLower(t.NativeTitle), q)
	}
	return m.filter == "" || strings.Contains(strings.ToLower(s.title+" "+s.id+" "+project(s)+" "+s.meta), strings.ToLower(m.filter))
}

// Keep the open conversation in place when its status changes under a filter.
func (m *workspace) pinned(s sessionRow) bool {
	return m.keepOpen && s.target == m.selected
}

func (m *workspace) scopedRows() []sessionRow {
	var rows []sessionRow
	type summary struct {
		count    int
		approval bool
	}
	agents := make(map[string]summary)
	for i := range m.sessions {
		s := &m.sessions[i]
		t, _ := s.settings.(core.Thread)
		if (t.ArchivedAt != "") != m.archive {
			continue
		}
		if s.owner == m.owner || m.archive && m.owner == "" {
			rows = append(rows, *s)
		} else if m.owner == "" {
			a := agents[s.owner]
			a.count++
			a.approval = a.approval || s.status == "Approve" || len(m.pending(*s).requests) > 0
			agents[s.owner] = a
		}
	}
	if m.archive {
		slices.SortStableFunc(rows, func(a, b sessionRow) int {
			return strings.Compare(b.settings.(core.Thread).ArchivedAt, a.settings.(core.Thread).ArchivedAt)
		})
		return rows
	}
	for i := range rows {
		if rows[i].kind == "agent" {
			a := agents[rows[i].id]
			rows[i].threadCount = a.count
			if a.approval && rows[i].status != "Unknown" {
				rows[i].status = "Approve"
			}
		}
	}
	return rows
}

func (m *workspace) filtered() []sessionRow {
	return m.filterRows(m.scopedRows())
}

func (m *workspace) filterRows(rows []sessionRow) []sessionRow {
	rows = slices.DeleteFunc(rows, func(s sessionRow) bool {
		return !m.matches(s) || m.tab != 0 && bucket(m.activity(s)) != m.tab && !m.pinned(s)
	})
	if m.byProject {
		slices.SortStableFunc(rows, func(a, b sessionRow) int { return strings.Compare(project(a), project(b)) })
	}
	return rows
}

func (m *workspace) pointAt(t target) bool {
	m.cursor = 0
	for i, s := range m.filtered() {
		if s.target == t {
			m.cursor = i
			return true
		}
	}
	return false
}

func (m *workspace) focusedRow() target {
	if rows := m.filtered(); m.cursor < len(rows) {
		return rows[m.cursor].target
	}
	return target{}
}

func (m *workspace) changeGroup(tab int, byProject bool) {
	t := m.focusedRow()
	if m.tab != tab {
		m.keepOpen = slices.ContainsFunc(m.scopedRows(), func(s sessionRow) bool {
			return s.target == m.selected && bucket(m.activity(s)) == tab
		})
	}
	m.byProject, m.tab = byProject, tab
	m.pointAt(t)
}

func (m *workspace) jumpGroup(rows []sessionRow, step int) {
	if m.cursor >= len(rows) {
		m.cursor = 0
		return
	}
	i := m.cursor
	for range rows {
		i = (i + step + len(rows)) % len(rows)
		if m.group(rows[i]) != m.group(rows[m.cursor]) {
			break
		}
	}
	for i > 0 && m.group(rows[i-1]) == m.group(rows[i]) {
		i--
	}
	m.cursor = i
}

func (m *workspace) toggleArchive() {
	m.archive = !m.archive
	m.cursor, m.tab, m.search, m.keepOpen = 0, 0, false, false
	m.pointAt(m.selected)
}

func (m *workspace) sideKey(k tea.KeyPressMsg) tea.Cmd {
	rows := m.filtered()
	switch k.String() {
	case "A", "shift+a":
		m.toggleArchive()
	case "a":
		if m.top() == nil && m.cursor < len(rows) {
			if th, ok := rows[m.cursor].settings.(core.Thread); ok {
				if action := archiveAction(th); action != "" {
					return m.action(action, th.ID).run()
				}
			}
		}
	case "t":
		if m.cursor < len(rows) && rows[m.cursor].kind == "agent" {
			m.showThreads(rows[m.cursor].id)
		}
	case "n":
		return m.menu("New session", []choice{
			{"Thread", "Chat in a directory", func() tea.Cmd { return m.form("thread create", nil) }},
			{"Agent", "Run a role from an image", func() tea.Cmd { return m.form("agent create", nil) }},
		})
	case "/":
		m.search = true
	case "ctrl+g":
		m.changeGroup(m.tab, !m.byProject)
	case "tab", "shift+tab":
		step := 1
		if k.String() == "shift+tab" {
			step = -1
		}
		m.changeGroup((m.tab+len(filters)+step)%len(filters), m.byProject)
	case "shift+up":
		m.jumpGroup(rows, -1)
	case "shift+down":
		m.jumpGroup(rows, 1)
	case "home":
		m.cursor = 0
	case "end":
		m.cursor = max(0, len(rows)-1)
	case "up", "down":
		if len(rows) > 0 {
			step := 1
			if k.String() == "up" {
				step = -1
			}
			m.cursor = (m.cursor + len(rows) + step) % len(rows)
		}
	case "right", "enter":
		if m.cursor < len(rows) {
			return m.selectSession(rows[m.cursor].target)
		}
	}
	return nil
}

func (m *workspace) filterLine(width int, rows []sessionRow) string {
	var counts [len(filters)]int
	extra := ""
	for _, s := range rows {
		if m.matches(s) {
			counts[0]++
			status := bucket(m.activity(s))
			counts[status]++
			if m.tab != 0 && status != m.tab && m.pinned(s) {
				extra = " +1"
			}
		}
	}
	var labels [len(filters)]string
	for i, name := range filters {
		labels[i] = fmt.Sprintf("%s %d", name, counts[i])
	}
	labels[m.tab] += extra
	m.filterHits = make(map[int]int)
	line := ""
	// Leave room for the next filter's arrow, including when the row fits exactly.
	limit := width
	if m.tab < len(labels)-1 {
		limit -= 2
	}
	start := 0
	for start < m.tab && len(strings.Join(labels[start:m.tab+1], "  ")) > limit {
		start++
	}
	for i := start; i < len(labels); i++ {
		label := labels[i]
		pos := ansi.StringWidth(line)
		if i == len(labels)-1 {
			limit = width
		}
		if pos+len(label) > limit {
			m.filterHits[width] = i
			return strings.TrimSuffix(line, " ") + strings.Repeat(" ", width-pos) + "›"
		}
		for x := range len(label) {
			m.filterHits[pos+x+1] = i
		}
		if i == m.tab {
			label = lipgloss.NewStyle().Bold(true).Underline(true).Render(label)
		} else {
			label = muted.Render(label)
		}
		line += label + "  "
	}
	return strings.TrimSuffix(line, "  ")
}

// Add parent components only where two server directories share a name.
func projectNames(rows []sessionRow) map[string]string {
	names := map[string]string{}
	for _, s := range rows {
		if dir := project(s); dir != "" {
			names[dir] = filepath.Base(dir)
		}
	}
	for {
		counts := map[string]int{}
		for _, name := range names {
			counts[name]++
		}
		changed := false
		for dir, name := range names {
			if counts[name] < 2 || dir == name {
				continue
			}
			parent := strings.TrimSuffix(strings.TrimSuffix(dir, name), "/")
			start := strings.LastIndexByte(parent, '/') + 1
			if start >= len(dir)-len(name) {
				start = 0
			}
			names[dir] = dir[start:]
			changed = true
		}
		if !changed {
			return names
		}
	}
}

func (m *workspace) centerRows(rows []sessionRow, width int, compact bool) ([]string, []int, int) {
	var lines []string
	var hits []int
	at := 0
	peers := similarTitles(rows, width)
	names := projectNames(rows)
	for i, s := range rows {
		first := i == 0 || m.group(rows[i-1]) != m.group(s)
		if first && m.height >= 18 {
			lines = append(lines, "")
			hits = append(hits, -1)
		}
		if first {
			g := m.group(s)
			count := 1
			for i+count < len(rows) && m.group(rows[i+count]) == g {
				count++
			}
			if m.byProject {
				if g == "" {
					g = "No project"
				} else {
					g = shortTail(g, width-5)
				}
			}
			lines = append(lines, lipgloss.NewStyle().Bold(true).Render(short(g, width-5))+muted.Render(fmt.Sprintf(" %d", count)))
			hits = append(hits, -1)
		}
		label := m.sessionLabel(s, i, width, peers[i], names[project(s)], compact)
		for _, line := range strings.Split(label, "\n") {
			if i == m.cursor {
				at = len(lines)
			}
			lines = append(lines, line)
			hits = append(hits, i)
		}
	}
	return lines, hits, at
}

const filterRow = 1

const chatOnlyHint = "^X O Chat only"

func (m *workspace) sidebarHint(width int) string {
	if m.onSide() {
		return "↑↓ Move  → Open  / Search"
	}
	if m.top() != nil {
		return "Tab Sessions"
	}
	focus := "^X A Sessions"
	if width < len(focus)+2+len(chatOnlyHint) {
		focus = "^X A List"
	}
	return focus + strings.Repeat(" ", max(1, width-len(focus)-len(chatOnlyHint))) + chatOnlyHint
}

func (m *workspace) sidebarHeader(width int) string {
	if m.archive {
		return lipgloss.NewStyle().Bold(true).Render(short(strings.TrimSpace("‹ Archive "+m.owner), width))
	}
	if m.owner != "" {
		return lipgloss.NewStyle().Bold(true).Render(short("‹ Agents / "+m.owner, width))
	}
	mode := "by Type"
	if m.byProject {
		mode = "by Project"
	}
	if m.onSide() && width >= len("Command Center  ")+len(mode)+3 {
		mode += " ^g"
	}
	title := short("Command Center", width-len(mode)-2)
	return lipgloss.NewStyle().Bold(true).Render(title) + "  " + mode
}

func (m *workspace) sidebar(w int) string {
	width := w - 3
	all := m.scopedRows()
	lines := []string{m.sidebarHeader(width), ansi.Truncate(m.filterLine(width, all), width, "…"), strings.Repeat("─", width)}
	m.sideHits = map[int]int{}
	rows := m.filterRows(all)
	if m.search || m.filter != "" {
		lines = append(lines, mint.Render(short(fmt.Sprintf("/ %s▏ %d/%d", m.filter, len(rows), len(all)), width)))
	}
	if len(rows) == 0 {
		msg := "No sessions · n new"
		switch {
		case m.filter != "" || m.search:
			msg = "No matches · Esc clear"
		case m.archive:
			msg = "No archived threads · Esc Back"
		case m.owner != "" && m.tab != 0:
			msg = "No matches · Esc Back"
		case m.owner != "":
			msg = "No threads · Esc Back"
		case m.tab != 0:
			msg = "No matches · Esc clear"
		}
		if m.disconnected && len(m.sessions) == 0 {
			lines = append(lines, amber.Render("Disconnected · F5 Retry"))
		} else if !m.clock.lists.IsZero() {
			lines = append(lines, ansi.Truncate(m.progress("Loading sessions", m.clock.lists, false), width, "…"))
		} else {
			lines = append(lines, muted.Render(short(msg, width)))
			if len(m.sessions) == 0 && w == m.width && m.filter == "" && m.tab == 0 {
				lines = append(lines, "", "F3 Thread", "   Chat in a directory", "F4 Agent", "   Run a role from an image")
			}
		}
	} else {
		nav, hits, at := m.centerRows(rows, width, w == m.width || m.height < 21)
		space := max(1, m.height-len(lines)-2)
		start := max(0, at-space+1)
		for i := start; i < min(start+space, len(nav)); i++ {
			if hits[i] >= 0 {
				m.sideHits[len(lines)] = hits[i]
			}
			lines = append(lines, nav[i])
		}
	}
	height := m.height - 2
	body := lipgloss.NewStyle().Padding(0, 1).Width(w)
	if w < m.width {
		height = m.height
		for len(lines) < height-1 {
			lines = append(lines, "")
		}
		lines = append(lines, m.sidebarHint(width))
		body = body.BorderRight(true).BorderStyle(lipgloss.NormalBorder())
	}
	body = body.Height(height).MaxHeight(height)
	return body.Render(strings.Join(lines, "\n"))
}

func (m *workspace) sessionLabel(s sessionRow, i, width int, peer titlePeer, dir string, compact bool) string {
	state := m.activity(s)
	marker := "  "
	focused := m.onSide() && i == m.cursor
	if focused || !m.onSide() && s.target == m.selected {
		marker = "› "
	} else if s.target == m.selected {
		marker = "• "
	}
	icon := "○"
	style := lipgloss.NewStyle()
	switch bucket(state) {
	case 1:
		icon = "!"
		style = amber
	case 2:
		icon = m.pulse()
		style = violet
	case 3:
		if state == "Done" {
			icon = "✓"
			style = mint
		}
	}
	detail := state
	if dir != "" && !m.byProject {
		detail = sessionMeta(state, dir)
	}
	if m.byProject {
		detail = sessionMeta(state, cmp.Or(s.kind, "Session"))
	}
	count := s.threadLink()
	titleWidth := width - 4 - ansi.StringWidth(count)
	if compact {
		if ansi.StringWidth(detail) > width/3 {
			detail = state
		}
		detail = short(detail, width/2)
		titleWidth -= ansi.StringWidth(detail) + 1
	}
	detail = short(detail, width-4)
	title := marker + style.Render(icon) + " " + sessionColor(s.id).Bold(focused).Render(m.sessionTitle(s, titleWidth, peer))
	if compact {
		title += strings.Repeat(" ", max(1, width-ansi.StringWidth(title)-ansi.StringWidth(detail)-ansi.StringWidth(count))) + style.Render(detail)
	}
	if count != "" {
		title += strings.Repeat(" ", max(0, width-ansi.StringWidth(title)-ansi.StringWidth(count))) + count
	}
	if compact {
		return title
	}
	return title + "\n    " + style.Render(detail)
}

// Keep the same color when filtering, regrouping or reordering sessions.
func sessionColor(id string) lipgloss.Style {
	colors := [...]string{"111", "215", "151", "183", "217", "81", "222", "147"}
	h := fnv.New32a()
	h.Write([]byte(id))
	return lipgloss.NewStyle().Foreground(lipgloss.Color(colors[h.Sum32()%uint32(len(colors))]))
}

func (s sessionRow) threadLink() string {
	if s.kind != "agent" {
		return ""
	}
	return fmt.Sprintf("  %d ›", s.threadCount)
}
