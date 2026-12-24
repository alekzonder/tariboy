package cli

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIContextActions(t *testing.T) {
	m := navModel(t)
	a := target{"agent", "atlas"}
	m.sessions = []sessionRow{{target: a, settings: core.Agent{}, title: "atlas"}}
	m.open(a)
	m.iteration = core.Iteration{ID: "last", Status: "completed", ExecutionMode: "session"}
	m.actions()
	for _, item := range m.top().items {
		if strings.Contains(item.label, "attach") || strings.Contains(item.label, "cancel") || strings.Contains(item.label, "resize") || strings.Contains(item.label, "reset") {
			t.Fatal(item.label)
		}
	}
	typeKeys(m, "/iteration logs")
	if pressKey(m, tea.KeyEnter) == nil || m.top().text == nil {
		t.Fatal("not a direct read")
	}
	m.pages = nil
	m.iteration.Status = "running"
	m.iteration.ExecutionMode = "tmux"
	m.actions()
	typeKeys(m, "/iteration attach界")
	pressKey(m, tea.KeyBackspace)
	if len(m.top().items) != 1 {
		t.Fatal("attach missing")
	}
	m.pages = nil
	m.sections()
	typeKeys(m, "/iteration logs")
	if len(m.top().items) != 1 {
		t.Fatal("missing global action")
	}
}

func TestTUIReviewPermission(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Status = "abc", "/test", "permission"
	req := harnesskit.Event{Kind: "permission", Text: "execute", PermissionID: "p", ItemID: "a", RequestID: "r", Choices: []string{"allow", "deny"}}
	th.Permissions = []harnesskit.Event{req}
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.events = timeline{{Kind: "tool", ItemID: "a", RequestID: "r", Command: "pwd"}, {Kind: "tool", ItemID: "a", RequestID: "other", Command: "unrelated"}, req}
	m.actions()
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "pwd") || !strings.Contains(view, "/test") || strings.Contains(view, "unrelated") || !strings.Contains(view, "❯ Back") {
		t.Fatal(view)
	}
	pressKey(m, tea.KeyEnter)
	if m.busy || m.top() != nil {
		t.Fatal("unsafe default")
	}
	m.actions()
	pressKey(m, tea.KeyDown)
	th.Permissions = nil
	m.replaceRows([]sessionRow{threadRow(th)})
	pressKey(m, tea.KeyEnter)
	if m.busy {
		t.Fatal("answered stale request")
	}
}

func TestTUINavigateChat(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.Status = "th", "Проверка отображения 12", "new"
	m.sessions = []sessionRow{threadRow(th), {target: target{"agent", "a"}, title: "atlas"}}
	if !strings.Contains(ansi.Strip(m.sidebar(21)), "12") {
		t.Error("missing suffix")
	}
	pressKey(m, tea.KeyDown, tea.ModShift)
	if m.cursor != 1 {
		t.Error("missing group shortcut")
	}
	typeKeys(m, "/12")
	pressKey(m, tea.KeyEnter)
	if m.selected.id != "th" {
		t.Fatal("extra Enter")
	}
	m.notice = "old"
	pressKey(m, 'x', tea.ModCtrl)
	typeKeys(m, "o")
	if m.sideWidth() != 0 || m.notice != "" {
		t.Fatal("sidebar or notice")
	}
	pressKey(m, tea.KeyTab)
	if m.sideWidth() == 0 {
		t.Fatal("no way back")
	}
	pressKey(m, tea.KeyRight)
	m.events = timeline{{Kind: "tool", ItemID: "a1", Command: "pwd"}, {Kind: "tool", ItemID: "a2", Command: "date"}}
	m.renderFeed()
	pressKey(m, tea.KeyUp, tea.ModAlt)
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(ansi.Strip(m.feed.GetContent()), "❯ ▾ · Running $ date") || strings.Count(m.feed.GetContent(), "▾") != 1 {
		t.Fatal(m.feed.GetContent())
	}
}

func TestTUISelectedSessionVisible(t *testing.T) {
	m := navModel(t)
	a := target{"agent", "atlas"}
	m.open(a)
	var rows []sessionRow
	for i := range 18 {
		rows = append(rows, sessionRow{target: target{"thread", string(rune('a' + i))}, title: "Other"})
	}
	m.replaceRows(append(rows, sessionRow{target: a, title: "atlas"}))
	if !strings.Contains(m.sidebar(21), "atlas") {
		t.Fatal("new session below fold")
	}
	pressKey(m, tea.KeyTab)
	if m.cursor != 18 {
		t.Fatal("cursor did not follow created session")
	}
}

func TestTUIShortPage(t *testing.T) {
	m := navModel(t)
	m.rowMenu("Iterations", "iteration list", nil, []json.RawMessage{json.RawMessage(`{"id":"last","started_at":"2026-12-22T11:05:04.010Z"}`)})
	if len(m.top().items) != 1 || strings.Contains(m.top().items[0].label, ".010") {
		t.Fatal(m.top().items)
	}
}

func TestTUIActionLabels(t *testing.T) {
	m := navModel(t)
	a := target{"agent", "atlas"}
	m.sessions = []sessionRow{{target: a, settings: core.Agent{}, title: "atlas"}}
	m.open(a)
	m.iteration = core.Iteration{ID: "last", Status: "running", ExecutionMode: "tmux"}
	m.actions()
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Attach terminal") || !strings.Contains(view, "Cancel iteration") {
		t.Error(view)
	}
	typeKeys(m, "/iteration attach")
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "Ctrl+]") {
		t.Error("missing detach hint")
	}
	m.form("agent assign", map[string]string{"name": "atlas"})
	if m.top().form.options.command != "image list" {
		t.Error("missing image list")
	}
}

func TestTUIConcurrentPermissions(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Status = "abc", "/test", "permission"
	th.Permissions = []harnesskit.Event{
		{Kind: "permission", Text: "execute", PermissionID: "p1", ItemID: "a", RequestID: "r", Choices: []string{"allow", "deny"}},
		{Kind: "permission", Category: "execute", Detail: "$ date", PermissionID: "p2", ItemID: "b", RequestID: "r", Options: []harnesskit.PermissionOption{{ID: "allow_session", Label: "Allow for this session"}, {ID: "deny", Label: "Deny once"}}},
	}
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.events = timeline{{Kind: "tool", ItemID: "a", RequestID: "r", Command: "pwd"}, {Kind: "tool", ItemID: "b", RequestID: "r", Command: "date"}}
	m.actions()
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEnter)
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "date") || strings.Contains(view, "pwd") {
		t.Fatal(view)
	}
	pressKey(m, tea.KeyDown)
	if !strings.Contains(ansi.Strip(m.View().Content), "❯ Deny once") {
		t.Fatal("deny first")
	}
}

func TestTUIReviewLongCommand(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Status = "abc", "/test", "permission"
	th.Permissions = []harnesskit.Event{{Kind: "permission", Text: "execute", PermissionID: "p1", Command: strings.Repeat("pwd && ", 28) + "date", Choices: []string{"allow", "deny"}}}
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.actions()
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "date") || !strings.Contains(view, "allow") {
		t.Fatal(view)
	}
}

func TestTUIChatOutcome(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "abc"})
	m.events = timeline{{Kind: "result", Status: "failed"}, {Kind: "done", Status: "completed"}}
	m.renderFeed()
	if !strings.Contains(m.feed.GetContent(), "1 failed tool") {
		t.Fatal(m.feed.GetContent())
	}
}

func TestTUIFriendlyKeyInput(t *testing.T) {
	m := navModel(t)
	m.form("iteration send-keys", map[string]string{"id": "it"})
	p := m.top()
	typeKeys(m, "hello")
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyF7)
	if m.top() == p {
		t.Fatal("missing key picker")
	}
	typeKeys(m, "/Enter")
	pressKey(m, tea.KeyEnter)
	if p.form.input.Value() != `[{"text":"hello"},{"key":"Enter"}]` {
		t.Fatal(p.form.input.Value())
	}
}

func TestTUIReviewPreservesEdits(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Status = "abc", "/test", "permission"
	th.Permissions = []harnesskit.Event{{Kind: "permission", Text: "execute", PermissionID: "p1", Command: "echo '\x1b]title' && pwd", Choices: []string{"allow", "deny"}}}
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.form("agent create", nil)
	p := m.top()
	typeKeys(m, "draft")
	pressKey(m, tea.KeyTab)
	pressKey(m, tea.KeyF2)
	if !strings.Contains(m.View().Content, "&& pwd") {
		t.Error("hidden command suffix")
	}
	pressKey(m, tea.KeyDown)
	if pressKey(m, tea.KeyEnter) == nil || m.top() != p || p.form.input.Value() != "draft" {
		t.Fatal("lost form")
	}
}

func TestTUIReviewTarget(t *testing.T) {
	m := navModel(t)
	m.resize(40, 18)
	m.form("thread remove", map[string]string{"id": "ABCDEFGHIJKLMNOPQRSTXYZ123"})
	if !strings.Contains(m.View().Content, "XYZ123") {
		t.Fatal(m.View().Content)
	}
}

func TestTUITypedPermissionDetails(t *testing.T) {
	for _, tc := range []struct{ detail, want string }{{"$ echo …", "$ echo …"}, {"", "Tool details unavailable"}} {
		m := navModel(t)
		var th core.Thread
		th.ID, th.Status = "abc", "permission"
		th.Permissions = []harnesskit.Event{{
			Kind: "permission", PermissionID: "p", ItemID: "a", RequestID: "r", Category: "execute", Detail: tc.detail,
			Options: []harnesskit.PermissionOption{{ID: "deny", Label: "Deny once"}},
		}}
		m.sessions = []sessionRow{threadRow(th)}
		m.open(m.sessions[0].target)
		const secret = "sk-veryprivatekey123"
		m.events = timeline{{Kind: "tool", ItemID: "a", RequestID: "r", Command: "echo " + secret}}
		status := m.liveStatus(m.current(), 120)
		m.actions()
		for _, text := range []string{status, m.top().text.GetContent()} {
			if strings.Contains(text, secret) || !strings.Contains(text, tc.want) {
				t.Errorf("expected only the permission detail %q", tc.want)
			}
		}
	}
}
