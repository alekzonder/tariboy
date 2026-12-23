package cli

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

func threadActivity(t core.Thread) string {
	switch t.Status {
	case "permission":
		return "Approve"
	case "starting":
		return "Starting"
	case "generating":
		return "Working"
	case "cancelling":
		return "Stopping"
	case "lost":
		return "Lost"
	case "interrupted":
		return "Stopped"
	case "ready", "unloaded", "new":
		switch t.Reason {
		case "failed", "rejected", "refusal":
			return "Failed"
		case "interrupted", "cancelled":
			return "Stopped"
		case "uncertain":
			return "Unknown"
		}
		return "Idle"
	}
	return "Unknown"
}

func agentActivity(a core.Agent, it core.Iteration) string {
	if it.Status != "running" && a.SessionConflict() != "" {
		return "Paused"
	}
	if a.ResetRequired {
		return "Reset"
	}
	switch it.Status {
	case "running":
		if it.Reason == "canceled" {
			return "Stopping"
		}
		if it.ExecutionMode == "tmux" {
			return "Terminal"
		}
		return "Working"
	case "failed":
		return "Failed"
	case "lost":
		return "Lost"
	case "timeout":
		return "Timeout"
	case "canceled":
		return "Stopped"
	case "", "completed":
		return "Idle"
	}
	return "Unknown"
}

func (m *workspace) markCompletions(rows []sessionRow) {
	prior := map[target]sessionRow{}
	for _, s := range m.sessions {
		prior[s.target] = s
	}
	for i, s := range rows {
		old, known := prior[s.target]
		if !known || s.target == m.selected || s.status != "Idle" {
			continue
		}
		finished := s.latest.Status == "completed" && s.latest.ID != old.latest.ID && old.status != "Unknown"
		if old.status == "Working" || old.status == "Terminal" || old.status == "Done" || finished {
			rows[i].status = "Done"
		}
	}
}

func (m *workspace) activity(s sessionRow) string {
	if s.target == m.sending && m.sending.id != "" {
		return "Sending"
	}
	return s.status
}

func sessionMeta(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// Compare titles as they appear at the narrowest label width, reserving
// room for the marker, a space and the longest status.
func similarTitles(rows []sessionRow, width int) []string {
	peers := make([]string, len(rows))
	seen := map[string]int{}
	for i, s := range rows {
		key := middle(s.title, width-11)
		if j, ok := seen[key]; ok {
			peers[i], peers[j] = rows[j].title, s.title
		}
		seen[key] = i
	}
	return peers
}

func (m *workspace) sessionTitle(s sessionRow, width int, peer string) string {
	label := strings.ReplaceAll(safeText(s.title), "\n", " ")
	start := 0
	if m.filter != "" {
		match := strings.ToLower(m.filter)
		if !strings.Contains(strings.ToLower(label), match) {
			label = safeText(s.id)
		}
		before, _, _ := strings.Cut(strings.ToLower(label), match)
		start = ansi.StringWidth(before)
	} else if peer == "" {
		return middle(label, width)
	} else if peer == s.title {
		id := ansi.Truncate(safeText(s.id), 6, "")
		if width < ansi.StringWidth(id)+2 {
			return id
		}
		return short(label, width-1-ansi.StringWidth(id)) + " " + id
	} else {
		// Center the window on the first differing character.
		for i, r := range s.title {
			if i >= len(peer) || !strings.HasPrefix(peer[i:], string(r)) {
				start = ansi.StringWidth(s.title[:i])
				break
			}
		}
	}
	left := min(ansi.StringWidth(label)-width+1, start-max(0, (width-2-ansi.StringWidth(m.filter))/2))
	if left > 0 {
		label = ansi.TruncateLeft(label, left, "…")
	}
	return ansi.Truncate(label, width, "…")
}

func (m *workspace) sessionLabel(s sessionRow, i, width int, peer string) string {
	state := m.activity(s)
	focused := m.onSide() && i == m.cursor
	marker := ""
	if focused {
		marker = "❯ "
	} else if s.target == m.selected {
		marker = "• "
	}
	title := marker + m.sessionTitle(s, width-len(state)-1-ansi.StringWidth(marker), peer)
	gap := strings.Repeat(" ", max(1, width-lipgloss.Width(title)-len(state)))
	if focused {
		return highlight.Width(width).Render(title + gap + state)
	}
	if s.target == m.selected {
		title = mint.Render(title)
	}
	style := muted
	switch state {
	case "Working", "Terminal", "Starting", "Stopping", "Sending":
		style = violet.Bold(true)
	case "Done":
		style = mint.Bold(true)
	case "Idle":
	default:
		style = amber.Bold(true)
	}
	return title + gap + style.Render(state)
}

func middle(label string, width int) string {
	if ansi.StringWidth(label) <= width {
		return label
	}
	tail := max(2, width/3)
	return ansi.Truncate(label, width-tail, "…") + ansi.TruncateLeft(label, ansi.StringWidth(label)-tail, "")
}

func (m *workspace) sessionSummary(s sessionRow) string {
	var dir string
	switch current := s.settings.(type) {
	case core.Agent:
		dir = current.CWD
	case core.Thread:
		dir = current.CWD
	}
	return short(sessionMeta(s.title, m.activity(s), dir), m.width-2)
}

func sessionHint(a core.Agent) string {
	if a.ResetRequired {
		return "Review history · F2 Reset session"
	}
	if field := a.SessionConflict(); field != "" {
		return "F6 Restore " + field + " · F2 Reset session"
	}
	return ""
}
