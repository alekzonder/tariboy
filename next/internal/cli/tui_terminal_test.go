package cli

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/charmbracelet/x/ansi"
)

func TestTUITerminalText(t *testing.T) {
	const raw = "\x1b[?2026h\x1b]0;title\a\x1b[2m  готово\x1b[0m\x1b[?25h\n\x1b]52;c;secret\x1b\\done\x1b[?2026l"

	data, _ := json.Marshal(raw)
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.resize(80, 24)
	m.journal = raw
	m.renderFeed()
	if got := m.feed.GetContent(); got != "  готово\ndone" {
		t.Errorf("preview: %q", got)
	}
	for _, key := range []string{"iteration screen", "iteration logs"} {
		m.result(key, data)
		got := ansi.Strip(m.top().text.View())
		if !strings.HasPrefix(got, "  готово") || !strings.Contains(got, "\ndone") || strings.ContainsAny(got, "[]") {
			t.Errorf("%s: %q", key, got)
		}
	}
}

func terminalRow(kind string) sessionRow {
	if kind == "thread" {
		var th core.Thread
		th.ID, th.Title, th.RunID, th.ExecutionMode, th.Status = "thread_test", "Console", "run", "tmux", "running"
		return threadRow(th)
	}
	return sessionRow{target: target{"agent", "console"}, title: "Console", settings: core.Agent{},
		latest: core.Iteration{ID: "run", Status: "running", ExecutionMode: "tmux"}}
}

func TestTUITerminalActions(t *testing.T) {
	for _, kind := range []string{"agent", "thread"} {
		m := navModel(t)
		s := terminalRow(kind)
		m.sessions = []sessionRow{s}
		m.open(s.target)
		pressKey(m, tea.KeyF2)
		view := ansi.Strip(m.View().Content)
		if !strings.HasSuffix(m.top().items[0].label, " attach") || !strings.Contains(view, "❯ Attach terminal") ||
			!strings.Contains(view, "Terminal") || !strings.Contains(view, "View") || !strings.Contains(view, "Manage") {
			t.Errorf("%s\n%s", kind, view)
			continue
		}
		if pressKey(m, tea.KeyEnter) == nil || !m.busy || m.top().form == nil || !strings.HasSuffix(m.top().form.key, " attach") {
			t.Errorf("F2 Enter did not attach to %s", kind)
		}
	}
}

func TestTUIStaleAction(t *testing.T) {
	for _, kind := range []string{"agent", "thread"} {
		for _, search := range []bool{false, true} {
			m := navModel(t)
			s := terminalRow(kind)
			m.sessions = []sessionRow{s}
			m.open(s.target)
			pressKey(m, tea.KeyF2)
			if search {
				typeKeys(m, "/cancel")
			}
			if kind == "thread" {
				th := s.settings.(core.Thread)
				th.RunID, th.Status = "", "completed"
				s = threadRow(th)
			} else {
				s.latest.Status = "completed"
			}
			m.receiveLists(listUpdate{epoch: m.listEpoch, data: []sessionRow{s}})
			view := ansi.Strip(m.View().Content)
			if strings.Contains(view, "Cancel iteration") || strings.Contains(view, "Cancel current run") || strings.Contains(view, "Attach terminal") {
				t.Errorf("stale actions for %s\n%s", kind, view)
			}
			pressKey(m, tea.KeyEnter)
			if m.busy || m.top() != nil && m.top().form != nil {
				t.Error("acted on a completed run", kind, search)
			}
		}
	}
}

func TestTUIKeyForm(t *testing.T) {
	for _, kind := range []string{"agent", "thread"} {
		m := navModel(t)
		s := terminalRow(kind)
		m.sessions = []sessionRow{s}
		m.open(s.target)
		pressKey(m, tea.KeyF2)
		typeKeys(m, "/send-keys")
		pressKey(m, tea.KeyEnter)
		f := m.top().form
		view := ansi.Strip(m.View().Content)
		for _, label := range []string{"Send terminal keys", s.title, "Text or keys", "F7", "Send keys"} {
			if !strings.Contains(view, label) {
				t.Errorf("missing %q\n%s", label, view)
			}
		}
		if len(f.def.Fields) != 1 || f.def.Fields[0].Key != "items" {
			t.Error("editable terminal target", f.def.Fields)
		}
		typeKeys(m, "status")
		if pressKey(m, 's', tea.ModCtrl) == nil || !m.busy {
			t.Error("failed to submit plain text", m.notice, f.problem)
		}
	}
}

func TestTUIStaleActionInIterations(t *testing.T) {
	m := navModel(t)
	s := terminalRow("agent")
	s.latest.Agent = s.id
	m.sessions = []sessionRow{s}
	row, _ := json.Marshal(s.latest)
	m.recordActions("iteration list", recordOf(s.latest).fields(), row)
	if !strings.HasSuffix(m.top().items[0].label, " attach") {
		t.Fatal("Attach should come first for a running terminal")
	}
	typeKeys(m, "/cancel")
	s.latest.ID = "next"
	m.receiveLists(listUpdate{epoch: m.listEpoch, data: []sessionRow{s}})
	if strings.Contains(ansi.Strip(m.View().Content), "Cancel iteration") {
		t.Error("cancel still visible for an older run")
	}
	pressKey(m, tea.KeyEnter)
	if m.busy {
		t.Error("acted on an older run")
	}
}

func TestTUIClosedTerminalPreservesPane(t *testing.T) {
	m := navModel(t)
	s := terminalRow("thread")
	m.sessions = []sessionRow{s}
	m.open(s.target)
	output := func(status, text string) {
		m.receive(streamUpdate{epoch: m.epoch, data: core.IterationOutput{ID: s.id, Status: status, Text: text}})
	}
	output("running", "final answer")
	log := "12:02:14 [stdout] \x1b[2Jredraw\x1b[2Jredraw\n12:02:14 [shim] exit 143\n"
	for range 2 {
		output("canceled", log)
		feed := m.feed.GetContent()
		if !strings.Contains(feed, "final answer") || strings.Contains(feed, "redraw") || !strings.Contains(feed, "View logs") || strings.Count(feed, "exit 143") != 1 {
			t.Fatal(feed)
		}
	}
	output("running", "new pane")
	if got := m.feed.GetContent(); got != "new pane" {
		t.Fatal(got)
	}
}

func TestTUIPreviewFitsPaddedTerminal(t *testing.T) {
	m := navModel(t)
	m.resize(118, 30)
	s := terminalRow("thread")
	m.sessions = []sessionRow{s}
	m.open(s.target)
	frame := "  answer" + strings.Repeat(" ", 110) + "\x1b[0m\n" + strings.Repeat("\n", 30) + "  input"
	m.receive(streamUpdate{epoch: m.epoch, data: core.IterationOutput{ID: s.id, Status: "running", Text: frame}})
	if text := m.feed.View(); !strings.Contains(text, "  answer") || !strings.Contains(text, "input") {
		t.Fatal("layout padding hid the answer")
	}
}
