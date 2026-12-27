package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

var actionLabels = map[string]string{
	"thread history":      "View history",
	"thread get":          "Thread details",
	"thread cancel":       "Cancel current run",
	"thread fork":         "Fork session",
	"thread start":        "Start process",
	"thread logs":         "View logs",
	"thread attach":       "Attach terminal",
	"thread screen":       "Terminal preview",
	"thread resize":       "Resize terminal",
	"thread send-keys":    "Send terminal keys",
	"thread archive":      "Archive thread",
	"thread restore":      "Restore thread",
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
	"operation inspect":   "View status",
	"operation logs":      "View logs",
}

type permissionReview struct {
	target
	cwd      string
	requests []harnesskit.Event
}

func (m *workspace) pending(s sessionRow) permissionReview {
	if th, ok := s.settings.(core.Thread); ok {
		return permissionReview{s.target, th.CWD, th.Permissions}
	}
	it := m.iteration
	if s.kind == "agent" && s.target == m.selected && it.Status == "running" && it.Reason != "canceled" && it.ExecutionMode == "session" {
		return permissionReview{target{"iteration", it.ID}, it.CWD, m.iterationPermissions}
	}
	return permissionReview{}
}

func (m *workspace) actions() tea.Cmd {
	s := m.current()
	if s.id == "" {
		return m.sections()
	}
	if view := m.pending(s); len(view.requests) == 1 && !m.sending[s.target].uncertain {
		return m.review(view, view.requests[0])
	}
	return m.actionMenu(s)
}

func actionGroup(key string) string {
	switch key {
	case "thread attach", "thread screen", "thread send-keys", "thread resize",
		"iteration attach", "iteration screen", "iteration send-keys", "iteration resize":
		return "Terminal"
	case "thread history", "thread logs", "thread get", "agent get", "iteration history",
		"iteration logs", "iteration get", "iteration status", "Open agent", "Open thread",
		"Open current thread", "Iterations", "transcript", "daemon usage":
		return "View"
	}
	return "Manage"
}

func (m *workspace) actionRun() (string, string) {
	if th, ok := m.current().settings.(core.Thread); ok && th.Reason != "canceled" {
		return th.RunID, th.RequestID
	}
	if m.selected.kind == "agent" && m.iteration.Status == "running" && m.iteration.Reason != "canceled" {
		return m.iteration.ID, ""
	}
	return "", ""
}

func (m *workspace) expireActions(p *page, reload apply) {
	// Keep Enter harmless even when a filtered result was selected as the run ended.
	start := slices.Index(m.pages, p)
	for _, menu := range m.pages[start:] {
		if !menu.actions {
			break
		}
		menu.refreshDetails, menu.all, menu.extra = nil, nil, nil
		menu.cursor = 0
		menu.items = []choice{{"Run changed", "Enter to reload actions", func() tea.Cmd {
			m.pages = m.pages[:start]
			return reload()
		}}}
	}
}

func (m *workspace) actionMenu(s sessionRow) tea.Cmd {
	var items, more []choice
	var remove string
	var refresh func()
	view := m.pending(s)
	for _, r := range view.requests {
		items = append(items, choice{run: func() tea.Cmd { return m.review(view, r) }})
	}
	if len(view.requests) > 0 {
		refresh = func() {
			for i, r := range view.requests {
				detail := m.requestDetail(r)
				items[i].label = fmt.Sprintf("%d/%d · %s · %s", i+1, len(view.requests), cmp.Or(r.Category, r.Text), detail)
				items[i].detail = detail
			}
		}
		refresh()
	}
	switch a := s.settings.(type) {
	case core.Thread:
		var actions []choice
		actions, more, remove = m.threadActions(a)
		items = append(items, actions...)
	case core.Agent:
		var actions []choice
		actions, more, remove = m.agentActions(s, a)
		items = append(items, actions...)
	default:
		m.notice = "Waiting for session status"
		return nil
	}
	if pending := m.sending[s.target]; pending.uncertain {
		items = append(items, choice{"Dismiss delivery warning", "Keep draft · does not resend", func() tea.Cmd {
			if m.sending[s.target] == pending {
				if pending.held {
					m.sending[s.target] = pendingInput{text: pending.text, held: true}
				} else {
					delete(m.sending, s.target)
				}
			}
			return m.back()
		}})
	} else if pending.held {
		items = append(items, choice{"Swap drafts", "Edit the earlier message · does not resend", func() tea.Cmd {
			if m.selected == s.target && m.sending[s.target] == pending {
				delete(m.sending, s.target)
				if draft := m.input.Value(); draft != "" {
					m.sending[s.target] = pendingInput{text: draft, held: true}
				}
				m.input.SetValue(pending.text)
				delete(m.draftTargets, s.target)
				m.sizeEditor()
			}
			return m.back()
		}})
	}
	if th, ok := s.settings.(core.Thread); !ok || th.Agent == "" && th.ArchivedAt == "" {
		items = append(items, choice{"Edit settings", "F6", m.settings})
	}
	if remove != "" {
		more = append(more, m.action(remove, s.id))
	}
	if len(more) > 0 {
		items = append(items, choice{"More actions →", "Management and diagnostics", func() tea.Cmd { m.menu(s.title+" · More", more); m.top().actions = true; return nil }})
	}
	groups := []string{"Terminal", "View", "Manage"}
	slices.SortStableFunc(items[len(view.requests):], func(a, b choice) int {
		return slices.Index(groups, actionGroup(a.label)) - slices.Index(groups, actionGroup(b.label))
	})
	m.menu(s.title+" · Actions", items)
	p := m.top()
	run, request := m.actionRun()
	p.refreshDetails = func() {
		if id, req := m.actionRun(); id != run || req != request {
			m.expireActions(p, m.actions)
		} else if refresh != nil {
			refresh()
		}
	}
	p.extra = more
	p.actions = true
	return nil
}

func canFork(t core.Thread) bool {
	return t.Harness == "codex" && t.SessionID != "" && t.Status != "lost" && (t.RunID == "" || t.Agent == "" && t.Status == "ready")
}

func archiveAction(t core.Thread) string {
	if t.ArchivedAt != "" {
		return "thread restore"
	}
	if t.RunID == "" || t.Agent == "" && !processThread(t) && t.Status == "ready" && t.RequestID == "" && len(t.Permissions) == 0 {
		return "thread archive"
	}
	return ""
}

func (m *workspace) threadActions(t core.Thread) (items, more []choice, remove string) {
	active := t.RunID != "" && t.Reason != "canceled"
	if active && (t.Agent != "" || processThread(t) || t.RequestID != "") {
		items = append(items, m.action("thread cancel", t.ID))
	}
	if active && t.ExecutionMode == "tmux" {
		for _, key := range []string{"thread attach", "thread screen", "thread send-keys", "thread resize"} {
			items = append(items, m.action(key, t.ID))
		}
	}
	if key := archiveAction(t); key != "" {
		items = append(items, m.action(key, t.ID))
	}
	if t.ArchivedAt == "" && t.Agent == "" && processThread(t) && t.RunID == "" {
		items = append(items, m.action("thread start", t.ID))
	}
	if t.CanReadHistory() {
		items = append(items, m.action("thread history", t.ID))
	}
	if canFork(t) {
		fork := m.action("thread fork", t.ID)
		if t.Agent != "" && m.threadAgent(t.Agent).SessionPolicy == "fresh" {
			fork.label = "Continue"
			fork.detail = "Fork this session into a new agent iteration"
		}
		items = append(items, fork)
	}
	items = append(items, m.action("thread logs", t.ID), m.action("thread get", t.ID))
	if t.Agent != "" {
		items = append(items, choice{"Open agent", t.Agent, func() tea.Cmd { return m.open(target{"agent", t.Agent}) }})
	} else {
		if t.Status == "ready" && t.Resume == harnesskit.Supported {
			more = append(more, m.action("thread unload", t.ID))
		}
		if t.RunID == "" || t.Status == "ready" {
			remove = "thread remove"
		}
	}
	more = append(more, m.inspectAction("transcript", map[string]string{"thread": t.ID}), m.inspectAction("daemon usage", map[string]string{"thread": t.ID}))
	return items, more, remove
}

func (m *workspace) action(key, id string) choice {
	field := "id"
	if strings.HasPrefix(key, "agent ") || key == "iteration start" {
		field = "name"
	}
	params := map[string]string{field: id}
	item := m.command(key, params)
	switch key {
	case "thread attach", "thread screen", "thread send-keys", "thread resize":
		observed, _ := m.current().settings.(core.Thread)
		params["run_id"] = observed.RunID
		if key == "thread screen" {
			return m.inspectAction(key, params)
		}
		if key == "thread attach" {
			item.run = func() tea.Cmd { return m.runAction(key, params) }
		}
	case "thread cancel":
		observed, _ := m.current().settings.(core.Thread)
		params["run_id"], params["request_id"] = observed.RunID, observed.RequestID
		item.run = func() tea.Cmd {
			current, ok := m.current().settings.(core.Thread)
			if !ok || current.ID != id || current.RunID == "" || current.RunID != observed.RunID || current.RequestID != observed.RequestID {
				m.notice = "Turn changed · refresh with F5"
				return nil
			}
			return m.runAction(key, params)
		}
	case "thread archive", "thread restore", "iteration cancel", "iteration attach", "thread unload", "agent start", "agent stop":
		item.run = func() tea.Cmd { return m.runAction(key, params) }
	case "thread get", "thread logs", "thread history", "agent get", "iteration get", "iteration history", "iteration logs", "iteration status", "iteration screen":
		return m.inspectAction(key, params)
	}
	return item
}

func (m *workspace) runAction(key string, params map[string]string) tea.Cmd {
	if m.busy {
		return nil
	}
	if key == "iteration attach" || key == "thread attach" {
		m.form(key, params)
		return m.submit(m.top())
	}
	args := formArgs(m.commands[key].Definition, nil, params)
	run := m.runner(key, args, false)
	m.busy = true
	m.notice = actionLabels[key] + "…"
	for m.top() != nil && m.top().actions {
		m.back()
	}
	sel := m.selected
	return func() tea.Msg {
		_, err := run()
		return apply(func() tea.Cmd {
			m.busy = false
			m.notice = actionLabels[key] + " · accepted"
			if err != nil {
				m.notice = cmp.Or(params["id"], sel.id) + " · " + err.Error()
			} else if key == "thread archive" || key == "thread restore" {
				return m.refresh()
			}
			return nil
		})
	}
}

func (m *workspace) iterationMenu(title string, it core.Iteration) tea.Cmd {
	live := func() bool {
		for _, row := range m.sessions {
			if row.kind == "agent" && row.id == it.Agent {
				return row.latest.ID == it.ID && row.latest.Status == "running" && row.latest.Reason != "canceled"
			}
		}
		return false
	}
	running := it.Status == "running" && it.Reason != "canceled" && live()
	items := m.iterationActions(it, running)
	items = append(items, m.inspectAction("transcript", map[string]string{"agent": it.Agent, "iteration": it.ID}))
	m.menu(title, items)
	p := m.top()
	p.actions = true
	if running {
		p.refreshDetails = func() {
			if !live() {
				m.expireActions(p, func() tea.Cmd { return m.iterationMenu(title, it) })
			}
		}
	}
	return nil
}

func (m *workspace) iterationActions(it core.Iteration, running bool) []choice {
	var items []choice
	add := func(keys ...string) {
		for _, key := range keys {
			items = append(items, m.action(key, it.ID))
		}
	}
	if running {
		if it.ExecutionMode == "tmux" {
			add("iteration attach", "iteration screen", "iteration send-keys", "iteration resize")
		}
		add("iteration status")
	}
	if it.ExecutionMode == "session" {
		add("iteration history")
	}
	if it.ThreadID != "" {
		items = append(items, choice{"Open thread", it.ThreadID, func() tea.Cmd { return m.open(target{"thread", it.ThreadID}) }})
	}
	add("iteration logs", "iteration get")
	if running {
		if it.ExecutionMode == "tmux" || it.ExecutionMode == "session" && it.Harness != "claude" {
			add("iteration send")
		}
		add("iteration cancel")
	}
	return items
}

func (m *workspace) requestDetail(r harnesskit.Event) string {
	const unavailable = "Tool details unavailable"
	if r.Category != "" || len(r.Options) > 0 {
		return cmp.Or(r.Detail, unavailable)
	}
	if r.ItemID != "" {
		for _, events := range []timeline{m.events, m.history} {
			for _, e := range slices.Backward(events) {
				if (e.Kind == "tool" || e.Kind == "result") && r.ItemID == e.ItemID && r.RequestID == e.RequestID && r.SessionID == e.SessionID {
					return cmp.Or(e.Command, e.Call, e.Detail, e.Text)
				}
			}
		}
	}
	return cmp.Or(r.Command, r.Call, r.Detail, unavailable)
}

func (m *workspace) review(t permissionReview, r harnesskit.Event) tea.Cmd {
	index := slices.IndexFunc(t.requests, func(e harnesskit.Event) bool { return e.PermissionID == r.PermissionID })
	m.showText(fmt.Sprintf("Permission · %s · %d/%d", cmp.Or(r.Category, r.Text), index+1, len(t.requests)), "")
	p := m.top()
	p.refreshDetails = func() {
		body := "Directory · " + t.cwd + "\nRequest · " + shortID(r.PermissionID, 8) + "\n" + m.requestDetail(r)
		p.text.SetContent(safeText(body))
		p.text.SetHeight(m.reviewHeight(p))
	}
	p.items = []choice{{"Back", "Keep pending", m.back}}
	answers := slices.Clone(permissionOptions(r))
	if i := slices.IndexFunc(answers, func(o harnesskit.PermissionOption) bool { return o.ID == "deny" }); i > 0 {
		answers[0], answers[i] = answers[i], answers[0]
	}
	for _, answer := range answers {
		p.items = append(p.items, choice{answer.Label, "", func() tea.Cmd { return m.answer(t.target, r.PermissionID, answer) }})
	}
	if len(t.requests) == 1 && len(m.pages) == 1 {
		p.items = append(p.items, choice{"Other actions", "", func() tea.Cmd { m.back(); return m.actionMenu(m.current()) }})
	}
	p.refreshDetails()
	return nil
}

func (m *workspace) reviewHeight(p *page) int {
	height := max(1, m.height-7-len(p.items))
	if len(p.items) > 0 {
		height = min(height, max(1, p.text.TotalLineCount()))
	}
	return height
}

func (m *workspace) answer(to target, permission string, answer harnesskit.PermissionOption) tea.Cmd {
	if m.busy {
		return nil
	}
	t := m.pending(m.current())
	if t.target != to || !slices.ContainsFunc(t.requests, func(r harnesskit.Event) bool {
		return r.PermissionID == permission && slices.Contains(permissionOptions(r), answer)
	}) {
		m.back()
		m.notice = "Request no longer pending"
		return nil
	}
	key := to.kind + " respond"
	args := formArgs(m.commands[key].Definition, nil, map[string]string{"id": to.id, "permission": permission, "choice": answer.ID})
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
				m.notice = "Decision failed · F2 to review · " + err.Error()
				return m.refresh()
			}
			m.notice = "Permission · " + answer.Label
			retire := func(e harnesskit.Event) bool {
				return e.PermissionID == permission || to.kind == "iteration" && answer.Decision == "cancel"
			}
			if to.kind == "iteration" {
				if m.iteration.ID == to.id {
					m.iterationPermissions = slices.DeleteFunc(slices.Clone(m.iterationPermissions), retire)
				}
			} else {
				for i, row := range m.sessions {
					if row.target == to {
						current := row.settings.(core.Thread)
						current.Permissions = slices.DeleteFunc(slices.Clone(current.Permissions), retire)
						m.sessions[i].settings = current
					}
				}
			}
			if m.pending(m.current()).target == to {
				for i, e := range m.events {
					if e.Kind == "permission" && e.PermissionID == permission {
						m.events[i] = harnesskit.Event{Kind: "notice", Text: m.notice + " · " + m.requestDetail(e)}
					}
				}
				m.renderFeed()
			}
			return m.refresh()
		})
	}
}

func (m *workspace) stopAction() (string, string) {
	if t, ok := m.current().settings.(core.Thread); ok && t.Status == "generating" && t.RunID != "" && t.RequestID != "" {
		return "thread cancel", t.ID
	}
	it := m.iteration
	if m.selected.kind == "agent" && it.Status == "running" && it.ID != "" && it.Reason != "canceled" && it.ExecutionMode != "tmux" {
		return "iteration cancel", it.ID
	}
	return "", ""
}

func (m *workspace) focusedAction(settings bool) tea.Cmd {
	show := m.actions
	if settings {
		show = m.settings
	}
	if !m.onSide() {
		return show()
	}
	rows := m.filtered()
	if m.cursor >= len(rows) {
		return m.sections()
	}
	t := rows[m.cursor].target
	if t == m.selected && !settings {
		if len(m.pending(m.current()).requests) == 1 {
			return m.actions()
		}
	}
	return m.leave(m.pages, func() tea.Cmd {
		if !slices.ContainsFunc(m.sessions, func(row sessionRow) bool { return row.target == t }) {
			m.notice = "Session no longer available"
			return nil
		}
		m.search = false
		var cmd tea.Cmd
		if t != m.selected {
			cmd = m.open(t)
		} else {
			m.pages = nil
			cmd = m.focus(false)
		}
		return tea.Batch(cmd, show())
	})
}

func (m *workspace) agentActions(s sessionRow, a core.Agent) (items, more []choice, remove string) {
	it := m.iteration
	idle := it.Status != "running" && it.Status != "loading" && it.Status != "unavailable"
	blocked := a.ResetRequired || a.SessionConflict() != ""
	if idle && !blocked {
		items = append(items, m.action("iteration start", s.id))
	}
	if it.ID != "" && it.Status == "running" {
		items = append(items, m.iterationActions(it, it.Reason != "canceled")...)
	}
	if a.CurrentThreadID != "" && a.CurrentThreadID != it.ThreadID {
		items = append(items, choice{"Open current thread", a.CurrentThreadID, func() tea.Cmd { return m.open(target{"thread", a.CurrentThreadID}) }})
	}
	if a.Running {
		items = append(items, m.action("agent stop", s.id))
	} else if !blocked {
		items = append(items, m.action("agent start", s.id))
	}
	items = append(items, choice{"Iterations", "Select a run", func() tea.Cmd { return m.records("Iterations", "iteration list", map[string]string{"name": s.id}) }})
	if it.ID != "" {
		if idle {
			items = append(items, m.iterationActions(it, false)...)
		}
		more = append(more, m.inspectAction("transcript", map[string]string{"agent": s.id, "iteration": it.ID}))
	}
	items = append(items, m.action("agent get", s.id))
	more = append(more, m.command("mail send", map[string]string{"to": "agent:" + s.id}), m.inspectAction("daemon usage", map[string]string{"agent": s.id}))
	more = append(more, m.action("agent assign", s.id))
	if idle {
		if a.SessionPolicy == "persistent" || a.SavedSession != nil || a.ResetRequired {
			more = append(more, m.action("agent session reset", s.id))
		}
		remove = "agent remove"
	}
	return items, more, remove
}

func (m *workspace) inspectAction(key string, params map[string]string) choice {
	detail := m.commands[key].Definition.Summary
	if key == "transcript" || key == "daemon usage" {
		detail = "Requires the daemon AI proxy · Ctrl+K for custom filters"
	}
	return choice{key, detail, func() tea.Cmd {
		run := m.runner(key, formArgs(m.commands[key].Definition, nil, params), machineResult(key))
		return m.loadPage(key, func() apply {
			data, err := run()
			return func() tea.Cmd {
				if err != nil {
					return m.showText(actionLabels[key], err.Error())
				}
				return m.result(key, data)
			}
		})
	}}
}
