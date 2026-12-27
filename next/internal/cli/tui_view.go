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
  ↑ ↓  select     → / Enter  open     /  search     Esc  back
  t  browse the focused agent’s threads     Esc  back to agents
  Ctrl+G  group by type / project     Tab  filter     Shift+↑ ↓  group
  F3   new thread      F4  new agent      F6  edit settings
  Working  active run     Approve  F2 needed     Done  finished in background
  Needs you  approvals, failures, lost or paused sessions, uncertain delivery
  +1  open conversation outside the active status filter
  F2 / F6  act on the focused row or open conversation
  /    search all commands from Ctrl+K or include More actions in F2
  Delete and reset require an explicit choice. Ctrl+] detaches a terminal.
  Ctrl+K   mail, images, modules, operations, access and settings

Conversation
  ←  sessions with empty input    Ctrl+X A  sessions    Ctrl+X O  chat only
  ?  shortcuts     /  commands     Esc  keep literal slash input
  Enter  send     Ctrl+J  new line     Ctrl+T  tool details
  Tools show elapsed time. Expand for the full command and available output.
  F8  expand or shrink editor
  Alt+↑ ↓  select tool    Enter  toggle    Alt+D  diagnostics    Esc  write
  PgUp / PgDn  page    Shift+↑ ↓  line    Ctrl+Home / End  top / follow
  Sending to an idle agent starts one iteration.
  Session input steers a turn when supported. Tmux adds Enter.
  Esc  stop an active turn with empty input (except tmux), otherwise back
  F5  reload history     Ctrl+C  exit and leave work running

` + formHelp

const formHelp = `Forms
  Tab / Shift+Tab  switch panes     /  search menus or fields
  Open a session from any page. Confirm before discarding changes.
  ↑ ↓  cycle     Home / End  first / last     Enter  choose or edit
  Type to edit     Enter  apply     Esc  undo edit or go back
  End  select final action     Ctrl+S / Cmd+S  submit     Ctrl+J  new line
  F7  list choices     Ctrl+N  cycle values or load suggestions
  Lists accept JSON arrays. Clear an existing list with [].
  Choose switches and permissions from the list. Use server paths.`

var (
	mint      = lipgloss.NewStyle().Foreground(lipgloss.Color("#9edfd1"))
	muted     = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))
	violet    = lipgloss.NewStyle().Foreground(lipgloss.Color("#c3b4ff"))
	amber     = lipgloss.NewStyle().Foreground(lipgloss.Color("#f5c27b"))
	highlight = lipgloss.NewStyle().Bold(true).Reverse(true)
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
	if m.width < 100 || m.collapsed {
		if m.onSide() {
			return m.width
		}
		return 0
	}
	return min(36, m.width*3/10)
}
func (m *workspace) bodyWidth() int {
	if m.width < 100 || m.collapsed {
		return max(8, m.width-4)
	}
	return m.width - m.sideWidth() - 4
}

const feedTop = 2

func (m *workspace) sizeEditor() {
	height := min(3, m.input.Height())
	if m.largeInput {
		height = max(3, m.height-10)
	}
	bottom := m.feed.AtBottom()
	// MaxHeight also caps the wrap cache. Limit only the visible rows.
	m.input.SetHeight(height)
	m.feed.SetHeight(max(1, m.height-feedTop-5-height))
	if bottom {
		m.feed.GotoBottom()
	}
}

// Wrapping can change within a single long message. Count visible
// characters rather than terminal rows or the padding added by Lip Gloss.
type readingPosition struct {
	width, row, chars int
}

func visibleChars(line string) int {
	n := 0
	for _, r := range line {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func (m *workspace) readingPosition() readingPosition {
	if m.feed.AtBottom() {
		return readingPosition{}
	}
	p := readingPosition{width: m.feed.Width(), row: m.feed.YOffset()}
	i := 0
	for line := range strings.SplitSeq(ansi.Strip(m.feed.GetContent()), "\n") {
		if i == p.row {
			break
		}
		p.chars += visibleChars(line)
		i++
	}
	return p
}

func (m *workspace) restorePosition(p readingPosition) {
	if p.width == 0 {
		m.feed.GotoBottom()
		return
	}
	if p.width != m.feed.Width() {
		p.row = 0
		for line := range strings.SplitSeq(ansi.Strip(m.feed.GetContent()), "\n") {
			p.chars -= visibleChars(line)
			if p.chars < 0 {
				break
			}
			p.row++
		}
	}
	m.feed.SetYOffset(p.row)
}

func (m *workspace) resize(w, h int) {
	position := m.readingPosition()
	m.width, m.height = w, h
	width := m.bodyWidth()
	m.input.SetWidth(width)
	m.sizeEditor()
	m.feed.SetWidth(width)
	if m.selected.id != "" {
		m.renderFeed()
		if m.toolFocus == 0 {
			m.restorePosition(position)
		}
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
	if m.tooSmall() {
		v := tea.NewView("Resize to 30 × 14 or larger")
		v.AltScreen = true
		return v
	}
	left := m.sideWidth()
	var panes []string
	padding := " "
	if left > 0 {
		panes = append(panes, m.sidebar(left))
	}
	if left < m.width {
		padding = "  "
		top := 0
		var body string
		if p := m.top(); p != nil && !p.slash {
			top = 1
			body = m.pageView(p)
			if n := m.pageOffset(p); n > 0 {
				body = m.contextAbove(body, n)
			}
		} else {
			body = m.conversation()
		}
		panes = append(panes, lipgloss.NewStyle().Width(m.width-left).Padding(top, 2, 0).Height(m.height-2).MaxHeight(m.height-2).Render(body))
	}
	w := m.bodyWidth()
	info := ""
	var focused sessionRow
	if m.onSide() {
		rows := m.filtered()
		if m.cursor < len(rows) {
			focused = rows[m.cursor]
		}
	}
	if m.busy {
		info = ansi.Truncate(m.progress(safeText(cmp.Or(m.notice, "Working")), m.clock.action, false), w, "…")
	} else if m.notice != "" {
		info = amber.Render(short(m.notice, w))
	} else if m.onSide() {
		if focused.id != "" && (m.selected.id != "" || left == m.width || m.top() != nil) {
			info = muted.Render(short(sessionMeta(focused.title, m.activity(focused), project(focused)), w))
		}
	} else if m.selected.id != "" && (m.top() == nil || m.top().slash) {
		info = m.chatInfo()
	}
	last := len(panes) - 1
	panes[last] += "\n" + padding + info + "\n" + padding + m.shortcuts(focused)
	v := tea.NewView(lipgloss.JoinHorizontal(lipgloss.Top, panes...))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *workspace) shortcuts(focused sessionRow) string {
	var hints string
	if m.onSide() {
		hints = "Tab Filter  ^G Group  n New  ^K Workspace  ? Help"
		if m.sideWidth() == m.width {
			hints = "↑↓ Move  → Open  / Search  " + hints
		}
		if m.top() != nil {
			hints = "→ Open  Tab Pane  Esc Back"
		} else if m.disconnected && len(m.sessions) == 0 {
			hints = "^K Workspace  ? Help"
		} else if len(m.sessions) == 0 {
			hints = "n New  ? Help  ^K Workspace"
		}
		if m.owner != "" {
			hints = "Esc Back  → Open  / Search  ? Help"
		}
		if m.top() == nil {
			if m.archive {
				hints = "/ Search  Esc Back  Tab Filter  ^G Group  ? Help"
			} else {
				hints = "A Open archive  " + hints
			}
			if th, ok := focused.settings.(core.Thread); ok {
				switch archiveAction(th) {
				case "thread archive":
					hints = "a Archive  " + hints
				case "thread restore":
					hints = "a Restore  " + hints
				}
			}
		}
		if m.search || m.filter != "" {
			hints = "Enter Open  Esc Clear  ↓ Results"
		}
		if !m.search && focused.kind == "agent" {
			hints = "t Threads  " + hints
		}
	} else if p := m.top(); p != nil {
		hints = m.pageShortcuts(p)
	} else if m.help {
		hints = "? / Esc Close"
	} else if m.toolFocus > 0 {
		hints = "Enter Toggle  Esc Write  Alt+D Diagnostics"
	} else {
		hints = m.chatShortcuts()
	}
	for ansi.StringWidth(hints) > m.bodyWidth() {
		hints = hints[:strings.LastIndex(hints, "  ")]
	}
	return hints
}

func (m *workspace) chatShortcuts() string {
	if m.archived() {
		return "← Sessions  F2 Actions"
	}
	empty := m.input.Value() == ""
	if key, _ := m.stopAction(); empty && key != "" {
		return "Esc Stop  ← Sessions  ? Help"
	}
	if m.sending[m.selected].uncertain {
		return "F2 Actions  F5 Reload"
	}
	if empty {
		if m.bodyWidth() < 32 {
			return "← Sessions  ? Help"
		}
		if th, ok := m.current().settings.(core.Thread); ok && th.Agent == "" && !processThread(th) {
			return "← for sessions  ? for shortcuts  F6 Model and effort"
		}
		return "← for sessions  ? for shortcuts"
	}
	if key, _ := m.destination(); key == "" || m.busy || !m.sending[m.selected].at.IsZero() || m.waitingForHistory() {
		return "F2 Actions  ^X A Sessions"
	}
	return "Enter Send  ^J Newline  ^X A Sessions"
}

func (m *workspace) pageShortcuts(p *page) string {
	switch {
	case p.slash:
		if len(p.items) == 0 {
			return "Esc Keep text  Backspace Edit"
		}
		return "Enter Choose  Esc Keep text  ↑↓ Select"
	case p.confirm:
		return "Enter Choose  Esc Back  ↑↓ Select"
	case p.text != nil && len(p.items) > 0:
		return "Enter Choose  Esc Back  ↑↓ Select  PgUp/Dn Scroll"
	case p.text != nil:
		return "↑↓ Scroll  Esc Back  PgUp/Dn Page  Tab Pane"
	case p.form != nil && p.form.destructive():
		return "Enter Review  Esc Back  End Select action"
	case p.form != nil && m.bodyWidth() < 46:
		if p.form.editing {
			return "Enter OK  ^S Submit  Esc"
		}
		return "↑↓ Enter  ^S Submit  Esc"
	case p.form != nil && p.form.editing:
		return "Enter Apply  Esc Undo edit  ^S Submit  ^J Newline  Tab Pane"
	case p.form != nil:
		return "↑↓ Field  Enter Select  ^S Submit  Esc Back  / Search  Tab Pane"
	case p.all != nil:
		return "Enter Choose  Esc Cancel  ↑↓ Select  Tab Pane"
	default:
		return "Enter Open  Esc Back  ↑↓ Select  / Search  Tab Pane"
	}
}

func (m *workspace) welcome() string {
	if m.disconnected && len(m.sessions) == 0 {
		return amber.Render("Check the connection to " + short(m.config.Context, m.bodyWidth()-25) + ".")
	}
	w := m.bodyWidth()
	intro := "Start a conversation or create an agent."
	if rows := m.filtered(); m.cursor < len(rows) {
		s := rows[m.cursor]
		intro = sessionColor(s.id).Bold(true).Render(short(s.title, w)) + "\n" +
			short(sessionMeta(s.kind, m.activity(s), s.meta), w) +
			"\n" + mint.Render(shortTail(project(s), w)) + "\n\n› Enter to open    F2 Actions    F6 Settings"
	} else if m.owner != "" {
		intro = "Esc to return to agents"
	} else if len(m.sessions) > 0 {
		intro = "No matches · Esc to clear filters"
	}
	return lipgloss.NewStyle().Bold(true).Render(">_ Tariboy  "+short(m.config.Context, w-12)) +
		"\n\n" + intro + "\n\n" + muted.Render("F3  New thread    F4  New agent    ^K  Workspace    ?  Shortcuts")
}

func (m *workspace) composerView(th core.Thread) string {
	if th.ArchivedAt != "" {
		return muted.Render("Read only · F2 Actions") + strings.Repeat("\n", max(0, m.input.Height()-1))
	}
	return m.input.View()
}

func (m *workspace) conversation() string {
	if m.selected.id == "" {
		return m.welcome()
	}
	s := m.current()
	key, _ := m.destination()
	hint := map[string]string{"thread send": "Message this thread…", "iteration start": "Start a new iteration…", "iteration send": "Steer the current turn…"}[key]
	th, _ := s.settings.(core.Thread)
	terminal := key == "iteration send" && m.iteration.ExecutionMode == "tmux" || key == "thread send" && th.ExecutionMode == "tmux" && th.RunID != ""
	if th.Agent != "" && key == "iteration start" {
		hint = "Continue this persistent thread…"
	}
	if key == "thread send" && th.RequestID != "" {
		hint = "Steer the current turn…"
	}
	if terminal {
		hint = "Send to tmux + Enter…"
	}
	m.input.Placeholder = cmp.Or(hint, "Read only · F2 Actions")
	status := m.activity(s)
	switch current := s.settings.(type) {
	case core.Agent:
		if reason := sessionHint(current); reason != "" && m.iteration.Status != "running" {
			m.input.Placeholder = "Persistent session paused"
			if saved := current.SavedSession; saved != nil {
				m.input.Placeholder = "Saved · " + safeText(sessionMeta(saved.Harness, saved.Digest[:min(len(saved.Digest), 8)], saved.CWD))
			}
		} else if current.Running {
			status += " · Auto on"
		} else {
			status += " · Manual"
		}
	case core.Thread:
		if current.ArchivedAt != "" {
			status = "Archived"
		} else if current.Status == "permission" {
			status = "Approval needed · F2"
		} else if current.Status == "unloaded" {
			status += " · Unloaded"
		}
	}
	w := m.bodyWidth()
	subtitle := ""
	if terminal {
		status = "Terminal preview"
		subtitle = amber.Render(m.terminalHint(s, w))
	}
	status = short(status, w-10)
	name := strings.ReplaceAll(safeText(s.title), "\n", " ")
	header := lipgloss.NewStyle().Bold(true).Render(middle(name, w-2-ansi.StringWidth(status))) + "  " + muted.Render(status)
	if !terminal {
		subtitle = muted.Render(short(sessionMeta("Tariboy", s.kind, m.config.Context), w))
	}
	feed := m.feed.View()
	body := header + "\n" + subtitle + "\n" + feed
	input := m.composerView(th)
	if p := m.top(); p != nil && p.slash {
		body = m.withSuggestions(header, subtitle, feed, m.commandLines(p))
		input = mint.Bold(true).Render("› ") + "/" + shortTail(p.query, w-4) + "▏"
	} else if m.help {
		body = m.withSuggestions(header, subtitle, feed, m.helpView())
		input, _, _ = strings.Cut(input, "\n")
	}
	rule := m.liveStatus(s, w) + "\n" + m.composerRule(w)
	return body + "\n" + rule + "\n" + input + "\n" + muted.Render(strings.Repeat("─", w))
}

func (m *workspace) chatInfo() string {
	w := m.bodyWidth()
	s := m.current()
	if m.historyInfo != "" && m.historyInfo != loadingHistory {
		return muted.Render(short(m.historyInfo, w))
	}
	if a, ok := s.settings.(core.Agent); ok && m.iteration.Status != "running" {
		if reason := sessionHint(a); reason != "" {
			return amber.Render(short(reason, w))
		}
	}
	dir := project(s)
	if dir == "" {
		return amber.Render(short(s.meta, w))
	}
	if s.meta == "" {
		return muted.Render(shortTail(dir, w))
	}
	meta := short(s.meta, w-3-min(w/2, ansi.StringWidth(dir)))
	return amber.Render(meta) + " · " + mint.Render(shortTail(dir, w-3-ansi.StringWidth(meta)))
}

func shortTail(text string, width int) string {
	text = strings.ReplaceAll(safeText(text), "\n", " ")
	excess := ansi.StringWidth(text) - width
	if excess <= 0 {
		return text
	}
	tail := ansi.TruncateLeft(text, excess+1, "…")
	// A wide glyph spanning the cut stays in the suffix.
	if ansi.StringWidth(tail) > width {
		return ansi.TruncateLeft(text, excess+2, "…")
	}
	return tail
}

func (m *workspace) terminalHint(s sessionRow, w int) string {
	if m.onSide() {
		return "Tab for terminal actions"
	}
	if len(m.pending(s).requests) > 0 {
		return "F2 Review permissions"
	}
	keys := "F2 Enter Attach   Ctrl+]"
	if w >= len(keys)+7 {
		keys += " Detach"
	}
	if w >= len(keys)+21 {
		keys = "Keys go to Tariboy   " + keys
	}
	return keys
}

func (m *workspace) composerRule(w int) string {
	label := m.readingLine()
	if count := m.input.LineCount(); !m.help && m.top() == nil && (count > 1 || m.largeInput) {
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
	return muted.Render(label + strings.Repeat("─", w-ansi.StringWidth(label)))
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
	m.trackTools()
	m.eventLines = m.eventLines[:0]
	for i, events := range []timeline{m.history, m.events} {
		if prompt := m.conversations[m.selected].prompt; i == 1 && prompt != "" {
			appendText(eventLine(harnesskit.Event{Kind: "user", Text: prompt}, false, m.feed.Width()))
		}
		failed := 0
		for _, e := range events {
			m.eventLines = append(m.eventLines, line)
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
			width := m.feed.Width()
			if _, running := m.clock.tools[id]; running {
				width -= 10 // Reserve space for " · 59m 59s".
			}
			rendered := toolLine(e, expanded, width)
			if focused && id == selected.id {
				m.toolFocus = i + 1
				rendered = mint.Render("❯ ") + strings.TrimPrefix(rendered, "  ")
			}
			appendText(rendered)
			m.tools = append(m.tools, toolRow{id, start, line - start, e})
			m.toolHits[start] = i
		}
	}
	m.liveLines = append(m.eventLines[len(m.history):], line)
	if pending := m.sending[m.selected]; pending.client != "" && !pending.uncertain && !pending.held {
		appendText(eventLine(harnesskit.Event{Kind: "user", Text: pending.text}, false, m.feed.Width()))
	}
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
		return "\n• " + strings.ReplaceAll(chatMarkdown(text, width-2), "\n", "\n  ") + "\n"
	case "user":
		return "\n" + lipgloss.NewStyle().Background(lipgloss.Color("236")).Width(width).Render("› "+text) + "\n"
	case "notice":
		return muted.Render(text) + "\n"
	case "started":
		return ""
	case "done":
		switch status {
		case "end_turn":
			status = "completed"
		case "max_tokens":
			status = "reached the token limit"
		case "max_turn_requests":
			status = "reached the request limit"
		}
		return muted.Render(strings.TrimSpace("Turn "+cmp.Or(status, "finished")+" "+text)) + "\n"
	case "permission":
		return amber.Render("Permission requested · "+text) + "\n"
	case "tool", "result":
		return toolLine(e, expanded, width)
	case "error":
		return lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Render("■ "+status+" "+text) + "\n"
	default:
		return muted.Render(strings.TrimSpace(safeText(e.Kind)+"  "+status+"  "+text)) + "\n"
	}
}

func (p *page) actionLabel(i, start, w int) string {
	key := p.items[i].label
	label := cmp.Or(actionLabels[key], key)
	group := actionGroup(key)
	if p.all != nil || len(p.items) == 1 || i != start && actionGroup(p.items[i-1].label) == group {
		return label
	}
	gap := w - ansi.StringWidth(label) - len(group)
	if i == p.cursor && !p.side {
		gap -= 2
	}
	if gap < 1 {
		return label
	}
	return label + strings.Repeat(" ", gap) + group
}

func (m *workspace) menuLayout(p *page) (int, int) {
	if p.actions {
		return max(1, m.height-8), 1
	}
	return max(1, (m.height-6)/2), 2
}

func (m *workspace) pageHeading(p *page) string {
	w := m.bodyWidth()
	title := p.title
	if p.form == nil && !p.confirm && p.text == nil && p.all == nil {
		for i := len(m.pages) - 2; i >= 0; i-- {
			if parent := m.pages[i]; parent.form != nil {
				if ansi.StringWidth(parent.title+" · "+title) <= w-2 {
					title = parent.title + " · " + title
				}
				break
			}
		}
	}
	if p.loading {
		title = m.pulse() + " " + title
	}
	if p.all != nil {
		title = "/ " + p.query + "▏  ·  " + title
	}
	if count, _ := m.menuLayout(p); p.text == nil && len(p.items) > count {
		pos := fmt.Sprintf(" %d/%d", p.cursor+1, len(p.items))
		title = short(title, w-2-len(pos)) + pos
	}
	if !p.side {
		title = "❯ " + title
	}
	return mint.Render(short(title, w)) + "\n\n"
}

func (m *workspace) pageView(p *page) string {
	w := m.bodyWidth()
	head := m.pageHeading(p)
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
			label = p.actionLabel(i, start, w)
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

	}
	return b.String()
}

func (m *workspace) pageOffset(p *page) int {
	if m.selected.id == "" || p.text != nil && len(p.items) == 0 {
		return 0
	}
	for _, parent := range m.pages {
		if parent.form != nil {
			return 0
		}
	}
	_, step := m.menuLayout(p)
	height := 2 + max(1, step*len(p.items))
	if p.text != nil {
		height = 3 + p.text.Height() + len(p.items)
	}
	if p.actions {
		height += 2
	}
	return max(0, m.height-3-height)
}

func (m *workspace) contextAbove(body string, n int) string {
	history := strings.Split(strings.TrimSpace(m.feed.View()), "\n")
	history = history[max(0, len(history)-n+1):]
	return strings.Repeat("\n", n-len(history)-1) + strings.Join(history, "\n") + strings.Repeat("\n", min(1, len(history))) + muted.Render(strings.Repeat("─", m.bodyWidth())) + "\n" + body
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
