package cli

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

var actionLabels = map[string]string{
	"thread history":      "View history",
	"thread get":          "Thread details",
	"thread cancel":       "Cancel current turn",
	"thread unload":       "Unload session",
	"thread remove":       "Remove thread",
	"iteration start":     "Start one iteration",
	"iteration cancel":    "Cancel iteration",
	"iteration history":   "Iteration history",
	"iteration logs":      "View logs",
	"iteration get":       "Iteration details",
	"iteration status":    "Process status",
	"iteration attach":    "Attach terminal",
	"iteration screen":    "Terminal preview",
	"iteration send-keys": "Send terminal keys",
	"iteration resize":    "Resize terminal",
	"iteration send":      "Send instructions",
	"agent get":           "Agent details",
	"agent start":         "Enable automatic runs",
	"agent stop":          "Stop agent and automatic runs",
	"agent remove":        "Remove agent",
	"agent session reset": "Reset session",
	"agent assign":        "Assign image",
	"mail send":           "Send mail",
	"daemon usage":        "Model usage",
	"transcript":          "Proxy transcript",
}

func (m *workspace) actions() tea.Cmd {
	s := m.current()
	if s.id == "" {
		return m.sections()
	}
	if t, ok := s.settings.(core.Thread); ok && len(t.Permissions) == 1 {
		return m.review(t, t.Permissions[0])
	}
	return m.actionMenu(s)
}

func (m *workspace) actionMenu(s sessionRow) tea.Cmd {
	var items, more []choice
	var remove string
	switch a := s.settings.(type) {
	case core.Thread:
		for _, r := range a.Permissions {
			items = append(items, choice{"Review · " + r.Text, m.requestDetail(r), func() tea.Cmd { return m.review(a, r) }})
		}
		if a.Status == "generating" || a.Status == "permission" {
			items = append(items, m.action("thread cancel", s.id))
		}
		if a.CanReadHistory() {
			items = append(items, m.action("thread history", s.id))
		}
		items = append(items, m.action("thread get", s.id))
		if a.Status == "ready" && a.Resume == harnesskit.Supported {
			more = append(more, m.action("thread unload", s.id))
		}
		more = append(more, m.command("transcript", map[string]string{"thread": s.id}), m.command("daemon usage", map[string]string{"thread": s.id}))
		if a.Status == "ready" || a.Status == "new" || a.Status == "unloaded" || a.Status == "lost" || a.Status == "interrupted" {
			remove = "thread remove"
		}
	case core.Agent:
		it := m.iteration
		idle := it.Status != "running" && it.Status != "loading" && it.Status != "unavailable"
		if idle && !a.ResetRequired {
			items = append(items, m.action("iteration start", s.id))
		}
		if a.Running {
			items = append(items, m.action("agent stop", s.id))
		} else if !a.ResetRequired {
			items = append(items, m.action("agent start", s.id))
		}
		items = append(items, choice{"Iterations", "Select a run", func() tea.Cmd { return m.records("Iterations", "iteration list", map[string]string{"name": s.id}) }})
		if it.ID != "" {
			items = append(items, m.iterationActions(it)...)
			more = append(more, m.command("transcript", map[string]string{"agent": s.id, "iteration": it.ID}))
		}
		items = append(items, m.action("agent get", s.id))
		more = append(more, m.command("mail send", map[string]string{"to": "agent:" + s.id}), m.command("daemon usage", map[string]string{"agent": s.id}))
		if idle {
			more = append(more, m.action("agent assign", s.id))
			if a.SessionPolicy == "persistent" {
				more = append(more, m.action("agent session reset", s.id))
			}
			remove = "agent remove"
		}
	default:
		m.notice = "Waiting for session status"
		return nil
	}
	items = append(items, choice{"Edit settings", "F6", m.settings})
	if remove != "" {
		more = append(more, m.action(remove, s.id))
	}
	if len(more) > 0 {
		items = append(items, choice{"More actions →", "Management and diagnostics", func() tea.Cmd { m.menu(s.title+" · More", more); m.top().actions = true; return nil }})
	}
	m.menu(s.title+" · Actions", items)
	m.top().extra = more
	m.top().actions = true
	return nil
}

func (m *workspace) action(key, id string) choice {
	field := "id"
	if strings.HasPrefix(key, "agent ") || key == "iteration start" {
		field = "name"
	}
	item := m.command(key, map[string]string{field: id})
	switch key {
	case "thread get", "thread history", "agent get", "iteration get", "iteration history", "iteration logs", "iteration status", "iteration screen":
		args := formArgs(m.commands[key].Definition, nil, map[string]string{field: id})
		item.run = func() tea.Cmd {
			run := m.runner(key, args, machineResult(key))
			return m.loadPage(key, func() apply {
				data, err := run()
				return func() tea.Cmd {
					if err != nil {
						return m.showText(key+" · error", err.Error())
					}
					return m.result(key, data)
				}
			})
		}
	}
	return item
}

func (m *workspace) iterationActions(it core.Iteration) []choice {
	var items []choice
	add := func(keys ...string) {
		for _, key := range keys {
			items = append(items, m.action(key, it.ID))
		}
	}
	if it.Status == "running" && it.Reason != "canceled" {
		add("iteration cancel", "iteration status")
		if it.ExecutionMode == "tmux" {
			add("iteration attach", "iteration screen", "iteration send-keys", "iteration resize")
		}
		if it.ExecutionMode == "tmux" || it.ExecutionMode == "session" && it.Harness != "claude" {
			add("iteration send")
		}
	}
	if it.ExecutionMode == "session" {
		add("iteration history")
	}
	add("iteration logs", "iteration get")
	return items
}

func (m *workspace) requestDetail(r harnesskit.Event) string {
	if r.ItemID != "" {
		for _, events := range []timeline{m.events, m.history} {
			for _, e := range slices.Backward(events) {
				if (e.Kind == "tool" || e.Kind == "result") && r.ItemID == e.ItemID && r.RequestID == e.RequestID && r.SessionID == e.SessionID {
					return cmp.Or(e.Command, e.Call, e.Detail, e.Text)
				}
			}
		}
	}
	return cmp.Or(r.Command, r.Call, r.Detail, "Tool details unavailable")
}

func (m *workspace) review(t core.Thread, r harnesskit.Event) tea.Cmd {
	m.showText("Permission · "+r.Text, "Thread directory · "+t.CWD+"\n\n"+m.requestDetail(r))
	p := m.top()
	p.items = []choice{{"Back", "Keep pending", m.back}}
	answers := slices.Clone(r.Choices)
	if i := slices.Index(answers, "deny"); i > 0 {
		answers[0], answers[i] = answers[i], answers[0]
	}
	for _, answer := range answers {
		p.items = append(p.items, choice{answer, "", func() tea.Cmd { return m.answer(t.ID, r.PermissionID, answer) }})
	}
	if len(t.Permissions) == 1 {
		p.items = append(p.items, choice{"Other actions", "", func() tea.Cmd { m.back(); return m.actionMenu(m.current()) }})
	}
	p.text.SetHeight(m.reviewHeight(p))
	return nil
}

func (m *workspace) reviewHeight(p *page) int {
	height := max(1, m.height-7-len(p.items))
	if len(p.items) > 0 {
		height = min(height, max(1, p.text.TotalLineCount()))
	}
	return height
}

func (m *workspace) answer(id, permission, answer string) tea.Cmd {
	if m.busy {
		return nil
	}
	t, ok := m.current().settings.(core.Thread)
	if !ok || t.ID != id || !slices.ContainsFunc(t.Permissions, func(r harnesskit.Event) bool {
		return r.PermissionID == permission && slices.Contains(r.Choices, answer)
	}) {
		m.back()
		m.notice = "Request no longer pending"
		return nil
	}
	const key = "thread respond"
	args := formArgs(m.commands[key].Definition, nil, map[string]string{"id": id, "permission": permission, "choice": answer})
	run := m.runner(key, args, false)
	m.busy = true
	m.back()
	for m.top() != nil && m.top().actions {
		m.back()
	}
	if m.top() == nil {
		m.focus(false)
	} else if m.onSide() {
		m.switchPane()
	}
	m.notice = "Sending decision…"
	return func() tea.Msg {
		_, err := run()
		return apply(func() tea.Cmd {
			m.busy = false
			if err != nil {
				m.notice = "Permission · " + id + " · " + err.Error()
				return nil
			}
			m.notice = "Permission · " + answer
			if m.selected.id == id && m.selected.kind == "thread" {
				for i, e := range m.events {
					if e.Kind == "permission" && e.PermissionID == permission {
						m.events[i] = harnesskit.Event{Kind: "notice", Text: m.notice}
					}
				}
				m.renderFeed()
			}
			return nil
		})
	}
}
