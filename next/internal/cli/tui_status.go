package cli

import (
	"context"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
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
	if a.ResetRequired {
		return "Reset"
	}
	switch it.Status {
	case "running":
		if it.Reason == "canceled" {
			return "Stopping"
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

// Running enables automatic launches. Only the newest iteration records current work.
func readActivity(ctx context.Context, cl *rpckit.HTTPClient, rows []sessionRow) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range rows {
		row := &rows[i]
		a, ok := row.settings.(core.Agent)
		if !ok {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			var list []core.Iteration
			if err := cl.Call(ctx, "core.iteration.list", map[string]string{"name": a.Name}, &list); err != nil {
				row.latest.Status = "unavailable"
				row.status = "Unknown"
				return
			}
			if len(list) > 0 {
				row.latest = list[0]
			}
			row.status = agentActivity(a, row.latest)
		})
	}
	wg.Wait()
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
		if old.status == "Working" || old.status == "Done" || finished {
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

func (m *workspace) sessionLabel(s sessionRow, i, width int) string {
	state := m.activity(s)
	label := s.title
	focused := m.onSide() && i == m.cursor
	if focused {
		label = "❯ " + label
	}
	title := short(label, width-len(state)-1)
	gap := strings.Repeat(" ", max(1, width-lipgloss.Width(title)-len(state)))
	if focused {
		return highlight.Width(width).Render(title + gap + state)
	}
	if s.target == m.selected {
		title = mint.Render(title)
	}
	style := muted
	switch state {
	case "Working", "Starting", "Stopping", "Sending":
		style = violet.Bold(true)
	case "Done":
		style = mint.Bold(true)
	case "Idle":
	default:
		style = amber.Bold(true)
	}
	return title + gap + style.Render(state)
}
