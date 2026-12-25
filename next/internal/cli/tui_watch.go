package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (m *workspace) refresh() tea.Cmd {
	if m.stopLists != nil {
		m.stopLists()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.stopLists = cancel
	m.listEpoch++
	c := m.config
	return stream(ctx, m.listEpoch, true, func(send func(any)) { watchLists(ctx, c, send) })
}

func (m *workspace) receiveLists(x listUpdate) tea.Cmd {
	if x.epoch != m.listEpoch {
		return nil
	}
	defer m.refreshPageDetails()
	m.clock.lists = time.Time{}
	switch v := x.data.(type) {
	case error:
		m.disconnectThreadChoices()
		defer m.pointAt(m.focusedRow())
		for i := range m.sessions {
			m.sessions[i].status = "Unknown"
			m.sessions[i].latest.Status = "unavailable"
		}
		if m.selected.kind == "agent" {
			m.observeAgent(m.current().latest)
		}
		m.notice = "Sessions disconnected · retrying · " + execution(options{}, v).Error()
	case []sessionRow:
		m.disconnected = false
		if strings.HasPrefix(m.notice, "Sessions disconnected") {
			m.notice = ""
		}
		before, _ := m.current().settings.(core.Thread)
		m.replaceRows(v)
		if after, ok := m.current().settings.(core.Thread); ok && after.RequestID != before.RequestID {
			m.renderFeed()
		}
		if m.selected.kind == "agent" {
			return tea.Batch(x.next, m.observeAgent(m.current().latest))
		}
	}
	return x.next
}

// Only repeat read subscriptions. User commands never pass through this loop.
func observe(ctx context.Context, c config.Config, send func(any), run func(*rpckit.Peer) error) {
	delay := 500 * time.Millisecond
	for ctx.Err() == nil {
		cl, err := remote.Client(c)
		if err == nil {
			var peer *rpckit.Peer
			peer, err = rpckit.Dial(ctx, "ws"+strings.TrimPrefix(cl.URL, "http"), cl.Client, cl.Header, nil)
			if err == nil {
				err = run(peer)
				peer.Close()
			}
			cl.Client.CloseIdleConnections()
		}
		if err == nil || ctx.Err() != nil {
			return
		}
		send(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(5*time.Second, 2*delay)
		}
	}
}

type watchResult struct {
	ID     string
	Result json.RawMessage
}

func watchLists(ctx context.Context, c config.Config, send func(any)) {
	observe(ctx, c, send, func(p *rpckit.Peer) error {
		updates, stop, err := p.Subscribe("daemon.changed")
		if err != nil {
			return err
		}
		defer stop()
		for _, method := range []string{"core.thread.list", "core.agent.activity"} {
			if err := remote.Subscribe(ctx, p, method, method, struct{}{}); err != nil {
				return err
			}
		}
		var threads, agents []sessionRow
		var first []core.Thread
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-p.Done():
				return net.ErrClosed
			case raw := <-updates:
				var msg watchResult
				if err := json.Unmarshal(raw, &msg); err != nil {
					return err
				}
				switch msg.ID {
				case "core.thread.list":
					first = nil
					err = json.Unmarshal(msg.Result, &first)
					if err != nil {
						return err
					}
				case "core.agent.activity":
					agents, err = activityRows(ctx, p, msg.Result)
					if err != nil {
						return err
					}
				default:
					continue
				}
				// The activity revision changes even when only older pages changed.
				if msg.ID == "core.thread.list" || len(threads) > len(first) {
					threads, err = threadRows(ctx, p, first)
					if err != nil {
						return err
					}
				}
				if threads != nil && agents != nil {
					send(slices.Concat(threads, agents))
				}
			}
		}
	})
}

func threadRows(ctx context.Context, peer *rpckit.Peer, page []core.Thread) ([]sessionRow, error) {
	rows := make([]sessionRow, 0, len(page))
	seen := map[string]bool{}
	for len(page) > 0 {
		for _, t := range page {
			if t.ID == "" || seen[t.ID] {
				return nil, errors.New("invalid thread cursor")
			}
			seen[t.ID] = true
			rows = append(rows, threadRow(t))
		}
		before := page[len(page)-1].ID
		page = nil
		if err := peer.Call(ctx, "core.thread.list", core.ThreadFilter{Before: before}, &page); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func activityRows(ctx context.Context, peer *rpckit.Peer, raw json.RawMessage) ([]sessionRow, error) {
	var page core.AgentActivityPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	rows := []sessionRow{}
	after := ""
	for {
		for _, item := range page.Items {
			a := item.Agent
			a.SetDefaults()
			row := sessionRow{target: target{"agent", a.Name}, title: a.Name, meta: sessionMeta(a.Harness, a.ExecutionMode, a.SessionPolicy, a.Model, a.Image), settings: a}
			if item.Latest != nil {
				row.latest = *item.Latest
				if row.latest.Status == "running" {
					row.meta = "Next · " + row.meta
				}
			}
			row.status = agentActivity(a, row.latest)
			rows = append(rows, row)
		}
		if page.Next == "" {
			return rows, nil
		}
		if page.Next <= after {
			return nil, errors.New("invalid agent cursor")
		}
		after = page.Next
		page = core.AgentActivityPage{}
		if err := peer.Call(ctx, "core.agent.activity", core.AgentListParams{After: after}, &page); err != nil {
			return nil, err
		}
	}
}

func (m *workspace) observeAgent(it core.Iteration) tea.Cmd {
	if m.iteration.ID == it.ID && m.iteration.Status == it.Status && m.iteration.Reason == it.Reason {
		return nil
	}
	if m.stop != nil {
		m.stop()
	}
	m.epoch++
	m.iterationPermissions = nil
	if it.Status == "unavailable" {
		m.iteration = it
		m.historyInfo = "Iteration status unavailable"
		return nil
	}
	if it.ID != m.iteration.ID {
		m.events, m.journal = nil, ""
		m.renderFeed()
	}
	m.iteration = it
	m.historyInfo = ""
	if it.ID == "" {
		m.journal = "No iterations yet. Enter instructions to start one."
		m.events = nil
		m.renderFeed()
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.stop = cancel
	m.clock.history = time.Now()
	m.historyInfo = loadingHistory
	c := m.config
	return stream(ctx, m.epoch, false, func(send func(any)) {
		observe(ctx, c, send, func(p *rpckit.Peer) error {
			if it.Status != "running" {
				send(readAgent(ctx, p, it))
				return nil
			}
			return watchOutput(ctx, p, it, send)
		})
	})
}

func watchOutput(ctx context.Context, p *rpckit.Peer, it core.Iteration, send func(any)) error {
	return watchSnapshots(ctx, p, "core.iteration.output", it.ID, func(out core.IterationOutput) bool {
		if out.Status != "running" {
			return false
		}
		a := agentView{it: it, text: iterationHeader(it), permissions: out.Permissions}
		a.it.CWD = out.CWD
		if out.Gap {
			a.text += "Earlier output omitted\n"
		}
		a.events.add(out.Events)
		if it.ExecutionMode == "tmux" {
			out.Text = strings.TrimRight(out.Text, "\n")
		}
		a.text += out.Text
		send(a)
		return true
	})
}

func watchSnapshots(ctx context.Context, p *rpckit.Peer, method, id string, consume func(core.IterationOutput) bool) error {
	updates, stop, err := p.Subscribe("daemon.changed")
	if err != nil {
		return err
	}
	defer stop()
	if err := remote.Subscribe(ctx, p, "output", method, core.ThreadID{ID: id}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.Done():
			return net.ErrClosed
		case data := <-updates:
			var msg struct {
				ID     string
				Result core.IterationOutput
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			out := msg.Result
			if msg.ID != "output" || out.ID != id {
				return errors.New("invalid output watch")
			}
			if !consume(out) {
				return nil
			}
		}
	}
}
