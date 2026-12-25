package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const loadingHistory = "Loading history…"

type threadSnapshot struct {
	thread  core.Thread
	batch   core.ThreadBatch
	history []harnesskit.Event
	info    string
}

// Subscribe first so events arriving during a native read are queued by the peer.
func (v threadView) snapshot(ctx context.Context, peer *rpckit.Peer, b core.ThreadBatch) error {
	s := threadSnapshot{batch: b}
	if err := peer.Call(ctx, "core.thread.get", v.id, &s.thread); err != nil {
		return err
	}
	t := s.thread
	switch {
	case t.SessionID == "" && t.Status == "new":
	case !t.CanReadHistory():
		s.info = "Native history unavailable · F5 retry"
	default:
		params := map[string]string{"id": v.id.ID, "run_id": t.RunID}
		if err := peer.Call(ctx, "core.thread.history", params, &s.history); err != nil {
			s.info = "History · " + execution(options{}, err).Error() + " · F5 retry"
			s.history = nil
		}
	}
	v.notify(s)
	return nil
}

func (m *workspace) restoreHistory(s threadSnapshot) {
	t, b := s.thread, s.batch
	m.historyInfo = s.info
	if strings.HasPrefix(m.notice, loadingHistory) {
		m.notice = ""
	}
	// The list watch owns live state. This read predates the history RPC.
	m.cursorRPC.RunID, m.cursorRPC.After = b.RunID, b.Seq
	m.replayTurn = ""
	m.appendLive(b.Events)
	if len(s.history) == 0 {
		return
	}
	m.history = nil
	m.history.appendEvents(s.history)
	m.replayTurn = t.RequestID
	// A native read can lag the watch. Keep messages absent from the snapshot.
	m.events = slices.DeleteFunc(m.events, func(e harnesskit.Event) bool {
		switch e.Kind {
		case "done", "started", "permission", "plan":
			return e.RequestID == "" || e.RequestID != m.replayTurn
		}
		if m.replayTurn != "" && e.RequestID == m.replayTurn {
			m.preferLive(e)
			return false
		}
		return m.history.mergeLive(e)
	})
}

// Native history can omit the duration measured during a live call.
func (history timeline) mergeLive(e harnesskit.Event) bool {
	i := history.match(e)
	if i >= 0 && history[i].DurationMS == nil {
		history[i].DurationMS = e.DurationMS
	}
	return i >= 0
}

func (history timeline) match(live harnesskit.Event) int {
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		if h.SessionID != "" && live.SessionID != "" && h.SessionID != live.SessionID || h.RequestID != "" && live.RequestID != "" && h.RequestID != live.RequestID {
			continue
		}
		if live.ItemID != "" {
			if live.ItemID == h.ItemID && live.Kind != "permission" {
				return i
			}
			continue
		}
		// Claude text and local prompts have no stable item ID.
		if live.Text != "" && live.Text == h.Text && (live.Kind == h.Kind || live.Kind == "delta" && h.Kind == "message") {
			return i
		}
	}
	return -1
}

// The watch can queue the same item while the native read is in flight.
func (m *workspace) preferLive(e harnesskit.Event) {
	if i := m.history.match(e); i >= 0 {
		m.history = slices.Delete(m.history, i, i+1)
	}
}

func scrollHistory(v *viewport.Model, key string) bool {
	switch key {
	case "ctrl+home":
		v.GotoTop()
	case "ctrl+end":
		v.GotoBottom()
	case "pgup":
		v.PageUp()
	case "pgdown":
		v.PageDown()
	case "shift+up":
		v.ScrollUp(1)
	case "shift+down":
		v.ScrollDown(1)
	default:
		return false
	}
	return true
}

func (m *workspace) afterScroll(key string) tea.Cmd {
	if m.feed.AtBottom() {
		m.unread = 0
	}
	if key == "ctrl+end" && m.toolFocus > 0 {
		return m.leaveTool()
	}
	return nil
}

func (m *workspace) readingLine() string {
	if m.feed.AtBottom() {
		return ""
	}
	position := fmt.Sprintf("%.0f%%", m.feed.ScrollPercent()*100)
	if m.unread > 0 {
		return fmt.Sprintf("↓ %d new · Ctrl+End · %s", m.unread, position)
	}
	return position + " · Ctrl+End to follow"
}

func (m *workspace) appendLive(events []harnesskit.Event) {
	if m.feed.AtBottom() {
		m.unread = 0
	}
	before := len(m.events)
	m.events.appendEvents(events)
	if m.replayTurn != "" {
		for _, e := range m.events[max(0, before-1):] {
			if e.RequestID == m.replayTurn {
				m.preferLive(e)
			}
		}
		for _, e := range events {
			if e.Kind == "done" || e.Kind == "error" {
				m.replayTurn = ""
				break
			}
		}
	}
	if !m.feed.AtBottom() {
		for _, e := range m.events[before:] {
			switch e.Kind {
			case "user", "message", "delta":
				m.unread++
			}
		}
	}
	if removed := m.events.trim(); removed > 0 && len(m.liveLines) > 0 && !m.feed.AtBottom() {
		// The first surviving row is now preceded by one omission notice.
		top := m.liveLines[0]
		if offset := m.feed.YOffset(); offset > top {
			resume := m.liveLines[min(removed, len(m.liveLines)-1)]
			m.feed.SetYOffset(top + max(0, offset-resume+1))
		}
	}
}

func (m *workspace) emptyFeed() string {
	if m.historyInfo == loadingHistory {
		return ""
	}
	if m.historyInfo != "" {
		return m.historyInfo
	}
	if m.selected.kind == "thread" {
		return "Send your first message"
	}
	return "Waiting for messages"
}
