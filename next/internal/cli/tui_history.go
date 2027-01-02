package cli

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

const loadingHistory = "Loading history…"

type threadSnapshot struct {
	thread         core.Thread
	batch          core.ThreadBatch
	history        []harnesskit.Event
	info           string
	older          historyCursor
	cached, replay bool
}

func (v threadView) get(ctx context.Context) (core.Thread, error) {
	return displayResult[core.Thread](v.client.Get(sdk.WithWebSocket(ctx), api.CoreThreadGetParams{Id: v.id}))
}

func (v threadView) history(ctx context.Context, runID string) ([]harnesskit.Event, error) {
	return displayResult[[]harnesskit.Event](v.client.History(sdk.WithWebSocket(ctx), api.CoreThreadHistoryParams{Id: v.id, RunId: &runID}))
}

type historyCursor struct {
	ctx    context.Context
	client api.CoreThreadClient
	params api.CoreThreadHistoryPageParams
}

func (c historyCursor) read() (timeline, *string, error) {
	page, err := c.client.HistoryPage(sdk.WithWebSocket(c.ctx), c.params)
	events, err := displayResult[timeline](page.Events, err)
	return events, page.Next, err
}

func (m *workspace) loadOlder() tea.Cmd {
	c, epoch := m.older, m.epoch
	if c.params.Cursor == nil || m.loadingOlder || m.feed.YOffset() > 3 || c.ctx == nil || c.ctx.Err() != nil {
		return nil
	}
	m.loadingOlder = true
	return func() tea.Msg {
		events, next, err := c.read()
		return apply(func() tea.Cmd {
			if epoch != m.epoch || m.older.params.Cursor != c.params.Cursor || c.ctx.Err() != nil {
				return nil
			}
			m.loadingOlder = false
			if err != nil {
				if e, ok := errors.AsType[*rpckit.Error](err); ok && e.Code == -32602 {
					m.older.params.Cursor = nil
					m.historyAt = time.Time{}
					m.historyInfo = "History changed · F5 reload"
				} else {
					m.historyInfo = "Scroll up to retry history · " + execution(options{}, err).Error()
				}
				return nil
			}
			m.historyInfo = ""
			m.older.params.Cursor = next
			offset := m.feed.YOffset()
			following := m.feed.AtBottom()
			lines := m.feed.TotalLineCount()
			history := make(timeline, 0, len(events)+len(m.history))
			history.appendEvents(events)
			history.appendEvents(m.history)
			m.history = history
			m.renderFeed()
			if following && offset == 0 {
				m.feed.PageUp()
			} else if !following {
				m.feed.SetYOffset(offset + m.feed.TotalLineCount() - lines)
			}
			return nil
		})
	}
}

// Keep draining the watch while the native session loads. A quiet watch may
// replay its first batch later, after the reader has already scrolled back.
func (v *threadView) initialHistory(ctx context.Context, cursor *core.ThreadCursor, updates <-chan any) (*threadSnapshot, bool, error) {
	reader := *v
	start := core.ThreadBatch{RunID: cursor.RunID, Seq: cursor.After}
	var s threadSnapshot
	var err error
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		s, err = reader.snapshot(ctx, start)
	}()
	var received, gap bool
	var finished core.ThreadBatch
	for {
		select {
		case <-ctx.Done():
			return nil, false, context.Cause(ctx)
		case <-ready:
			if err != nil {
				return nil, false, err
			}
			v.deferred = reader.deferred
			if !received {
				v.notify(s)
				s.history = nil
				s.cached, s.replay = true, true
				return &s, updates == nil, nil
			}
			b := core.ThreadBatch{RunID: cursor.RunID, Seq: cursor.After, Gap: gap}
			if turnFinished(finished, v.deferred) || gap || s.thread.RunID != b.RunID {
				if finished.RunID == b.RunID {
					b.Events = finished.Events
				}
				s, err = v.snapshot(ctx, b)
				if err != nil {
					return nil, false, err
				}
			}
			b.Events = nil
			s.batch = b
			v.notify(s)
			return nil, updates == nil, nil
		case data, ok := <-updates:
			if end, closed := data.(sdk.StreamEnd); closed || !ok {
				if end.Error != nil {
					return nil, true, streamError(end.Error)
				}
				updates = nil
				continue
			}
			b, decodeErr := displayBatch(data.(threadBatch))
			if decodeErr != nil {
				return nil, false, decodeErr
			}
			received, gap = true, gap || b.Gap
			if slices.ContainsFunc(b.Events, func(e harnesskit.Event) bool { return e.Kind == "done" || e.Kind == "error" }) {
				finished = b
			}
			v.notify(b)
			cursor.RunID, cursor.After = b.RunID, b.Seq
		}
	}
}

// ACP session/load is exclusive, including the handoff from startup to a turn.
func (v *threadView) deferHistory(s *threadSnapshot) {
	v.deferred = &s.thread
	if v.historyAt.IsZero() && s.thread.SessionID != "" {
		s.info = "Earlier messages will load when this turn finishes."
	}
}

func (v *threadView) snapshot(ctx context.Context, b core.ThreadBatch) (threadSnapshot, error) {
	t, err := v.get(ctx)
	if err != nil {
		return threadSnapshot{}, err
	}
	s := threadSnapshot{thread: t, batch: b}
	s.older = historyCursor{ctx: ctx, client: v.client, params: api.CoreThreadHistoryPageParams{Id: v.id, RunId: &t.RunID}}
	v.deferred = nil
	exclusive := harnesskit.Rules(t.Harness).ExclusiveHistory && t.RunID != ""
	finished := exclusive && turnFinished(b, &t)
	if finished {
		s.thread.RequestID = ""
	}
	switch {
	case t.Agent != "" && t.Status == "starting",
		exclusive && !finished && (t.RequestID != "" || t.Status == "starting"):
		v.deferHistory(&s)
	case !b.Gap && !v.historyAt.IsZero() && t.UpdatedAt.Equal(v.historyAt) && t.RequestID == "":
		s.cached = true
	case t.SessionID == "" && slices.Contains([]string{"new", "starting", "failed"}, t.Status):
	case !t.CanReadHistory():
		s.info = "Native history unavailable · F5 retry"
	default:
		s.history, s.older.params.Cursor, err = s.older.read()
		if errors.Is(err, sdk.ErrIncompatible) {
			s.history, err = v.history(ctx, t.RunID)
		}
		if errors.Is(err, net.ErrClosed) || errors.Is(err, context.DeadlineExceeded) {
			return threadSnapshot{}, err
		}
		if err != nil {
			s.history = nil
			err = execution(options{}, err)
			if f, ok := err.(*failure); ok && f.diagnostic == "thread.busy" && exclusive && !finished {
				v.deferHistory(&s)
			} else {
				s.info = "History · " + err.Error() + " · F5 retry"
			}
		}
	}
	return s, nil
}

func (m *workspace) restoreHistory(s threadSnapshot) {
	t, b := s.thread, s.batch
	if saved := m.conversations[m.selected]; saved.prompt != "" && t.IterationID != saved.iterationID && (len(s.history) > 0 || t.RunID == "") {
		saved.prompt = ""
		m.conversations[m.selected] = saved
	}
	m.historyInfo = s.info
	if !s.replay {
		if s.cached {
			s.older.params.Cursor = m.older.params.Cursor
		}
		m.older, m.loadingOlder = s.older, false
	}
	if len(s.history) > 0 && t.RequestID == "" && s.info == "" {
		m.historyAt = t.UpdatedAt
	}
	if strings.HasPrefix(m.notice, loadingHistory) {
		m.notice = ""
		if m.input.Value() != "" && s.info == "" {
			m.notice = "History loaded · Press Enter to send"
		}
	}
	// The list watch owns live state. This read predates the history RPC.
	m.cursorRPC.RunID, m.cursorRPC.After = b.RunID, b.Seq
	m.replayTurn = ""
	m.appendLive(b.Events)
	if len(s.history) == 0 && !s.cached {
		return
	}
	if !s.cached {
		m.history = nil
		m.history.appendEvents(s.history)
	}
	m.replayTurn = t.RequestID
	if harnesskit.Rules(t.Harness).LinkInputs {
		m.history.linkInputs(m.events)
	}
	// The shim replay may extend further back than the newest native page.
	if m.older.params.Cursor != nil {
		for i, e := range m.events {
			if m.history.match(e) >= 0 {
				m.events = m.events[i:]
				break
			}
		}
	}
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

// ACP omits turn IDs from history. Match each input to its neighbor
// in either direction, including turns cancelled before the first reply.
func (history timeline) linkInputs(live timeline) {
	used := map[string]bool{}
	turns := map[string]string{}
	missing := 0
	for _, e := range live {
		if e.ItemID == "" {
			if e.Kind == "user" && e.ClientRequestID != "" {
				missing++
			}
			continue
		}
		if e.Kind == "user" {
			used[e.ItemID] = true
		} else {
			turns[e.ItemID] = e.RequestID
		}
	}
	for pass, scan := range []func(timeline) iter.Seq2[int, harnesskit.Event]{slices.Backward[timeline], slices.All[timeline]} {
		inputs := map[string][]harnesskit.Event{}
		// If no turn received a reply, anchor the equal input sequences at session start.
		start := ""
		if pass == 1 && missing == len(history) && len(turns) == 0 && len(used) == 0 {
			start = "session-start"
		}
		adjacent := start
		for _, e := range scan(history) {
			if e.Kind == "user" && adjacent != "" && e.ItemID != "" {
				// A steer can precede both replies in the live stream.
				if pass == 0 && turns[adjacent] != "" {
					adjacent = turns[adjacent]
				}
				inputs[adjacent] = append(inputs[adjacent], e)
			}
			adjacent = e.ItemID
		}
		adjacent = start
		for i, e := range scan(live) {
			if e.ItemID != "" {
				adjacent = e.ItemID
			} else if e.Kind == "user" {
				options := inputs[adjacent]
				if pass == 0 && len(turns) > 0 && len(inputs[e.RequestID]) > 0 {
					options = inputs[e.RequestID]
				}
				adjacent = matchInput(e, options, used)
				if adjacent != "" {
					live[i].ItemID = adjacent
					used[adjacent] = true
				}
			}
		}
	}
}

func matchInput(e harnesskit.Event, options []harnesskit.Event, used map[string]bool) string {
	if e.ClientRequestID == "" {
		return ""
	}
	for _, native := range options {
		if !used[native.ItemID] && e.Text == native.Text && e.SessionID == native.SessionID {
			return native.ItemID
		}
	}
	return ""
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
		if live.Kind == "user" && live.ClientRequestID != "" && h.RequestID == "" && h.ItemID != "" {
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
	switch key {
	case "ctrl+home", "pgup", "shift+up":
		return m.loadOlder()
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
	if sent := m.sending[m.selected]; sent.client != "" && slices.ContainsFunc(events, func(e harnesskit.Event) bool {
		return e.Kind == "user" && e.ClientRequestID == sent.client
	}) {
		delete(m.sending, m.selected)
		if sent.uncertain {
			m.notice = ""
			if !sent.held && m.input.Value() == sent.text {
				m.input.Reset()
				m.sizeEditor()
			}
		}
	}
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
		if th, ok := m.current().settings.(core.Thread); ok && th.Status == "starting" {
			return "Starting session…"
		}
		if m.archived() {
			return "No messages"
		}
		return "Send your first message"
	}
	return "Waiting for messages"
}
