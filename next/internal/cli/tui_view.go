package cli

import (
	"cmp"
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

const tuiHelp = `Sessions
  ↑ ↓  select     Enter  open     /  search     Tab  switch focus
  F3   new thread      F4  new agent      F6  edit settings
  Working  active run     Approve  F2 needed     Done  finished in background
  F2   actions, approvals, history and iteration controls
  Ctrl+K   mail, images, modules, operations, access and settings

Conversation
  ←  session list when the message is empty
  Enter  send     Ctrl+J  new line     Ctrl+T  tool details
  PgUp / PgDn  page    Shift+↑ ↓  line    Ctrl+Home / End  top / follow
  Sending to an idle agent starts one iteration.
  Session input steers a turn when supported. Tmux adds Enter.
  F5  reload history     Esc  back     Ctrl+C  exit and leave work running

Forms
  Tab / Shift+Tab  switch panes     /  search menus or fields
  Open a session from any page. Confirm before discarding changes.
  ↑ ↓  cycle     Home / End  first / last     Enter  choose or edit
  Type to edit     Enter  apply     Esc  undo edit or go back
  End  select final action     Ctrl+S / Cmd+S  submit     Ctrl+J  new line
  F7  list choices     Ctrl+N  cycle values or load suggestions
  Lists accept JSON arrays. Clear an existing list with [].
  Type true or false for switches. Use absolute paths on the server.`

var (
	mint      = lipgloss.NewStyle().Foreground(lipgloss.Color("#9edfd1"))
	muted     = lipgloss.NewStyle().Foreground(lipgloss.Color("#9aa8be"))
	violet    = lipgloss.NewStyle().Foreground(lipgloss.Color("#c3b4ff"))
	amber     = lipgloss.NewStyle().Foreground(lipgloss.Color("#f5c27b"))
	highlight = mint.Background(lipgloss.Color("#253e46")).Bold(true)
)

func safeText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
}
func short(s string, w int) string {
	return ansi.Truncate(strings.ReplaceAll(safeText(s), "\n", " "), max(1, w), "…")
}
func (m *workspace) sideWidth() int {
	if m.width < 64 {
		if m.onSide() {
			return m.width
		}
		return 0
	}
	return min(34, max(21, m.width/4))
}
func (m *workspace) bodyWidth() int {
	if m.width < 64 {
		return max(8, m.width-4)
	}
	return m.width - m.sideWidth() - 4
}
func (m *workspace) resize(w, h int) {
	m.width, m.height = w, h
	width := m.bodyWidth()
	m.input.SetWidth(width)
	m.feed.SetWidth(width)
	m.feed.SetHeight(max(1, h-11))
	if m.selected.id != "" {
		m.renderFeed()
	}
	for _, p := range m.pages {
		if p.text != nil {
			p.text.SetWidth(width)
			p.text.SetHeight(max(1, h-7))
		}
		if p.form != nil {
			p.form.input.SetWidth(width)
		}
	}
}
func (m *workspace) View() tea.View {
	if m.width < 30 || m.height < 14 {
		return tea.NewView("Resize to 30 × 14 or larger")
	}
	left := m.sideWidth()
	var panes []string
	if left > 0 {
		panes = append(panes, m.sidebar(left))
	}
	if left < m.width {
		body := m.conversation()
		if p := m.top(); p != nil {
			body = m.pageView(p)
		}
		panes = append(panes, lipgloss.NewStyle().Width(m.width-left).Padding(1, 2, 0).Height(m.height-2).MaxHeight(m.height-2).Render(body))
	}
	hints := "Ctrl K Workspace    F2 Actions    Tab Focus    PgUp/Dn Scroll    Ctrl T Tools    F1 Help"
	if m.onSide() {
		hints = "Enter Open   / Search   Tab Pane   F3 Thread   F4 Agent   Ctrl K Workspace   F1 Help"
	}
	if p := m.top(); p != nil && !p.side {
		hints = "↑ ↓ Select    / Search    Enter Open    Tab Pane    Esc Back"
		if p.all != nil {
			hints = "↑ ↓ Select    Enter Choose    Tab Pane    Esc Cancel search"
		}
		if p.form != nil {
			hints = "↑ ↓ Field   / Search   Enter Select   Ctrl S Submit   Tab Pane   Esc Back"
		}
		if p.form != nil && p.form.editing {
			hints = "Enter Apply   Ctrl J Newline   Esc Undo edit   Ctrl S Submit   Tab Pane"
		}
		if p.text != nil {
			hints = "↑ ↓ Scroll    PgUp PgDn Page    Tab Pane    Esc Back"
		}
		if p.confirm {
			hints = "↑ ↓ Select    Enter Choose    Esc Keep editing"
		}
	}
	foot := muted.Render(short(hints, m.width-2))
	if m.notice != "" {
		foot = amber.Render(short(m.notice, m.width-2))
	}
	v := tea.NewView(lipgloss.JoinHorizontal(lipgloss.Top, panes...) + "\n " + foot)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *workspace) sidebar(w int) string {
	width := w - 3
	nav := []string{}
	hits := map[int]int{}
	at := 0
	rows := m.filtered()
	for index, group := range []string{"thread", "agent"} {
		hits[len(nav)] = -1 - index
		key := "F3"
		if group == "agent" {
			key = "F4"
		}
		nav = append(nav, muted.Render(strings.ToUpper(group)+"S  + "+key))
		for i, s := range rows {
			if s.kind != group {
				continue
			}
			label := m.sessionLabel(s, i, width)
			if i == m.cursor {
				at = len(nav)
			}
			hits[len(nav)] = i
			nav = append(nav, label)
		}
		nav = append(nav, "")
	}
	search := muted.Render("/ Search sessions")
	if m.search || m.filter != "" {
		cursor := ""
		if m.search && m.onSide() {
			cursor = "▏"
		}
		search = mint.Render(short("/ "+m.filter+cursor, width))
	}
	head := mint.Render(short("◆ tariboy  "+m.config.Context, width)) + "\n\n" + search + "\n\n"
	space := m.height - 10
	step := 1
	if len(nav)*2 <= space {
		step = 2
		nav = strings.Split(strings.Join(nav, "\n\n"), "\n")
	}
	start := min(max(0, at-space+1), max(0, len(nav)-space))
	lines := nav[start:min(len(nav), start+space)]
	m.sideHits = map[int]int{}
	for line, i := range hits {
		if n := step*line - start; n >= 0 && n < len(lines) {
			m.sideHits[n+5] = i
		}
	}
	bottom := violet.Render("≡ Workspace  ^K")
	if m.onSide() && m.cursor == len(rows) {
		bottom = highlight.Render("❯ Workspace  ^K")
	}
	body := head + strings.Join(lines, "\n") + strings.Repeat("\n", space-len(lines)+1) + bottom
	return lipgloss.NewStyle().Background(lipgloss.Color("#171e2b")).Width(w).Height(m.height-2).Padding(1, 1, 0, 2).Render(body)
}

func (m *workspace) conversation() string {
	if m.selected.id == "" {
		return mint.Render("Welcome to Tariboy") + "\n\n" + lipgloss.NewStyle().Width(m.bodyWidth()).Render("Select a thread or agent on the left.\n\nF3    New thread\nF4    New agent\nCtrl K    Workspace\nF1    Keyboard shortcuts")
	}
	s := m.current()
	key, _ := m.destination()
	hint := map[string]string{"thread send": "Message this thread…", "iteration start": "Start a new iteration…", "iteration send": "Steer the current turn…"}[key]
	if m.iteration.Status == "running" && m.iteration.ExecutionMode == "tmux" {
		hint = "Send to tmux + Enter…"
	}
	m.input.Placeholder = cmp.Or(hint, "Read only · "+m.iteration.Status)
	status := m.activity(s)
	switch current := s.settings.(type) {
	case core.Agent:
		if current.Running {
			status += " · Auto on"
		} else {
			status += " · Manual"
		}
	case core.Thread:
		if current.Status == "permission" {
			status = "Approval needed · F2"
		} else if status != "Unknown" && status != "Sending" {
			status += " · " + strings.TrimSpace(current.Status+" "+current.Reason)
		}
	}
	w := m.bodyWidth()
	header := mint.Render(short(s.title, w/2)) + "  " + muted.Render(short(status, w/2-2))
	return header + "\n\n" + m.feed.View() + "\n" + mint.Render(short(m.readingLine(), w)) + "\n" + m.input.View() + "\n" + muted.Render(short(cmp.Or(m.historyInfo, s.meta), w))
}

func (m *workspace) renderFeed() {
	bottom := m.feed.AtBottom()
	var b strings.Builder
	m.toolHits = map[int]int{}
	if m.toggled == nil {
		m.toggled = map[int]bool{}
	}
	line := 0
	appendText := func(text string) {
		wrapped := ansi.Hardwrap(text, m.feed.Width(), true)
		b.WriteString(wrapped)
		line += strings.Count(wrapped, "\n")
	}
	appendText(safeText(m.journal))
	i := 0
	m.liveLines = m.liveLines[:0]
	for part, events := range []timeline{m.history, m.events} {
		for _, e := range events {
			if part == 1 {
				m.liveLines = append(m.liveLines, line)
			}
			start := line
			expanded := m.expanded != m.toggled[i]
			appendText(eventLine(e, expanded, m.feed.Width()))
			if e.Kind == "tool" || e.Kind == "result" {
				m.toolHits[start] = i
				if !expanded && line > start+1 {
					m.toolHits[start+1] = i
				}
			}
			i++
		}
	}
	m.liveLines = append(m.liveLines, line)
	if b.Len() == 0 {
		b.WriteString(muted.Render(short(m.emptyFeed(), m.bodyWidth())))
	}
	m.feed.SetContent(b.String())
	if bottom {
		m.feed.GotoBottom()
	}
}
func commandPreview(command, status string, width int) string {
	// Both lines start after the disclosure arrow and the status icon.
	room := max(1, width-7)
	last := max(1, room-2-ansi.StringWidth(status))
	text := "$ " + strings.ReplaceAll(safeText(command), "\n", " ↵ ")
	if ansi.StringWidth(text) <= last {
		return text
	}
	first := ansi.Truncate(text, room, "")
	if i := strings.LastIndexByte(first, ' '); i > len(first)/2 && ansi.StringWidth(text[i+1:]) <= last {
		return text[:i] + "\n       " + text[i+1:]
	}
	return first + "\n       " + short(text[len(first):], last)
}

func eventLine(e harnesskit.Event, expanded bool, width int) string {
	text, status := safeText(e.Text), safeText(e.Status)
	switch e.Kind {
	case "delta", "message":
		return "\n" + violet.Render("Assistant") + "\n" + text + "\n"
	case "user":
		return "\n" + mint.Render("You") + "\n" + text + "\n"
	case "permission":
		return amber.Render("! Permission · "+text+"   "+safeText(strings.Join(e.Choices, " / "))) + "\n"
	case "tool", "result":
		icon := mint.Render("✓")
		if status == "failed" || status == "declined" {
			icon = amber.Render("×")
		} else if e.Kind == "tool" && status != "completed" {
			icon = violet.Render("·")
		}
		status = cmp.Or(status, e.Kind)
		if e.ExitCode != nil {
			status += fmt.Sprintf(" · exit %d", *e.ExitCode)
		}
		label := cmp.Or(text, "Tool")
		if !expanded && e.Command != "" {
			return "  ▸ " + icon + "  " + commandPreview(e.Command, status, width) + "  " + status + "\n"
		}
		if expanded {
			detail := cmp.Or(e.Call, e.Detail, "No command or target available")
			if e.Command != "" {
				detail = "$ " + e.Command
			}
			status += "\n      " + safeText(detail)
		} else if e.Detail != "" {
			label = short(e.Detail, width-9-ansi.StringWidth(status))
		}
		line := fmt.Sprintf("%s  %-22s  %s\n", icon, label, status)
		if expanded {
			if e.ItemID != "" {
				line += muted.Render("      Item  "+safeText(e.ItemID)) + "\n"
			}
			if e.RequestID != "" {
				line += muted.Render("      Turn  "+safeText(e.RequestID)) + "\n"
			}
			return "  ▾ " + line
		}
		return "  ▸ " + line
	case "error":
		return amber.Render(status+" "+text) + "\n"
	default:
		return muted.Render(strings.TrimSpace(safeText(e.Kind)+"  "+status+"  "+text)) + "\n"
	}
}

func (m *workspace) pageView(p *page) string {
	w := m.bodyWidth()
	title := p.title
	if p.all != nil {
		title = "/ " + p.query + "▏  ·  " + title
	}
	if !p.side {
		title = "❯ " + title
	}
	head := mint.Render(short(title, w)) + "\n\n"
	if p.all != nil && len(p.items) == 0 {
		return head + muted.Render("No matches")
	}
	if p.text != nil {
		return head + p.text.View()
	}
	if p.form != nil {
		return head + m.formView(p)
	}
	count := max(1, (m.height-6)/2)
	start := max(0, p.cursor-count+1)
	var b strings.Builder
	b.WriteString(head)
	for i := start; i < min(start+count, len(p.items)); i++ {
		it := p.items[i]
		line := short(it.label, w)
		if i == p.cursor && !p.side {
			if p.confirm {
				line = short("❯ "+it.label, w)
			}
			line = highlight.Width(w).Render(line)
		}
		fmt.Fprintln(&b, line)
		fmt.Fprintln(&b, muted.Render(short(it.detail, w)))
	}
	return b.String()
}
