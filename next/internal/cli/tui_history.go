package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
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
	case t.SessionID == "" || t.History != harnesskit.Supported:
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
	for i, row := range m.sessions {
		if row.target == m.selected {
			m.sessions[i] = threadRow(t)
		}
	}
	m.cursorRPC.RunID, m.cursorRPC.After = b.RunID, b.Seq
	m.events.add(b.Events)
	if len(s.history) == 0 {
		return
	}
	// Native history contains prior turns. Keep only the current unfinished
	// request from the watch replay, including outstanding approval events.
	var live timeline
	if t.RequestID != "" {
		for _, e := range m.events {
			if e.RequestID == t.RequestID {
				live.appendEvents([]harnesskit.Event{e})
			}
		}
	}
	m.history = nil
	m.history.appendEvents(s.history)
	if len(live) > 0 {
		ids := map[string]bool{}
		for _, e := range live {
			if e.ItemID != "" {
				ids[e.ItemID] = true
			}
		}
		m.history = slices.DeleteFunc(m.history, func(e harnesskit.Event) bool { return ids[e.ItemID] && e.Kind != "user" })
	}
	m.events = live
	clear(m.toggled)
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
	m.events.add(events)
	if !m.feed.AtBottom() {
		for _, e := range m.events[min(before, len(m.events)):] {
			switch e.Kind {
			case "user", "message", "delta":
				m.unread++
			}
		}
	}
}

func (m *workspace) emptyFeed() string {
	if m.historyInfo != "" {
		return m.historyInfo
	}
	if m.selected.kind == "thread" {
		return "Send your first message"
	}
	return "Waiting for messages"
}
