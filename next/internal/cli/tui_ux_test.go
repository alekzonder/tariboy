package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestUXFocusedTarget(t *testing.T) {
	for _, key := range []rune{tea.KeyF2, tea.KeyF6} {
		m := navModel(t)
		var th core.Thread
		th.ID, th.Title, th.Status = "th", "Alpha", "new"
		a := target{"agent", "bot"}
		m.sessions = []sessionRow{threadRow(th), {target: a, settings: core.Agent{}, title: "bot"}}
		m.open(a)
		m.input.SetValue("draft")
		pressKey(m, tea.KeyTab)
		pressKey(m, tea.KeyHome)
		pressKey(m, key)
		if m.selected.id != "th" || m.drafts[a] != "draft" || m.top() == nil {
			t.Errorf("wrong target %v", m.selected)
		}
	}
}

func TestUXApprovals(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status = "th", "permission"
	th.Permissions = []harnesskit.Event{{PermissionID: "one", Text: "execute", Command: "pwd"}, {PermissionID: "two", Text: "execute", Command: "date"}}
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.actions()
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "pwd") || !strings.Contains(view, "date") || !strings.Contains(view, "2/2") {
		t.Fatal(view)
	}
}

func TestUXCancel(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status, th.RunID, th.RequestID = "th", "generating", "run", "turn"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.actions()
	stale := m.top().items[0]
	th.RequestID = "other"
	m.replaceRows([]sessionRow{threadRow(th)})
	if stale.run() != nil || m.busy || m.top() != nil && m.top().form != nil {
		t.Fatal("stale action")
	}
	m.pages = nil
	if pressKey(m, tea.KeyEscape) == nil || !m.busy || m.top() != nil {
		t.Fatal("Esc should stop directly")
	}
}

func TestUXPendingDraft(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "abc"})
	m.input.SetValue("new prompt")
	if m.send() == nil || len(m.events) != 0 || m.input.Value() != "new prompt" {
		t.Fatal("unconfirmed message in chat")
	}
}

func TestUXIteration(t *testing.T) {
	m := navModel(t)
	it := core.Iteration{ID: "i", Status: "canceled", Reason: "canceled", ExecutionMode: "session"}
	m.recordActions("iteration list", recordOf(it).fields(), []byte(`{"id":"i","execution_mode":"session"}`))
	if strings.Count(iterationHeader(it), "canceled") != 1 || strings.Contains(ansi.Strip(m.View().Content), "iteration get") {
		t.Fatal(m.View().Content)
	}
}

func TestUXCodexExec(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "bot"})
	log := `12:00:00 [stdout] {"type":"item.completed","item":{"type":"agent_message","text":"## Hello\nworld"}}
12:00:01 [stdout] {"type":"turn.completed"}`
	m.receive(streamUpdate{epoch: m.epoch, data: agentView{it: core.Iteration{Harness: "codex", ExecutionMode: "exec", Status: "completed"}, text: log}})
	view := ansi.Strip(m.feed.GetContent())
	if !strings.Contains(view, "Hello\nworld") || strings.Contains(view, "item.completed") {
		t.Fatal(view)
	}
}

func TestUXMailReceipt(t *testing.T) {
	m := navModel(t)
	m.result("mail send", []byte(`[{"id":42,"thread":7,"to":"agent:alice","status":"pending","text":"private body"}]`))
	if !machineResult("mail send") || !strings.Contains(m.View().Content, "agent:alice") || strings.Contains(m.View().Content, "private body") {
		t.Fatal(m.View().Content)
	}
}

func TestUXActionContext(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.Status = "id", "thread", "ready"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.events = timeline{{Kind: "message", Text: "Latest response"}}
	m.renderFeed()
	m.actions()
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Latest response") || !strings.Contains(view, "/ Search") {
		t.Fatal(view)
	}
}

func TestUXAgentInput(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "bot"})
	m.receive(streamUpdate{epoch: m.epoch, data: agentView{it: core.Iteration{ExecutionMode: "session"}, events: timeline{{Kind: "user", Text: "role and instructions"}}}})
	if strings.Contains(m.feed.GetContent(), "You") || !strings.Contains(m.feed.GetContent(), "Agent input") {
		t.Fatal(m.feed.GetContent())
	}
}

func TestUXPermissionsAfterSwitch(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status = "id", "permission"
	th.Permissions = []harnesskit.Event{{PermissionID: "one", ItemID: "cmd", Text: "execute", Choices: []string{"deny"}}}
	m.sessions = []sessionRow{threadRow(th)}
	pressKey(m, tea.KeyF2)
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "tool", ItemID: "cmd", Command: "pwd"}}}})
	if !strings.Contains(m.View().Content, "pwd") {
		t.Fatal("missing tool after asynchronous load")
	}
}
