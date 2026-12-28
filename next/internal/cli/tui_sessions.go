package cli

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
	"github.com/charmbracelet/x/ansi"
)

type pendingInput struct {
	at              time.Time
	client, text    string
	uncertain, held bool
}

type conversation struct {
	events, history timeline
	historyAt       time.Time
	older           *string
	cursor          core.ThreadCursor
	position        readingPosition
	unread          int
	expanded        bool
	toggled         map[toolID]bool
	iterationID     string
	prompt          string
}

type sessionRow struct {
	target
	title, status, meta string
	owner               string
	threadCount         int
	settings            any
	latest              core.Iteration
}

func shortID(id string, n int) string {
	if _, value, ok := strings.Cut(id, "_"); ok {
		id = value
	}
	return id[:min(n, len(id))]
}

func threadRow(t core.Thread) sessionRow {
	title := cmp.Or(strings.TrimSpace(t.Title), t.NativeTitle)
	if title == "" {
		project := filepath.Base(t.CWD)
		if project == "." || project == "/" {
			project = cmp.Or(t.Harness, "Thread")
		}
		title = project + " · " + shortID(t.ID, 6)
	}
	if t.Agent != "" {
		title = cmp.Or(t.NativeTitle, t.Agent) + " · " + shortID(t.ID, 6)
	}
	return sessionRow{target: target{"thread", t.ID}, title: title, owner: t.Agent, status: threadActivity(t), meta: sessionMeta(t.Agent, t.ExecutionMode, t.Harness, t.Model, t.Effort), settings: t}
}

func (m *workspace) current() sessionRow {
	for _, s := range m.sessions {
		if s.target == m.selected {
			return s
		}
	}
	return sessionRow{target: m.selected, title: m.selected.id}
}

func (m *workspace) replaceRows(rows []sessionRow) {
	m.markCompletions(rows)
	m.trackWork(rows)
	for t := range m.sending {
		if !slices.ContainsFunc(rows, func(row sessionRow) bool { return row.target == t }) {
			delete(m.sending, t)
		}
	}
	focused := m.selected
	if m.onSide() || focused.id == "" {
		focused = m.focusedRow()
	}
	m.sessions = rows
	m.syncThreadState()
	if m.owner != "" && !slices.ContainsFunc(rows, func(s sessionRow) bool { return s.target == (target{"agent", m.owner}) }) {
		m.showThreads("")
	}
	next := m.filtered()
	if i := slices.IndexFunc(next, func(r sessionRow) bool { return r.target == focused }); i >= 0 {
		m.cursor = i
	}
	m.cursor = min(m.cursor, max(0, len(next)-1))
	if m.selected.id != "" && m.current().settings == nil {
		pages := m.pages
		for i, p := range pages {
			if p.actions || p.slash || p.refreshDetails != nil || p.form != nil && (p.form.initial["id"] == m.selected.id || p.form.initial["name"] == m.selected.id) {
				pages = pages[:i]
				break
			}
		}
		if p := m.top(); p != nil && (p.locked || p.text != nil && len(p.items) == 0) && len(pages) < len(m.pages) {
			pages = []*page{p}
		}
		m.open(target{})
		m.pages = pages
		m.notice = "Session no longer available"
	}
	for t := range m.drafts {
		if !slices.ContainsFunc(rows, func(row sessionRow) bool { return row.target == t }) {
			delete(m.drafts, t)
			delete(m.draftTargets, t)
			delete(m.conversations, t)
		}
	}
}

// The watch may report removal before or after the command returns.
func (m *workspace) removed(p *page) tea.Cmd {
	t := target{"thread", p.form.values["id"]}
	if p.form.key == "agent remove" {
		t = target{"agent", p.form.values["name"]}
	}
	m.pages = nil
	m.replaceRows(slices.DeleteFunc(slices.Clone(m.sessions), func(row sessionRow) bool { return row.target == t }))
	m.notice = t.kind + " removed · " + t.id
	return m.focus(true)
}

type agentView struct {
	it          core.Iteration
	events      timeline
	permissions []harnesskit.Event
	text        string
}

func iterationHeader(it core.Iteration) string {
	reason := it.Reason
	if reason == it.Status {
		reason = ""
	}
	return strings.TrimSpace(it.Trigger+" · "+it.Status+" "+reason) + "\n"
}

func readAgent(ctx context.Context, cl api.CoreIterationClient, it core.Iteration) agentView {
	a := agentView{it: it, text: iterationHeader(it)}
	ctx = sdk.WithWebSocket(ctx)
	if it.ExecutionMode == "session" {
		h, err := displayResult[core.IterationHistory](cl.History(ctx, api.CoreIterationHistoryParams{Id: it.ID}))
		if err == nil && len(h.Events) > 0 {
			a.text += "History scope · " + h.Scope + "\n"
			a.events.add(h.Events)
			return a
		}
		a.text += "Native history unavailable · showing journal\n"
	}
	result, err := cl.Logs(ctx, api.CoreIterationLogsParams{Id: it.ID})
	if err != nil {
		a.text += "\n" + execution(options{}, err).Error()
	} else {
		a.text += "\n" + string(result)
	}
	return a
}

func (m *workspace) open(t target) tea.Cmd {
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	if m.selected.id != "" {
		m.drafts[m.selected] = m.input.Value()
		saved := conversation{position: m.readingPosition(), unread: m.unread, expanded: m.expanded, toggled: m.toggled, iterationID: m.iteration.ID}
		if m.selected.kind == "thread" {
			saved.events, saved.history, saved.cursor = m.events, m.history, m.cursorRPC
			prior := m.conversations[m.selected]
			saved.iterationID, saved.prompt = prior.iterationID, prior.prompt
			saved.historyAt, saved.older = m.historyAt, m.older.params.Cursor
		}
		m.conversations[m.selected] = saved
	}
	saved := m.conversations[t]
	reload := t == m.selected
	m.selected = t
	if !reload && t.id != "" && !m.archive {
		m.showThreads(m.current().owner)
	}
	for i, s := range m.filtered() {
		if s.target == t {
			m.cursor = i
			break
		}
	}
	for i, s := range m.sessions {
		if s.target == t && s.status == "Done" {
			m.sessions[i].status = "Idle"
		}
	}
	m.input.SetValue(m.drafts[t])
	m.sizeEditor()
	m.pages = nil
	m.epoch++
	m.older, m.loadingOlder = historyCursor{}, false
	m.clock.history = time.Now()
	m.notice, m.historyInfo, m.replayTurn = "", "", ""
	if !reload {
		m.clock.tools, m.feed.StyleLineFunc = nil, nil
		m.events, m.history = nil, nil
		m.unread, m.journal, m.lastPane = 0, "", ""
		m.iteration = core.Iteration{}
		m.feed.SetContent("")
		m.toolFocus, m.tools = 0, nil
		m.expanded, m.toggled = saved.expanded, saved.toggled
		clear(m.toolHits)
	}
	focus := m.focus(t.id == "")
	if t.kind == "agent" {
		m.iteration.Status = "loading"
		return tea.Batch(focus, m.observeAgent(m.current().latest))
	}
	if t.kind != "thread" {
		return focus
	}
	m.events, m.cursorRPC = saved.events, saved.cursor
	m.history, m.unread = saved.history, saved.unread
	m.historyInfo = loadingHistory
	m.historyAt = time.Time{}
	if th, ok := m.current().settings.(core.Thread); ok && !reload && !saved.historyAt.IsZero() && th.UpdatedAt.Equal(saved.historyAt) && th.RequestID == "" {
		m.historyAt, m.historyInfo = saved.historyAt, ""
		m.older.params.Cursor = saved.older
	}
	m.cursorRPC.ID = t.id
	m.renderFeed()
	m.restorePosition(saved.position)
	ctx, cancel := context.WithCancel(m.ctx)
	m.stop = cancel
	c, cursor, cached := m.config, m.cursorRPC, m.historyAt
	if th, ok := m.current().settings.(core.Thread); ok && processThread(th) {
		return tea.Batch(focus, stream(ctx, m.epoch, false, func(send func(any)) {
			observe(ctx, c, send, func(cl api.CoreClient) error {
				return watchSnapshots(ctx, t.id, cl.Thread.WatchOutput, api.CoreThreadOutputParams{Id: t.id}, func(out core.IterationOutput) bool { send(out); return true })
			})
		}))
	}
	return tea.Batch(focus, stream(ctx, m.epoch, false, func(send func(any)) {
		v := threadView{out: io.Discard, notify: send, historyAt: cached}
		if err := v.observe(ctx, c, cursor, nil); err != nil && ctx.Err() == nil {
			send(err)
		}
	}))
}

type streamUpdate struct {
	epoch int
	data  any
	next  tea.Cmd
}

type listUpdate streamUpdate

func stream(ctx context.Context, epoch int, lists bool, run func(func(any))) tea.Cmd {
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
			run(send)
		}()
		var next tea.Cmd
		next = func() tea.Msg {
			select {
			case <-ctx.Done():
				return nil
			case v, ok := <-ch:
				if !ok {
					return nil
				}
				if lists {
					return listUpdate{epoch, v, next}
				}
				return streamUpdate{epoch, v, next}
			}
		}
		return next()
	}
}

func (m *workspace) receive(x streamUpdate) tea.Cmd {
	if x.epoch != m.epoch {
		return nil
	}
	switch data := x.data.(type) {
	case agentView:
		data.renderExec()
		if data.it.Status != "running" && data.it.ID == m.iteration.ID {
			for _, e := range m.events {
				if e.DurationMS != nil && e.ItemID != "" {
					data.events.mergeLive(e)
				}
			}
		}
		m.historyInfo = ""
		m.iteration, m.journal, m.events = data.it, data.text, data.events
		m.iterationPermissions = data.permissions
	case core.IterationOutput:
		m.historyInfo = ""
		m.journal = m.threadOutput(data)
	case threadSnapshot:
		m.restoreHistory(data)
	case core.ThreadBatch:
		m.cursorRPC.RunID, m.cursorRPC.After = data.RunID, data.Seq
		m.appendLive(data.Events)
	case string:
		m.historyInfo = data
	case error:
		hint := "Stream stopped · F5 retry · "
		if m.selected.kind == "agent" {
			m.iterationPermissions = nil
			hint = "Output disconnected · retrying · "
		}
		m.historyInfo = hint + execution(options{}, data).Error()
	}
	m.renderFeed()
	if m.selected.kind == "agent" && len(m.feed.GetContent()) > 0 {
		if saved, ok := m.conversations[m.selected]; ok {
			if saved.position.width != 0 && saved.iterationID == m.iteration.ID {
				m.restorePosition(saved.position)
			}
			delete(m.conversations, m.selected)
		}
	}
	m.refreshPageDetails()
	return x.next
}

func (m *workspace) threadOutput(out core.IterationOutput) string {
	text := strings.TrimRight(out.Text, "\n")
	th, _ := m.current().settings.(core.Thread)
	if th.ExecutionMode == "exec" && th.Harness == "codex" {
		m.events = nil
		if out.Status == "completed" {
			m.events = codexExecMessages(text)
			if len(m.events) > 0 {
				return rawJournal
			}
		}
	}
	if th.ExecutionMode != "tmux" {
		return text
	}
	// The journal fallback contains terminal redraws, not a final pane.
	if strings.Contains(text, "[stdout] ") && strings.Contains(text, "\x1b[") &&
		(out.Status != "running" || strings.Contains(text, " [shim] started tmux ")) {
		lines := []string{m.lastPane, "Terminal journal · F2 → View logs"}
		for line := range strings.SplitSeq(text, "\n") {
			if strings.Contains(line, " [shim] ") || strings.Contains(line, " [stderr] ") {
				lines = append(lines, line)
			}
		}
		return strings.TrimLeft(strings.Join(lines, "\n"), "\n")
	}
	if out.Status == "running" {
		// Colouring can pad the pane to its full width and height.
		var lines []string
		for line := range strings.SplitSeq(ansi.Strip(text), "\n") {
			line = strings.TrimRight(line, " ")
			if line != "" || (len(lines) > 0 && lines[len(lines)-1] != "") {
				lines = append(lines, line)
			}
		}
		text = strings.Join(lines, "\n")
		m.lastPane = text
	}
	return text
}

func (m *workspace) refreshPageDetails() {
	for _, p := range m.pages {
		if p.refreshDetails != nil {
			p.refreshDetails()
		}
	}
}

func (m *workspace) destination() (string, map[string]string) {
	if m.selected.kind == "thread" {
		th, _ := m.current().settings.(core.Thread)
		return m.threadDestination(th)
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
	if a, ok := m.current().settings.(core.Agent); ok && sessionHint(a) != "" {
		return "", nil
	}
	return "iteration start", map[string]string{"name": m.selected.id}
}

func processThread(th core.Thread) bool {
	return th.ExecutionMode == "exec" || th.ExecutionMode == "tmux"
}

func (m *workspace) threadAgent(name string) core.Agent {
	for _, row := range m.sessions {
		if row.target == (target{"agent", name}) {
			a, _ := row.settings.(core.Agent)
			return a
		}
	}
	return core.Agent{}
}

func (m *workspace) threadDestination(th core.Thread) (string, map[string]string) {
	p := map[string]string{"id": m.selected.id}
	switch {
	case th.ArchivedAt != "":
		return "", nil
	case th.RunID == "" && th.Agent != "":
		a := m.threadAgent(th.Agent)
		if a.CurrentThreadID != th.ID || a.SessionPolicy != "persistent" || sessionHint(a) != "" {
			return "", nil
		}
		return "iteration start", map[string]string{"name": th.Agent, "expected_thread_id": th.ID}
	case th.Status == "starting" || th.Reason == "canceled" && th.RunID != "":
		return "", nil
	case processThread(th):
		if th.Status == "new" && th.Agent == "" {
			return "thread send", p
		}
		if th.ExecutionMode != "tmux" || th.Status != "running" || th.RunID == "" {
			return "", nil
		}
		p["run_id"] = th.RunID
	case th.Agent != "" || th.Status == "generating" || th.Status == "permission":
		if th.Harness == "claude" || th.RunID == "" || th.RequestID == "" {
			return "", nil
		}
		p["run_id"], p["request_id"] = th.RunID, th.RequestID
	}
	return "thread send", p
}

func (m *workspace) waitingForHistory() bool {
	t, ok := m.current().settings.(core.Thread)
	return ok && t.SessionID != "" && m.historyInfo == loadingHistory
}

func (m *workspace) send() tea.Cmd {
	key, p := m.destination()
	value := m.input.Value()
	if m.busy || !m.sending[m.selected].at.IsZero() || strings.TrimSpace(value) == "" {
		return nil
	}
	if m.waitingForHistory() {
		m.notice = loadingHistory + " Press Enter again when ready"
		return nil
	}
	if key == "" {
		m.notice = "Input unavailable for this iteration"
		if th, ok := m.current().settings.(core.Thread); ok && th.Status == "starting" {
			m.notice = startingDraft
		}
		if a, ok := m.current().settings.(core.Agent); ok && m.iteration.Status != "running" && sessionHint(a) != "" {
			m.notice = sessionHint(a)
		}
		return nil
	}
	if prior, ok := m.draftTargets[m.selected]; ok && !maps.Equal(prior, p) {
		m.draftTargets[m.selected] = p
		m.notice = "Run changed · review the destination and press Enter again"
		return nil
	}
	if m.sending[m.selected].uncertain {
		m.notice = "Delivery unknown · F2 review history before retrying"
		return nil
	}
	if key == "iteration start" {
		p["prompt"] = value
	} else {
		p["text"] = value
	}
	sel := m.selected
	sent := pendingInput{at: time.Now(), text: value}
	m.notice = ""
	th, _ := m.current().settings.(core.Thread)
	// A continuation starts an iteration. Its native prompt includes the
	// agent instructions and only becomes available on the next history read.
	if key == "iteration start" && th.Agent != "" && !processThread(th) {
		saved := m.conversations[sel]
		saved.iterationID, saved.prompt = th.IterationID, value
		m.conversations[sel] = saved
	}
	if key == "thread send" && !processThread(th) {
		sent.client = rand.Text()
		p["client_request_id"] = sent.client
	}
	earlier := m.sending[sel]
	m.sending[sel] = sent
	m.input.Reset()
	if earlier.held {
		m.input.SetValue(earlier.text)
	}
	delete(m.drafts, sel)
	delete(m.draftTargets, sel)
	m.sizeEditor()
	m.renderFeed()
	run := m.runner(key, formArgs(m.commands[key].Definition, nil, p), false)
	return func() tea.Msg {
		_, err := run()
		return apply(func() tea.Cmd {
			if m.sending[sel] == sent {
				m.finishSend(sel, value, err)
			}
			return nil
		})
	}
}

func (m *workspace) finishSend(sel target, value string, err error) {
	if m.tab != 0 {
		defer m.pointAt(m.focusedRow())
	}
	sent := m.sending[sel]
	delete(m.sending, sel)
	if err == nil {
		return
	}
	if saved := m.conversations[sel]; sent.client == "" && saved.prompt != "" {
		saved.prompt = ""
		m.conversations[sel] = saved
	}
	m.notice = deliveryNotice(err)
	sent.at = time.Time{}
	sent.uncertain = strings.HasPrefix(m.notice, "Delivery unknown")
	draft := m.drafts[sel]
	if m.selected == sel {
		draft = m.input.Value()
	}
	// A draft typed while a launch was pending is a separate message.
	sent.held = draft != "" && sent.text != ""
	if sent.held || sent.uncertain {
		m.sending[sel] = sent
	}
	if sent.held {
		value = draft
	}
	if m.selected != sel {
		m.drafts[sel] = value
		m.notice = sel.id + " · " + m.notice
		return
	}
	m.input.SetValue(value)
	m.sizeEditor()
	m.renderFeed()
}

func deliveryNotice(err error) string {
	if f, ok := err.(*failure); ok && (f.diagnostic == "proxy.route" || f.diagnostic == "proxy.lease") {
		return "Not sent · " + err.Error()
	}
	switch {
	case strings.Contains(err.Error(), "Code: thread.busy"):
		return "Not sent · Session busy · Enter to retry when ready"
	case strings.Contains(err.Error(), "Code: iteration.busy"):
		return "Not sent · Iteration not ready · Draft kept"
	case strings.Contains(err.Error(), "Code: iteration.no_steering"):
		return "Not sent · Steering unsupported · Send after this run"
	case strings.Contains(err.Error(), "Code: iteration.unavailable"):
		return "Iteration busy or unavailable · check history before retrying"
	default:
		return "Delivery unknown · F2 history before retrying · " + err.Error()
	}
}

func (a *agentView) renderExec() {
	if a.it.ExecutionMode != "exec" || a.it.Harness != "codex" {
		return
	}
	if messages := codexExecMessages(a.text); len(messages) > 0 {
		a.text = iterationHeader(a.it) + rawJournal
		a.events = messages
	}
}

const rawJournal = "F2 · View logs for raw journal\n"

func codexExecMessages(text string) timeline {
	var messages timeline
	for line := range strings.SplitSeq(text, "\n") {
		_, raw, ok := strings.Cut(line, "[stdout] ")
		if !ok {
			continue
		}
		var frame struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal([]byte(raw), &frame) == nil && frame.Type == "item.completed" && frame.Item.Type == "agent_message" && frame.Item.Text != "" {
			messages = append(messages, harnesskit.Event{Kind: "message", Text: frame.Item.Text})
		}
	}
	return messages
}
