package cli

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestTUITimeline(t *testing.T) {
	var l timeline
	l.add([]harnesskit.Event{
		{Kind: "delta", Text: "прив"}, {Kind: "delta", Text: "ет"},
		{Kind: "tool", ItemID: "a", RequestID: "1", Text: "Bash"},
		{Kind: "tool", ItemID: "a", RequestID: "2", Text: "Read"},
		{Kind: "result", ItemID: "a", RequestID: "1", Status: "failed"},
	})
	if len(l) != 3 || l[0].Text != "привет" || l[1].Text != "Bash" || l[1].Status != "failed" || l[2].Text != "Read" {
		t.Fatal(l)
	}
}

func TestTUICommand(t *testing.T) {
	var out strings.Builder
	if err := Run(t.Context(), []string{"help", "tui"}, nil, &out, io.Discard); err != nil || !strings.Contains(out.String(), "tariboy tui") {
		t.Errorf("offline help: %v %s", err, out.String())
	}
	for _, a := range []string{"tui", "tui --json", "tui --detach", "tui --watch"} {
		if err := Run(t.Context(), strings.Fields(a), nil, io.Discard, io.Discard); ExitCode(err) != 2 || !strings.Contains(err.Error(), "tariboy tui") {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestTUIWorkspace(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{Context: "local"}, Builtins(nil))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	a, b := target{"thread", "a"}, target{"agent", "b"}
	m.open(a)
	m.input.SetValue("draft")
	m.open(b)
	m.Update(streamUpdate{epoch: m.epoch - 1, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "delta", Text: "wrong"}}}})
	if m.input.Value() != "" || len(m.events) != 0 {
		t.Fatal("crossed conversations")
	}
	m.iteration = core.Iteration{ID: "it", Status: "running", ExecutionMode: "exec"}
	if key, _ := m.destination(); key != "" {
		t.Fatal(key)
	}
	m.iteration.ExecutionMode = "session"
	if key, p := m.destination(); key != "iteration send" || p["id"] != "it" {
		t.Fatal(key, p)
	}
	m.iteration.Status = "completed"
	if key, p := m.destination(); key != "iteration start" || p["name"] != "b" {
		t.Fatal(key, p)
	}
	m.open(a)
	if m.input.Value() != "draft" {
		t.Fatal("lost draft")
	}
	for _, size := range [][2]int{{120, 36}, {80, 24}, {45, 16}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		s := m.View().Content
		if lipgloss.Width(s) > size[0] || lipgloss.Height(s) > size[1] || !strings.Contains(s, "draft") {
			t.Errorf("%v %dx%d %s", size, lipgloss.Width(s), lipgloss.Height(s), s)
		}
	}
}

func TestTUISections(t *testing.T) {
	for path := range Builtins(nil) {
		if path != "tui" && sectionFor(path) == "" {
			t.Errorf("unreachable: %s", path)
		}
	}
	cmd := Builtins(nil)["agent update"].Definition
	args := formArgs(cmd, map[string]string{"name": "a", "prompt": "keep", "model": "old"}, map[string]string{"name": "a", "prompt": "", "model": "old", "timeout_seconds": "0"})
	p, err := cmd.Parse(args)
	if err != nil || len(p) != 3 || p["name"] != "a" || p["prompt"] != "" || p["timeout_seconds"] != 0 {
		t.Fatal(args, p, err)
	}
}

func TestTUINewlineAndTranscript(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	a := target{"thread", "a"}
	m.open(a)
	m.input.SetValue("hello")
	m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	m.input.InsertString("world")
	if got := m.input.Value(); got != "hello\nworld" {
		t.Errorf("newline: %q", got)
	}
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{RunID: "r", Seq: 4, Events: []harnesskit.Event{{Kind: "delta", Text: "answer"}}}})
	m.open(target{"thread", "b"})
	m.open(a)
	if !strings.Contains(m.feed.GetContent(), "answer") {
		t.Error("lost conversation on switch")
	}
}

func TestTUIBounds(t *testing.T) {
	var l timeline
	for i := 0; i < 100; i++ {
		l.add([]harnesskit.Event{{Kind: "delta", Text: strings.Repeat("x", 8192)}})
	}
	if len(l) > 4 {
		t.Errorf("unbounded %d", len(l))
	}
	s := eventLine(harnesskit.Event{Kind: "permission", Choices: []string{"\x1b]52;bad"}}, false, 80)
	if strings.Contains(s, "\x1b]52") {
		t.Errorf("unsafe permission: %q", s)
	}
}

func TestTUIInteractiveEdits(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent update", map[string]string{"name": "alice", "prompt": "original"})
	p := m.top()
	selectSetting(t, m, "image")
	p.form.input.SetValue("sample")
	m.pageKey(p, tea.KeyPressMsg{Code: tea.KeyDown})
	if p.form.values["image"] != "sample" {
		t.Fatal(p.form.values)
	}
	m.pages = nil
	m.form("mail send", map[string]string{"to": "agent:alice"})
	m.top().form.input.SetValue("hello")
	m.pageKey(m.top(), tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	if m.top().form.input.Value() != "hello\n" {
		t.Error("form lost newline")
	}
}

func TestTUIClicksAndChoice(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.resize(120, 36)
	m.sessions = []sessionRow{{target: target{"thread", "a"}, title: "alpha"}}
	for y, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(strings.SplitN(line, "│", 2)[0], "alpha") {
			m.Update(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
			break
		}
	}
	if m.selected.id != "a" {
		t.Fatal("session click")
	}
	m.events = timeline{{Kind: "tool", ItemID: "tool1"}, {Kind: "tool", ItemID: "tool2"}}
	m.renderFeed()
	m.Update(tea.MouseClickMsg{X: m.sideWidth() + 2, Y: feedTop, Button: tea.MouseLeft})
	if !strings.HasPrefix(m.feed.GetContent(), "  ▾ ") || strings.Count(m.feed.GetContent(), "▾") != 1 {
		t.Fatal(m.feed.GetContent())
	}
	m.form("agent create", nil)
	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	m.key(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	if m.top().form.input.Value() != "claude" {
		t.Fatal("harness selector")
	}
}

func TestTUISectionTargets(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	for _, tc := range []struct{ list, row, command, field, want string }{
		{"mail list", `{"id":9007199254740993,"subject":"mail"}`, "mail reply", "id", "9007199254740993"},
		{"operation list", `{"id":12,"title":"build"}`, "operation cancel", "id", "12"},
		{"image list", `{"name":"img","digest":"abc"}`, "agent assign", "ref", "abc"},
		{"module list", `{"manifest":{"name":"abc"}}`, "module enable", "name", "abc"},
		{"context list", `"remote"`, "context use", "name", "remote"},
		{"user list", `{"user":"alice"}`, "user reset-password", "user", "alice"},
	} {
		m.rowMenu("", tc.list, nil, []json.RawMessage{json.RawMessage(tc.row)})
		m.top().items[0].run()
		found := false
		for _, item := range m.top().items {
			if item.label == tc.command {
				item.run()
				if actual := m.top().form.values[tc.field]; actual != tc.want {
					t.Errorf("%s got %s", tc.command, actual)
				}
				found = true
			}
		}
		if !found {
			t.Fatal(tc.command)
		}
	}
}

func TestTUIFormPreservesUneditedPrompt(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	const prompt = "start\r\n\tindented"
	m.form("agent update", map[string]string{"name": "alice", "prompt": prompt})
	p := m.top()
	for range p.form.def.Fields {
		m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if got := p.form.values["prompt"]; got != prompt {
		t.Errorf("prompt changed to %q", got)
	}
}

func TestTUIForgetDeletedAgents(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	for _, name := range []string{"alice", "bob"} {
		m.open(target{"agent", name})
		m.input.SetValue("private")
	}
	m.replaceRows(nil)
	for _, name := range []string{"alice", "bob"} {
		m.open(target{"agent", name})
		if m.input.Value() != "" {
			t.Error("draft restored for", name)
		}
	}
}

func TestTUIOneTimeResult(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.open(target{"agent", "alice"})
	m.form("auth root-token reset", nil)
	p := m.top()
	if m.submit(p) == nil {
		t.Fatal(m.notice)
	}
	// Simulate a delayed reply without ever executing the reset.
	m.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.replaceRows(nil)
	if m.top() != p {
		t.Fatal("discarded one-time result destination")
	}
	m.finish(p, []byte("token"), nil)
	if m.top().text.GetContent() != "token" {
		t.Fatal("missing result")
	}
}

func TestTUIReadOnlyIteration(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.open(target{"agent", "alice"})
	for _, it := range []core.Iteration{
		{ExecutionMode: "session", Harness: "claude", Status: "running"},
		{ExecutionMode: "tmux", Status: "running", Reason: "canceled"},
	} {
		m.iteration = it
		if key, _ := m.destination(); key != "" {
			t.Error("offered", key, it)
		}
	}
}

func TestTUIDelayedInput(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	read := func() tea.Msg { return tea.PasteMsg{Content: "private"} }
	m.open(target{"thread", "a"})
	paste := m.paste(read)
	m.open(target{"thread", "b"})
	m.Update(paste())
	if m.input.Value() != "" {
		t.Fatal("crossed sessions")
	}
	m.form("agent create", nil)
	paste = m.paste(read)
	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(paste())
	if m.top().form.input.Value() != "" {
		t.Fatal("crossed fields")
	}
	m.Update(m.paste(read)())
	if m.top().form.input.Value() != "private" {
		t.Fatal("lost paste")
	}
}

func TestTUIDelayedCompletion(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("iteration attach", nil)
	p := m.top()
	m.pages = nil
	m.finish(p, nil, nil)
	m.form("thread create", nil)
	next := m.top()
	m.finish(p, nil, io.EOF)
	if m.top() != next {
		t.Fatal("stale error over new form")
	}
}

func TestTUIHistoryReuse(t *testing.T) {
	it := core.Iteration{ID: "first", Status: "completed", ExecutionMode: "session"}
	m := navModel(t)
	if m.observeAgent(it) == nil || m.observeAgent(it) != nil {
		t.Fatal("would restart offline harness on every list update")
	}
	it.ID = "second"
	if m.observeAgent(it) == nil {
		t.Fatal("showing previous iteration")
	}
	it.Status = "running"
	if m.observeAgent(it) == nil {
		t.Fatal("stale live view")
	}
}

func TestTUIThreadControls(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	set := func(data string) {
		th = core.Thread{}
		if err := json.Unmarshal([]byte(data), &th); err != nil {
			t.Fatal(err)
		}
		m.sessions = []sessionRow{threadRow(th)}
		m.selected = m.sessions[0].target
	}
	set(`{"id":"thread_a","status":"generating","run_id":"run","request_id":"turn"}`)
	if key, p := m.destination(); key != "thread send" || p["run_id"] != "run" || p["request_id"] != "turn" {
		t.Error(key, p)
	}
	set(`{"id":"thread_a","status":"running","execution_mode":"exec","run_id":"run"}`)
	if key, _ := m.destination(); key != "" {
		t.Error("active exec input", key)
	}
	set(`{"id":"thread_a","status":"completed","execution_mode":"tmux"}`)
	if key, _ := m.destination(); key != "" {
		t.Error("implicit process restart", key)
	}
	set(`{"id":"thread_a","status":"running","execution_mode":"tmux","run_id":"run"}`)
	if key, p := m.destination(); key != "thread send" || p["run_id"] != "run" {
		t.Error(key, p)
	}
	set(`{"id":"thread_a","status":"unloaded","execution_mode":"session","agent":"bob","session_id":"native","harness":"codex"}`)
	if key, _ := m.destination(); key != "" {
		t.Error("implicit historical send", key)
	}
	var a core.Agent
	if err := json.Unmarshal([]byte(`{"name":"bob","session_policy":"persistent","current_thread_id":"thread_a"}`), &a); err != nil {
		t.Fatal(err)
	}
	m.sessions = append(m.sessions, sessionRow{target: target{"agent", "bob"}, settings: a})
	if key, p := m.destination(); key != "iteration start" || p["name"] != "bob" || p["expected_thread_id"] != "thread_a" {
		t.Error(key, p)
	}
	m.actions()
	for _, c := range append(m.top().items, m.top().extra...) {
		if c.label == "Edit settings" || c.label == "thread remove" || c.label == "thread unload" {
			t.Error(c.label)
		}
	}
	m.result("thread fork", []byte(`{"id":"thread_b"}`))
	if m.selected.id != "thread_b" {
		t.Fatal(m.selected)
	}
}

func TestTUIKeepSteeringDraftWhenAgentFinishes(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "bob"})
	m.iteration = core.Iteration{ID: "first", Status: "running", ExecutionMode: "session", Harness: "codex"}
	typeKeys(m, "steer")
	m.iteration.Status = "completed"
	if m.send() != nil || m.busy || m.input.Value() != "steer" {
		t.Fatal("late input would start a new iteration")
	}
}

func TestTUICreatedProcessBeforeList(t *testing.T) {
	m := navModel(t)
	m.result("thread create", []byte(`{"id":"thread_a","status":"new","execution_mode":"exec"}`))
	th, ok := m.current().settings.(core.Thread)
	if !ok || th.ExecutionMode != "exec" {
		t.Fatal("missing process mode before watch refresh")
	}
	if key, _ := m.destination(); key != "thread send" {
		t.Fatal(key)
	}
}

func TestTUIContinueFreshThread(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Agent, th.Harness, th.ExecutionMode, th.SessionID, th.Status = "thread_a", "bob", "codex", "session", "native", "completed"
	var a core.Agent
	a.Name, a.SessionPolicy = "bob", "fresh"
	m.sessions = []sessionRow{threadRow(th), {target: target{"agent", "bob"}, settings: a}}
	m.open(m.sessions[0].target)
	m.actions()
	for _, c := range m.top().items {
		if c.label == "Continue" {
			c.run()
			f := m.top().form
			if f == nil || f.key != "thread fork" || f.values["id"] != "thread_a" {
				t.Fatal("expected fork of the selected thread")
			}
			return
		}
	}
	t.Fatal("no Continue action")
}

func TestTUIRunningIterationInput(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "worker"})
	for _, name := range []string{"codex", "opencode", "claude", "cursor", "stub"} {
		for _, mode := range []string{"session", "tmux", "exec"} {
			_, err := harnesskit.Catalog(name, mode)
			if mode == "session" && (name == "cursor" || name == "stub") {
				if err != harnesskit.ErrUnsupported {
					t.Errorf("%s unexpectedly supports sessions", name)
				}
				continue
			}
			m.iteration = core.Iteration{ID: "it", Status: "running", Harness: name, ExecutionMode: mode}
			key, params := m.destination()
			want := mode == "tmux" || mode == "session" && name != "claude"
			if err != nil || want && (key != "iteration send" || params["id"] != "it") || !want && key != "" {
				t.Errorf("%s/%s: %q %v, %v", name, mode, key, params, err)
			}
		}
	}
}
