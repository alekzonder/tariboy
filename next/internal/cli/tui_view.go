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
  Ctrl+G  single pane    ← / →  jump to threads / agents in the list
  F3   new thread      F4  new agent      F6  edit settings
  Working  active run     Approve  F2 needed     Done  finished in background
  F2 / F6  act on the focused row or open conversation
  /    search all commands from Ctrl+K or include More actions in F2
  Delete and reset require an explicit choice. Ctrl+] detaches a terminal.
  Ctrl+K   mail, images, modules, operations, access and settings

Conversation
  ←  session list when the message is empty
  Enter  send     Ctrl+J  new line     Ctrl+T  tool details
  F8  expand or shrink editor
  Alt+↑ ↓  select tool    Enter  toggle    Alt+D  diagnostics    Esc  write
  PgUp / PgDn  page    Shift+↑ ↓  line    Ctrl+Home / End  top / follow
  Sending to an idle agent starts one iteration.
  Session input steers a turn when supported. Tmux adds Enter.
  Esc  stop an active turn with empty input (except tmux), otherwise back
  F5  reload history     Ctrl+C  exit and leave work running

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
		if r == 0x1b {
			return '␛'
		}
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
	if m.width < 64 || m.collapsed {
		if m.onSide() {
			return m.width
		}
		return 0
	}
	return min(34, max(21, m.width/4))
}
func (m *workspace) bodyWidth() int {
	if m.width < 64 || m.collapsed {
		return max(8, m.width-4)
	}
	return m.width - m.sideWidth() - 4
}
func (m *workspace) resize(w, h int) {
	m.width, m.height = w, h
	width := m.bodyWidth()
	bottom := m.feed.AtBottom()
	m.input.SetWidth(width)
	height := 3
	if m.largeInput {
		height = max(3, h-10)
	}
	m.input.SetHeight(height)
	m.feed.SetWidth(width)
	m.feed.SetHeight(max(1, h-8-height))
	if bottom {
		m.feed.GotoBottom()
	}
	if m.selected.id != "" {
		m.renderFeed()
	}
	for _, p := range m.pages {
		if p.text != nil {
			p.text.SetWidth(width)
			p.text.SetHeight(m.reviewHeight(p))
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
	info := ""
	if m.notice != "" {
		info = amber.Render(short(m.notice, m.width-2))
	} else if m.onSide() {
		rows := m.filtered()
		if m.cursor < len(rows) {
			info = mint.Render(m.sessionSummary(rows[m.cursor]))
		}
	}
	foot := muted.Render(m.shortcuts())
	v := tea.NewView(lipgloss.JoinHorizontal(lipgloss.Top, panes...) + "\n " + info + "\n " + foot)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *workspace) shortcuts() string {
	var hints string
	if m.onSide() {
		hints = "Enter Open  / Search  F2 Actions  F6 Settings  ←→ Group  Tab Pane  F1 Help"
		if m.search || m.filter != "" {
			hints = "Enter Open  Esc Clear  ↓ Results  Tab Pane"
		}
	} else if p := m.top(); p != nil {
		switch {
		case p.confirm:
			hints = "Enter Choose  Esc Back  ↑↓ Select"
		case p.text != nil && len(p.items) > 0:
			hints = "Enter Choose  Esc Back  ↑↓ Select  PgUp/Dn Scroll"
		case p.text != nil:
			hints = "↑↓ Scroll  Esc Back  PgUp/Dn Page  Tab Pane"
		case p.form != nil && p.form.destructive():
			hints = "Enter Review  Esc Back  End Select action"
		case p.form != nil && p.form.editing:
			hints = "Enter Apply  Esc Undo edit  ^S Submit  ^J Newline  Tab Pane"
		case p.form != nil:
			hints = "↑↓ Field  Enter Select  ^S Submit  Esc Back  / Search  Tab Pane"
		case p.all != nil:
			hints = "Enter Choose  Esc Cancel  ↑↓ Select  Tab Pane"
		default:
			hints = "Enter Open  Esc Back  ↑↓ Select  / Search  Tab Pane"
		}
	} else if m.toolFocus > 0 {
		hints = "Enter Toggle  Esc Write  Alt+D Diagnostics  Alt+↑↓ Tool"
	} else {
		hints = "F2 Actions  F6 Settings  ^T Tools  Tab Pane  F1 Help"
		if key, _ := m.destination(); key != "" {
			hints = "Enter Send  ^J Newline  " + hints
		}
		if key, _ := m.stopAction(); key != "" && m.input.Value() == "" {
			hints = "Esc Stop  " + hints
		}
	}
	for ansi.StringWidth(hints) > m.width-2 {
		hints = hints[:strings.LastIndex(hints, "  ")]
	}
	return hints
}

func (m *workspace) sidebar(w int) string {
	width := w - 3
	nav := []string{}
	hits := map[int]int{}
	at := 0
	rows := m.filtered()
	peers := similarTitles(rows, width)
	for index, group := range []string{"thread", "agent"} {
		hits[len(nav)] = -1 - index
		key := "F3"
		if group == "agent" {
			key = "F4"
		}
		nav = append(nav, muted.Render(strings.ToUpper(group)+"S  + "+key))
		if m.height >= 30 {
			nav = append(nav, "")
		}
		for i, s := range rows {
			if s.kind != group {
				continue
			}
			label := m.sessionLabel(s, i, width, peers[i])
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
		count := fmt.Sprintf(" %d/%d", len(rows), len(m.sessions))
		search = mint.Render(short("/ "+m.filter+cursor, width-len(count)) + count)
	}
	head := mint.Render(short("◆ tariboy  "+m.config.Context, width)) + "\n\n" + search + "\n\n"
	space := m.height - 10
	start := min(max(0, at-space+1), max(0, len(nav)-space))
	lines := nav[start:min(len(nav), start+space)]
	m.sideHits = map[int]int{}
	for line, i := range hits {
		if n := line - start; n >= 0 && n < len(lines) {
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
	terminal := key == "iteration send" && m.iteration.ExecutionMode == "tmux"
	if terminal {
		hint = "Send to tmux + Enter…"
	}
	m.input.Placeholder = cmp.Or(hint, "Read only · "+m.iteration.Status)
	status := m.activity(s)
	switch current := s.settings.(type) {
	case core.Agent:
		if reason := sessionHint(current); reason != "" && m.iteration.Status != "running" {
			m.input.Placeholder = "Persistent session paused"
			if saved := current.SavedSession; saved != nil {
				m.input.Placeholder = "Saved · " + safeText(sessionMeta(saved.Harness, saved.Digest[:min(len(saved.Digest), 8)], saved.CWD))
			}
			s.meta = reason
		} else if current.Running {
			status += " · Auto on"
		} else {
			status += " · Manual"
		}
	case core.Thread:
		if current.Status == "permission" {
			status = "Approval needed · F2"
		} else if current.Status == "unloaded" {
			status += " · Unloaded"
		}
	}
	w := m.bodyWidth()
	subtitle := ""
	if terminal {
		status = "Terminal preview"
		keys := "F2 Attach   Ctrl+] Detach"
		if m.onSide() {
			keys = "Tab for terminal actions"
		} else if w >= len(keys)+21 {
			keys = "Keys go to Tariboy   " + keys
		}
		subtitle = amber.Render(keys)
	}
	status = short(status, w-10)
	header := mint.Render(middle(strings.ReplaceAll(safeText(s.title), "\n", " "), w-2-ansi.StringWidth(status))) + "  " + muted.Render(status)
	return header + "\n" + subtitle + "\n" + m.feed.View() + "\n" + m.composerRule(w) + "\n" + m.input.View() + "\n" + muted.Render(short(cmp.Or(m.historyInfo, s.meta), w))
}

func (m *workspace) composerRule(w int) string {
	label := m.readingLine()
	if count := m.input.LineCount(); count > 1 || m.largeInput {
		first := m.input.PositionAt(0, 0).Row + 1
		last := m.input.PositionAt(0, m.input.Height()-1).Row + 1
		action := "Expand"
		if m.largeInput {
			action = "Shrink"
		}
		label = fmt.Sprintf("%d–%d/%d  F8 %s  %s", first, last, count, action, label)
	}
	if label != "" {
		label = "── " + short(strings.TrimSpace(label), w-5) + " "
	}
	return mint.Render(label + strings.Repeat("─", w-ansi.StringWidth(label)))
}

func (m *workspace) renderFeed() {
	bottom := m.feed.AtBottom()
	offset := m.feed.YOffset()
	var selected toolRow
	focused := m.toolFocus > 0
	if focused {
		selected = m.tools[m.toolFocus-1]
		m.toolFocus = 0
	}
	clear(m.tools)
	m.tools = m.tools[:0]
	var b strings.Builder
	m.toolHits = map[int]int{}
	if m.toggled == nil {
		m.toggled = map[toolID]bool{}
	}
	line := 0
	appendText := func(text string) {
		wrapped := ansi.Hardwrap(text, m.feed.Width(), true)
		b.WriteString(wrapped)
		line += strings.Count(wrapped, "\n")
	}
	appendText(safeText(ansi.Strip(m.journal)))
	m.liveLines = m.liveLines[:0]
	for part, events := range []timeline{m.history, m.events} {
		failed := 0
		for _, e := range events {
			if part == 1 {
				m.liveLines = append(m.liveLines, line)
			}
			start := line
			if e.Kind == "started" || e.Kind == "user" {
				failed = 0
			}
			if e.Kind == "done" && failed > 0 {
				e.Text += fmt.Sprintf(" · %d failed tool", failed)
				if failed > 1 {
					e.Text += "s"
				}
				failed = 0
			}
			if e.Kind != "tool" && e.Kind != "result" {
				appendText(conversationLine(e, false, m.feed.Width(), m.selected.kind == "agent"))
				continue
			}
			if toolFailed(e) {
				failed++
			}
			i := len(m.tools)
			id := toolID{session: e.SessionID, turn: e.RequestID, item: e.ItemID}
			if id.item == "" {
				id.ordinal = i + 1
			}
			expanded := m.expanded != m.toggled[id]
			rendered := toolLine(e, expanded, m.feed.Width())
			if focused && id == selected.id {
				m.toolFocus = i + 1
				rendered = mint.Render("❯ ") + strings.TrimPrefix(rendered, "  ")
			}
			appendText(rendered)
			m.tools = append(m.tools, toolRow{id, start, line - start, e})
			m.toolHits[start] = i
			if !expanded && line > start+1 {
				m.toolHits[start+1] = i
			}
		}
	}
	m.liveLines = append(m.liveLines, line)
	if b.Len() == 0 {
		b.WriteString(muted.Render(short(m.emptyFeed(), m.bodyWidth())))
	}
	m.feed.SetContent(b.String())
	m.restoreToolPosition(selected, offset, bottom)
}

func (m *workspace) restoreToolPosition(selected toolRow, offset int, bottom bool) {
	if m.toolFocus > 0 && selected.line >= offset && selected.line < offset+m.feed.Height() {
		tool := m.tools[m.toolFocus-1]
		// Keep the header in place unless more room is needed to read the result.
		row := min(selected.line-offset, max(0, m.feed.Height()-tool.height))
		m.feed.SetYOffset(tool.line - row)
		return
	}
	if m.toolFocus == 0 && selected.height > 0 {
		m.input.Focus()
	}
	if bottom {
		m.feed.GotoBottom()
	}
}

func conversationLine(e harnesskit.Event, expanded bool, width int, agent bool) string {
	if agent && e.Kind == "user" {
		return "\n" + mint.Render("Agent input") + "\n" + safeText(e.Text) + "\n"
	}
	return eventLine(e, expanded, width)
}

func eventLine(e harnesskit.Event, expanded bool, width int) string {
	text, status := safeText(e.Text), safeText(e.Status)
	switch e.Kind {
	case "delta", "message":
		return "\n" + violet.Render("Assistant") + "\n" + chatMarkdown(text, width) + "\n"
	case "user":
		return "\n" + mint.Render("You") + "\n" + text + "\n"
	case "notice":
		return muted.Render(text) + "\n"
	case "started":
		return ""
	case "done":
		return muted.Render(strings.TrimSpace("Turn "+cmp.Or(status, "finished")+" "+text)) + "\n"
	case "permission":
		return amber.Render("Permission requested · "+text) + "\n"
	case "tool", "result":
		return toolLine(e, expanded, width)
	case "error":
		return amber.Render(status+" "+text) + "\n"
	default:
		return muted.Render(strings.TrimSpace(safeText(e.Kind)+"  "+status+"  "+text)) + "\n"
	}
}

func (m *workspace) menuLayout(p *page) (int, int) {
	if p.actions {
		return max(1, m.height-8), 1
	}
	return max(1, (m.height-6)/2), 2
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
		if len(p.items) > 0 {
			body := head + p.text.View() + "\n\n"
			for i, item := range p.items {
				line := short("  "+item.label, w)
				if i == p.cursor && !p.side {
					line = highlight.Width(w).Render(short("❯ "+item.label, w))
				}
				body += line + "\n"
			}
			return body
		}
		return head + p.text.View()
	}
	if p.form != nil {
		return head + m.formView(p)
	}
	count, _ := m.menuLayout(p)
	start := max(0, p.cursor-count+1)
	var b strings.Builder
	b.WriteString(head)
	for i := start; i < min(start+count, len(p.items)); i++ {
		it := p.items[i]
		label := it.label
		if p.actions {
			label = cmp.Or(actionLabels[it.label], it.label)
		}
		line := short(label, w)
		if i == p.cursor && !p.side {
			line = short("❯ "+label, w)
			line = highlight.Width(w).Render(line)
		}
		fmt.Fprintln(&b, line)
		if !p.actions {
			fmt.Fprintln(&b, muted.Render(short(it.detail, w)))
		}
	}
	if p.actions {
		it := p.items[p.cursor]
		fmt.Fprintln(&b)
		fmt.Fprintln(&b, muted.Render(short(it.detail, w)))
		if p.all == nil {
			return m.actionContext(b.String(), w)
		}
	}
	return b.String()
}

func (m *workspace) actionContext(menu string, width int) string {
	space := m.height - 5 - strings.Count(menu, "\n")
	if space < 2 {
		return menu
	}
	lines := strings.Split(strings.TrimSpace(m.feed.View()), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return menu
	}
	return menu + muted.Render(strings.Repeat("─", width)) + "\n" + strings.Join(lines[max(0, len(lines)-space):], "\n")
}

type toolID struct {
	session, turn, item string
	ordinal             int
}

type toolRow struct {
	id           toolID
	line, height int
	event        harnesskit.Event
}

func (m *workspace) pickTool(previous bool) tea.Cmd {
	next := m.toolFocus + 1
	if previous {
		next = m.toolFocus - 1
		if m.toolFocus == 0 {
			next = len(m.tools)
		}
	}
	if next < 1 || next > len(m.tools) {
		m.notice = "No more tools"
		return nil
	}
	m.toolFocus = next
	m.input.Blur()
	line := m.tools[next-1].line
	if line < m.feed.YOffset() || line >= m.feed.YOffset()+m.feed.Height() {
		m.feed.SetYOffset(max(0, line-1))
	}
	m.renderFeed()
	return nil
}

func (m *workspace) leaveTool() tea.Cmd {
	m.toolFocus = 0
	m.renderFeed()
	return m.input.Focus()
}

func (m *workspace) toggleTool(i int) {
	id := m.tools[i].id
	m.toggled[id] = !m.toggled[id]
	m.renderFeed()
}

func (m *workspace) toolDiagnostics() tea.Cmd {
	e := m.tools[m.toolFocus-1].event
	lines := []string{cmp.Or(e.Text, "Tool"), cmp.Or(e.Command, e.Call, e.Detail, "No command or target available")}
	if e.ItemID != "" {
		lines = append(lines, "Item  "+e.ItemID)
	}
	if e.RequestID != "" {
		lines = append(lines, "Turn  "+e.RequestID)
	}
	return m.showText("Tool diagnostics", strings.Join(lines, "\n"))
}
