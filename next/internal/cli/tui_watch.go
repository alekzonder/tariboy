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
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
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
		if after, ok := m.current().settings.(core.Thread); ok && (after.RequestID != before.RequestID || after.ArchivedAt != before.ArchivedAt) {
			m.renderFeed()
		}
		if m.selected.kind == "agent" {
			return tea.Batch(x.next, m.observeAgent(m.current().latest))
		}
	}
	return x.next
}

// SDK results and display models share the wire schema, including timestamps and nested events.
func displayResult[T any](value any, err error) (T, error) {
	var result T
	if err != nil {
		return result, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(data, &result)
	return result, err
}

// Never block the shared socket reader. Recover from the last applied position on overflow.
func enqueue[T any](updates chan<- any, fail context.CancelCauseFunc) func(T) {
	return func(value T) {
		select {
		case updates <- value:
		default:
			fail(net.ErrClosed)
		}
	}
}

// Only repeat read subscriptions. User commands never pass through this loop.
func observe(ctx context.Context, c config.Config, send func(any), run func(api.CoreClient) error) {
	delay := 500 * time.Millisecond
	var conn *sdk.Connection
	var err error
	for ctx.Err() == nil {
		if conn == nil {
			conn, err = remote.Connection(ctx, c)
			if err == nil {
				err = remote.CheckIdentity(ctx, c, conn)
			}
		} else {
			err = remote.Reconnect(ctx, c, conn)
		}
		if err == nil {
			err = run(api.NewClient(conn).Core)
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

func watchLists(ctx context.Context, c config.Config, send func(any)) {
	observe(ctx, c, send, func(cl api.CoreClient) error {
		ctx, fail := context.WithCancelCause(sdk.WithWebSocket(ctx))
		defer fail(nil)
		updates := make(chan any, 16)
		scope := "all"
		params := api.CoreThreadListParams{Scope: &scope}
		push := enqueue[api.CoreThreadListResult](updates, fail)
		stopThreads, err := cl.Thread.WatchList(ctx, params, push, fail)
		if errors.Is(err, sdk.ErrIncompatible) {
			params.Scope = nil
			stopThreads, err = cl.Thread.WatchList(ctx, params, push, fail)
		}
		if err != nil {
			return err
		}
		defer stopThreads()
		stopAgents, err := cl.Agent.WatchActivity(ctx, api.CoreAgentActivityParams{}, enqueue[api.CoreAgentActivityResult](updates, fail), fail)
		if err != nil {
			return err
		}
		defer stopAgents()
		var threads, agents []sessionRow
		var first api.CoreThreadListResult
		for {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case data := <-updates:
				switch page := data.(type) {
				case api.CoreThreadListResult:
					first = page
					threads, err = threadRows(ctx, cl.Thread, first, params)
				case api.CoreAgentActivityResult:
					agents, err = activityRows(ctx, cl.Agent, page)
					// The activity revision changes even when only older pages changed.
					if err == nil && len(threads) > len(first) {
						threads, err = threadRows(ctx, cl.Thread, first, params)
					}
				}
				if err != nil {
					return err
				}
				if threads != nil && agents != nil {
					send(slices.Concat(threads, agents))
				}
			}
		}
	})
}

func threadRows(ctx context.Context, cl api.CoreThreadClient, result api.CoreThreadListResult, params api.CoreThreadListParams) ([]sessionRow, error) {
	rows := make([]sessionRow, 0, len(result))
	seen := map[string]bool{}
	for len(result) > 0 {
		page, err := displayResult[[]core.Thread](result, nil)
		if err != nil {
			return nil, err
		}
		for _, t := range page {
			if t.ID == "" || seen[t.ID] {
				return nil, errors.New("invalid thread cursor")
			}
			seen[t.ID] = true
			rows = append(rows, threadRow(t))
		}
		params.Before = &page[len(page)-1].ID
		result, err = cl.List(ctx, params)
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func activityRows(ctx context.Context, cl api.CoreAgentClient, result api.CoreAgentActivityResult) ([]sessionRow, error) {
	rows := []sessionRow{}
	after := ""
	for {
		page, err := displayResult[core.AgentActivityPage](result, nil)
		if err != nil {
			return nil, err
		}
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
		result, err = cl.Activity(ctx, api.CoreAgentActivityParams{After: &after})
		if err != nil {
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
		observe(ctx, c, send, func(cl api.CoreClient) error {
			if it.Status != "running" {
				send(readAgent(ctx, cl.Iteration, it))
				return nil
			}
			return watchOutput(ctx, cl.Iteration, it, send)
		})
	})
}

func watchOutput(ctx context.Context, cl api.CoreIterationClient, it core.Iteration, send func(any)) error {
	return watchSnapshots(ctx, it.ID, cl.WatchOutput, api.CoreIterationOutputParams{Id: it.ID}, func(out core.IterationOutput) bool {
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

func watchSnapshots[P, R any](ctx context.Context, id string, watch func(context.Context, P, func(R), func(error)) (func() error, error), params P, consume func(core.IterationOutput) bool) error {
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	updates := make(chan any, 16)
	stop, err := watch(ctx, params, enqueue[R](updates, fail), fail)
	if err != nil {
		return err
	}
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case data := <-updates:
			out, err := displayResult[core.IterationOutput](data, nil)
			if err != nil {
				return err
			}
			if out.ID != id {
				return errors.New("invalid output watch")
			}
			if !consume(out) {
				return nil
			}
		}
	}
}
