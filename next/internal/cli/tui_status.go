package cli

import (
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

func threadActivity(t core.Thread) string {
	switch t.Status {
	case "running", "completed", "failed", "canceled", "timeout":
		return agentActivity(core.Agent{}, core.Iteration{Status: t.Status, Reason: t.Reason, ExecutionMode: t.ExecutionMode})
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
	if m.sending[s.target].uncertain {
		return "Delivery unknown"
	}
	if m.sending[s.target].held {
		return "Not sent"
	}
	if !m.sending[s.target].at.IsZero() {
		return "Sending"
	}
	if s.kind == "agent" && len(m.pending(s).requests) > 0 {
		return "Approve"
	}
	return s.status
}

func sessionMeta(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

type titlePeer struct {
	title, id string
}

// Compare titles as they appear at the narrowest label width, reserving
// room for the marker, a space and the longest status.
func similarTitles(rows []sessionRow, width int) []titlePeer {
	peers := make([]titlePeer, len(rows))
	seen := map[string]int{}
	for i, s := range rows {
		key := short(s.title, width-11)
		if j, ok := seen[key]; ok {
			peers[i].title, peers[j].title = rows[j].title, s.title
		}
		seen[key] = i
	}
	// Extend matching ID prefixes only when the usual six characters collide.
	for n := 6; ; n++ {
		clear(seen)
		collision := false
		for i, s := range rows {
			if peers[i].title != s.title || s.kind != "thread" {
				continue
			}
			id := shortID(s.id, n)
			if j, ok := seen[id]; ok && n < max(len(s.id), len(rows[j].id)) {
				collision = true
			}
			seen[id] = i
			peers[i].id = id
		}
		if !collision {
			return peers
		}
	}

}

func (m *workspace) sessionTitle(s sessionRow, width int, matchTitle titlePeer) string {
	label := strings.ReplaceAll(safeText(s.title), "\n", " ")
	peer := matchTitle.title
	if matchTitle.id != "" {
		id := safeText(matchTitle.id)
		if width < ansi.StringWidth(id)+2 {
			return middle(id, width)
		}
		return short(label, width-1-ansi.StringWidth(id)) + " " + id
	}
	start := 0
	if m.filter != "" {
		match := strings.ToLower(m.filter)
		if !strings.Contains(strings.ToLower(label), match) && strings.Contains(strings.ToLower(s.id), match) {
			label = safeText(s.id)
		}
		before, _, _ := strings.Cut(strings.ToLower(label), match)
		start = ansi.StringWidth(before)
	} else if peer == "" {
		// Keep trailing issue numbers and generated thread IDs visible.
		if strings.HasSuffix(label, " · "+shortID(s.id, 6)) || strings.ContainsAny(label, "0123456789") {
			return middle(label, width)
		}
		return ansi.Truncate(label, width, "…")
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

func middle(label string, width int) string {
	if ansi.StringWidth(label) <= width {
		return label
	}
	tail := max(2, width/3)
	return ansi.Truncate(label, width-tail, "…") + ansi.TruncateLeft(label, ansi.StringWidth(label)-tail, "")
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
