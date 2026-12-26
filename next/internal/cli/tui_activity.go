package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

type activityTick time.Time

type activityClock struct {
	pending                bool
	frame                  int
	lists, history, action time.Time
	work                   map[target]workStart
	tools                  map[toolID]time.Time
}
type workStart struct {
	id string
	at time.Time
}

func (m *workspace) tick() tea.Cmd {
	if m.clock.pending {
		return nil
	}
	busy := !m.sending[m.selected].at.IsZero() || len(m.clock.tools) > 0 || m.busy || !m.clock.lists.IsZero() || m.historyInfo == loadingHistory
	if p := m.top(); p != nil && p.loading {
		busy = true
	}
	if !busy {
		for _, s := range m.sessions {
			if (m.sideWidth() > 0 || s.target == m.selected) && bucket(s.status) == 2 {
				busy = true
				break
			}
		}
	}
	if !busy {
		return nil
	}
	m.clock.pending = true
	return tea.Tick(135*time.Millisecond, func(t time.Time) tea.Msg { return activityTick(t) })
}

func (m *workspace) trackWork(rows []sessionRow) {
	active := make(map[target]workStart)
	for _, s := range rows {
		if bucket(s.status) != 2 {
			continue
		}
		id := s.latest.ID
		if th, ok := s.settings.(core.Thread); ok {
			id = th.RunID + "/" + th.RequestID
		}
		start := m.clock.work[s.target]
		if start.at.IsZero() || start.id != id {
			start = workStart{id, s.latest.StartedAt}
			if start.at.IsZero() {
				start.at = time.Now()
			}
		}
		active[s.target] = start
	}
	m.clock.work = active
}

func (m *workspace) pulse() string {
	if m.clock.frame/4%2 == 1 {
		return "◦"
	}
	return "•"
}

func (m *workspace) progress(label string, since time.Time, interrupt bool) string {
	elapsed := 0
	if !since.IsZero() {
		elapsed = max(0, int(time.Since(since).Seconds()))
	}
	hint := ""
	if interrupt {
		hint = " • esc to interrupt"
	}
	text := muted.Render(label)
	if os.Getenv("NO_COLOR") == "" && os.Getenv("COLORTERM") == "truecolor" {
		r := []rune(label)
		i := m.clock.frame % (len(r) + 4)
		if i < len(r) {
			end := min(len(r), i+2)
			text = muted.Render(string(r[:i])) + lipgloss.NewStyle().Bold(true).Render(string(r[i:end])) + muted.Render(string(r[end:]))
		}
	}
	return m.pulse() + " " + text + muted.Render(fmt.Sprintf(" (%ds%s)", elapsed, hint))
}

func (m *workspace) liveStatus(s sessionRow, width int) string {
	if view := m.pending(s); len(view.requests) > 0 {
		r := view.requests[0]
		var labels []string
		for _, o := range permissionOptions(r) {
			labels = append(labels, o.Label)
		}
		return amber.Render(short("! F2 Review · "+m.requestDetail(r)+" · "+view.cwd+" · "+strings.Join(labels, " / "), width))
	}
	if m.sending[s.target].uncertain {
		warning := "Delivery unknown"
		if m.input.Value() != "" {
			warning += " · Draft kept"
		}
		return amber.Render(short(warning+" · Check history before resending", width))
	}
	if m.sending[s.target].held {
		return amber.Render(short("Not sent · F2 Swap drafts · Both messages kept", width))
	}
	var line string
	switch {
	case !m.sending[s.target].at.IsZero():
		line = m.progress("Sending", m.sending[s.target].at, false)
	case bucket(s.status) == 2 && s.status != "Terminal":
		key, _ := m.stopAction()
		line = m.progress(s.status, m.clock.work[s.target].at, key != "" && m.input.Value() == "" && !m.help && m.top() == nil && !m.onSide() && m.toolFocus == 0)
	case m.historyInfo == loadingHistory:
		line = m.progress("Loading history", m.clock.history, false)
	}
	return ansi.Truncate(line, width, "…")
}

// Only live events after the last turn boundary can be running.
func (m *workspace) trackTools() {
	previous := m.clock.tools
	m.clock.tools = nil
	m.feed.StyleLineFunc = nil
	if m.selected.kind == "agent" && m.iteration.Status != "running" {
		return
	}
	thread, isThread := m.current().settings.(core.Thread)
	for i := len(m.events) - 1; i >= 0; i-- {
		e := m.events[i]
		switch e.Kind {
		case "done", "error", "exited", "started":
			return
		}
		if !toolRunning(e) || e.ItemID == "" || e.DurationMS != nil {
			continue
		}
		if isThread && (thread.RequestID == "" || e.RequestID != thread.RequestID) {
			continue
		}
		if m.clock.tools == nil {
			m.clock.tools = make(map[toolID]time.Time)
			m.feed.StyleLineFunc = m.toolTimer
		}
		id := toolID{session: e.SessionID, turn: e.RequestID, item: e.ItemID}
		start := previous[id]
		if start.IsZero() {
			start = time.Now()
		}
		m.clock.tools[id] = start
	}
}

// Decorate visible headers without reflowing the conversation on each tick.
func (m *workspace) toolTimer(line int) lipgloss.Style {
	i, ok := m.toolHits[line]
	if !ok {
		return lipgloss.Style{}
	}
	start, ok := m.clock.tools[m.tools[i].id]
	if !ok {
		return lipgloss.Style{}
	}
	return lipgloss.NewStyle().Transform(func(s string) string {
		return strings.TrimRight(s, " ") + " · " + toolDuration(time.Since(start).Milliseconds())
	})
}
