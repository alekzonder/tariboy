package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type conversation struct {
	events, history timeline
	cursor          core.ThreadCursor
	offset, unread  int
	reading         bool
}

type sessionRow struct {
	target
	title, status, meta string
	settings            any
	latest              core.Iteration
}

func threadRow(t core.Thread) sessionRow {
	title := cmp.Or(strings.TrimSpace(t.Title), t.NativeTitle)
	if title == "" {
		project := filepath.Base(t.CWD)
		if project == "." || project == "/" {
			project = cmp.Or(t.Harness, "Thread")
		}
		title = project + " · " + t.ID[:min(6, len(t.ID))]
	}
	return sessionRow{target: target{"thread", t.ID}, title: title, status: threadActivity(t), meta: strings.Join([]string{t.Harness, t.Model, t.Effort, t.CWD}, "  "), settings: t}
}

func readSessions(ctx context.Context, cl *rpckit.HTTPClient) ([]sessionRow, error) {
	var threads []core.Thread
	err := cl.Call(ctx, "core.thread.list", struct{}{}, &threads)
	if err != nil {
		return nil, err
	}
	var rows []sessionRow
	for _, t := range threads {
		rows = append(rows, threadRow(t))
	}
	after := ""
	for {
		var agents []core.Agent
		if err := cl.Call(ctx, "core.agent.list", map[string]string{"after": after}, &agents); err != nil {
			return nil, err
		}
		if len(agents) == 0 {
			readActivity(ctx, cl, rows)
			return rows, nil
		}
		for _, a := range agents {
			a.SetDefaults()
			rows = append(rows, sessionRow{target: target{"agent", a.Name}, title: a.Name, meta: strings.Join([]string{a.Harness, a.ExecutionMode, a.SessionPolicy, a.Model, a.Image}, "  "), settings: a})
		}
		last := agents[len(agents)-1].Name
		if last <= after {
			return nil, fmt.Errorf("invalid agent cursor")
		}
		after = last
	}
}

func (m *workspace) current() sessionRow {
	for _, s := range m.sessions {
		if s.target == m.selected {
			return s
		}
	}
	return sessionRow{target: m.selected, title: m.selected.id}
}

func (m *workspace) refresh() tea.Cmd {
	if m.refreshing {
		m.refreshAgain = true
		return nil
	}
	m.refreshing = true
	previous := agentView{m.iteration, m.events, m.journal}
	ctx, c, sel, epoch := m.ctx, m.config, m.selected, m.epoch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cl, err := remote.Client(c)
		var rows []sessionRow
		var agent agentView
		if err == nil {
			defer cl.Client.CloseIdleConnections()
			rows, err = readSessions(ctx, cl)
			if err == nil && sel.kind == "agent" {
				for _, row := range rows {
					if row.target == sel {
						agent = readAgent(ctx, cl, row.latest, previous)
						break
					}
				}
			}
		}
		return apply(func() tea.Cmd {
			m.refreshing = false
			if epoch != m.epoch || m.refreshAgain {
				m.refreshAgain = false
				return m.refresh()
			}
			if err != nil {
				for i := range m.sessions {
					m.sessions[i].status = "Unknown"
				}
				if sel.kind == "agent" {
					m.iteration.Status = "unavailable"
				}
				m.notice = execution(options{}, err).Error()
				return nil
			}
			m.replaceRows(rows)
			if sel.kind == "agent" && m.selected == sel {
				m.iteration, m.journal = agent.it, agent.text
				m.events = agent.events
				m.renderFeed()
			}
			return nil
		})
	}
}

func (m *workspace) replaceRows(rows []sessionRow) {
	m.markCompletions(rows)
	old := m.filtered()
	m.sessions = rows
	next := m.filtered()
	if m.cursor < len(old) {
		if i := slices.IndexFunc(next, func(r sessionRow) bool { return r.target == old[m.cursor].target }); i >= 0 {
			m.cursor = i
		}
	}
	m.cursor = min(m.cursor, len(next))
	if m.selected.id != "" && m.current().settings == nil {
		p := m.top()
		m.open(target{})
		if p != nil && (p.locked || p.text != nil) {
			m.pages = []*page{p}
		}
		m.notice = "Session no longer available"
	}
	for t := range m.drafts {
		if !slices.ContainsFunc(rows, func(row sessionRow) bool { return row.target == t }) {
			delete(m.drafts, t)
			if t.kind == "thread" {
				delete(m.conversations, t.id)
			}
		}
	}
}

type agentView struct {
	it     core.Iteration
	events timeline
	text   string
}

// Offline history can launch an exclusive ACP session. Read it once per selection.
func (v agentView) reusable(it core.Iteration) bool {
	return it.ID != "" && it.ID == v.it.ID && it.Status == v.it.Status && it.Status != "running" && it.ExecutionMode == "session"
}

func readAgent(ctx context.Context, cl *rpckit.HTTPClient, it core.Iteration, previous agentView) agentView {
	a := agentView{it: it}
	if it.Status == "unavailable" {
		a.text = "Iteration status unavailable · F5 to retry"
		return a
	}
	if it.ID == "" {
		a.text = "No iterations yet. Enter instructions to start one."
		return a
	}
	if previous.reusable(a.it) {
		return previous
	}
	params := core.ThreadID{ID: a.it.ID}
	a.text = fmt.Sprintf("Iteration %s   %s   %s   %s\n", a.it.ID, a.it.Trigger, a.it.Status, a.it.Reason)
	method := "core.iteration.logs"
	switch a.it.ExecutionMode {
	case "tmux":
		if a.it.Status == "running" {
			method = "core.iteration.screen"
		}
	case "session":
		var h core.IterationHistory
		if err := cl.Call(ctx, "core.iteration.history", params, &h); err == nil && len(h.Events) > 0 {
			a.text += "History scope · " + h.Scope + "\n"
			a.events.add(h.Events)
			return a
		}
		a.text += "Native history unavailable · showing journal\n"
	}
	var result string
	if err := cl.Call(ctx, method, params, &result); err != nil {
		result = execution(options{}, err).Error()
	}
	a.text += "\n" + result
	return a
}

func (m *workspace) open(t target) tea.Cmd {
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	if m.selected.id != "" {
		m.drafts[m.selected] = m.input.Value()
	}
	if m.selected.kind == "thread" {
		m.conversations[m.selected.id] = conversation{events: m.events, history: m.history, cursor: m.cursorRPC, offset: m.feed.YOffset(), unread: m.unread, reading: !m.feed.AtBottom()}
	}
	m.selected = t
	for i, s := range m.sessions {
		if s.target == t && s.status == "Done" {
			m.sessions[i].status = "Idle"
		}
	}
	m.input.SetValue(m.drafts[t])
	m.pages = nil
	m.epoch++
	m.events, m.history = nil, nil
	m.unread, m.historyInfo, m.replayTurn = 0, "", ""
	m.journal, m.notice = "", ""
	m.iteration = core.Iteration{}
	m.feed.SetContent("")
	m.expanded = false
	clear(m.toggled)
	clear(m.toolHits)
	focus := m.focus(t.id == "")
	if t.kind == "agent" {
		m.iteration.Status = "loading"
		return tea.Batch(focus, m.refresh())
	}
	if t.kind != "thread" {
		return focus
	}
	saved := m.conversations[t.id]
	m.events, m.cursorRPC = saved.events, saved.cursor
	m.history, m.unread = saved.history, saved.unread
	m.historyInfo = loadingHistory
	m.cursorRPC.ID = t.id
	m.renderFeed()
	if saved.reading {
		m.feed.SetYOffset(saved.offset)
	} else {
		m.feed.GotoBottom()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.stop = cancel
	return tea.Batch(focus, watchSession(ctx, m.config, m.cursorRPC, m.epoch))
}

type streamUpdate struct {
	epoch int
	data  any
	next  tea.Cmd
}

func watchSession(ctx context.Context, c config.Config, cursor core.ThreadCursor, epoch int) tea.Cmd {
	return func() tea.Msg {
		ch := make(chan any, 8)
		send := func(data any) {
			select {
			case ch <- data:
			case <-ctx.Done():
			}
		}
		go func() {
			defer close(ch)
			if err := observeThread(ctx, c, cursor, nil, io.Discard, false, send); err != nil && ctx.Err() == nil {
				send(err)
			}
		}()
		var next tea.Cmd
		next = func() tea.Msg {
			v, ok := <-ch
			if !ok {
				return nil
			}
			return streamUpdate{epoch, v, next}
		}
		return next()
	}
}

func (m *workspace) receive(x streamUpdate) tea.Cmd {
	if x.epoch != m.epoch {
		return nil
	}
	var cmd tea.Cmd
	switch data := x.data.(type) {
	case threadSnapshot:
		m.restoreHistory(data)
	case core.ThreadBatch:
		m.cursorRPC.RunID, m.cursorRPC.After = data.RunID, data.Seq
		m.appendLive(data.Events)
		for _, e := range data.Events {
			if e.PermissionID != "" || e.Kind == "done" || e.Kind == "error" {
				cmd = m.refresh()
				break
			}
		}
	case string:
		m.events.add([]harnesskit.Event{{Kind: "notice", Text: data}})
	case error:
		m.historyInfo = "Stream stopped · F5 retry · " + execution(options{}, data).Error()
	}
	m.renderFeed()
	return tea.Batch(cmd, x.next)
}

func (m *workspace) destination() (string, map[string]string) {
	if m.selected.kind == "thread" {
		return "thread send", map[string]string{"id": m.selected.id}
	}
	if m.selected.kind != "agent" || m.iteration.Status == "loading" || m.iteration.Status == "unavailable" {
		return "", nil
	}
	if m.iteration.Status == "running" {
		if m.iteration.Reason == "canceled" {
			return "", nil
		}
		if m.iteration.ExecutionMode == "session" && m.iteration.Harness != "claude" || m.iteration.ExecutionMode == "tmux" {
			return "iteration send", map[string]string{"id": m.iteration.ID}
		}
		return "", nil
	}
	return "iteration start", map[string]string{"name": m.selected.id}
}

func (m *workspace) send() tea.Cmd {
	key, p := m.destination()
	value := m.input.Value()
	if m.busy || strings.TrimSpace(value) == "" {
		return nil
	}
	if t, ok := m.current().settings.(core.Thread); ok && t.SessionID != "" && m.historyInfo == loadingHistory {
		m.notice = loadingHistory + " Press Enter again when ready"
		return nil
	}
	if key == "" {
		m.notice = "Input unavailable for this iteration"
		return nil
	}
	if key == "iteration start" {
		p["prompt"] = value
	} else {
		p["text"] = value
	}
	sel := m.selected
	m.busy = true
	m.sending = sel
	m.notice = "Sending…"
	if sel.kind == "thread" {
		m.events.add([]harnesskit.Event{{Kind: "user", Text: value}})
		m.renderFeed()
	}
	run := m.runner(key, formArgs(m.commands[key].Definition, nil, p), false)
	return func() tea.Msg {
		_, err := run()
		return apply(func() tea.Cmd {
			m.busy = false
			m.sending = target{}
			if err != nil {
				m.notice = sel.id + " · " + err.Error()
				if m.selected == sel && sel.kind == "thread" {
					m.events.add([]harnesskit.Event{{Kind: "error", Text: err.Error()}})
					m.renderFeed()
				}
			} else {
				m.notice = ""
				if m.selected == sel && m.input.Value() == value {
					m.input.Reset()
				}
				if m.drafts[sel] == value {
					delete(m.drafts, sel)
				}
			}
			return m.refresh()
		})
	}
}
