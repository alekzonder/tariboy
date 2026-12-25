package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestTUIHarnessPicker(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "core.harness.list":
			return []harnesskit.Capabilities{{Harness: "codex", Installed: true}, {Harness: "claude"}}, nil
		case "core.harness.inspect":
			var p struct{ Name, Mode string }
			if json.Unmarshal(params, &p) != nil || p.Mode == "session" {
				t.Errorf("wrong inspection %s", params)
			}
			return harnesskit.Capabilities{Harness: p.Name, Installed: p.Name == "stub"}, nil
		}
		t.Errorf("unexpected request %s", method)
		return nil, nil
	})
	srv := httptest.NewServer(withCoreContract(&reg))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	m := navModel(t)
	m.config = config.Config{Mode: "local", Listen: srv.Listener.Addr().String()}
	m.form("agent create", nil)
	selectSetting(t, m, "harness")
	cmd := pressKey(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("no server availability lookup")
	}
	typeKeys(m, "/clau")
	m.Update(cmd())
	if len(m.top().items) != 1 || m.top().items[0].detail != "Not installed" {
		t.Error("search missed the availability update")
	}
	pressKey(m, tea.KeyEscape)
	want := map[string]string{"claude": "Not installed", "codex": "Installed", "opencode": "Unknown", "cursor": "Not installed", "stub": "Installed"}
	for _, item := range m.top().items {
		if item.detail != want[item.label] {
			t.Errorf("%s: %s", item.label, item.detail)
		}
		delete(want, item.label)
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
	pressKey(m, tea.KeyEnter)
	p := m.top()
	if p.form.def.Fields[p.cursor].Key != "permission_mode" || p.form.problem == "" {
		t.Fatal("missing executable requires explicit default")
	}
}

func TestTUIFixedChoices(t *testing.T) {
	m := navModel(t)
	m.form("agent create", map[string]string{"harness": "codex"})
	p := m.top()
	selectSetting(t, m, "execution_mode")
	typeKeys(m, "tmux")
	m.Update(tea.PasteMsg{Content: "exec"})
	if p.form.editing || p.form.changed(p) {
		t.Fatal("edited fixed field as free text")
	}
	for y, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "Execution mode") {
			m.click(20, y)
			break
		}
	}
	if m.top() == p || len(m.top().items) != 3 {
		t.Fatal("click did not open list")
	}
}

func TestTUIPermissionShortcut(t *testing.T) {
	m := navModel(t)
	m.form("agent create", map[string]string{"harness": "codex"})
	p := m.top()
	selectSetting(t, m, "permission_mode")
	m.Update(tea.PasteMsg{Content: "full-access"})
	if p.form.changed(p) || p.form.editing {
		t.Fatal("pasted a permission")
	}
	pressKey(m, 'n', tea.ModCtrl)
	if m.top() == p || p.form.changed(p) {
		t.Fatal("Ctrl+N must open choices without selecting")
	}
}

func TestTUIPolicyValidation(t *testing.T) {
	for _, tc := range []struct{ field, old, next, permission string }{
		{"harness", "claude", "codex", "accept-edits"},
		{"execution_mode", "session", "exec", "ask"},
	} {
		m := navModel(t)
		defaults := map[string]string{"name": "bot", "harness": "codex", "execution_mode": "session", "permission_mode": tc.permission}
		defaults[tc.field] = tc.old
		m.form("agent update", defaults)
		p := m.top()
		selectSetting(t, m, tc.field)
		pressKey(m, 'n', tea.ModCtrl)
		if p.form.values[tc.field] != tc.next || p.form.def.Fields[p.cursor].Key != "permission_mode" || p.form.problem == "" {
			t.Fatalf("no immediate feedback for %s\n%s", tc.field, m.View().Content)
		}
		pressKey(m, tea.KeyEnd)
		pressKey(m, tea.KeyEnter)
		if m.busy || p.form.def.Fields[p.cursor].Key != "permission_mode" || p.form.values["permission_mode"] != tc.permission {
			t.Fatal("submitted or silently changed incompatible permissions")
		}
	}
}

func TestTUIPolicyProcessThread(t *testing.T) {
	m := navModel(t)
	m.form("agent update", map[string]string{"name": "bot", "harness": "codex", "execution_mode": "session", "session_policy": "persistent"})
	p := m.top()
	selectSetting(t, m, "execution_mode")
	pressKey(m, 'n', tea.ModCtrl)
	pressKey(m, 'n', tea.ModCtrl)
	selectSetting(t, m, "session_policy")
	if p.form.values["execution_mode"] != "tmux" || p.form.input.Value() != "fresh" || !strings.Contains(m.View().Content, "thread") {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyEnter)
	if !strings.Contains(m.View().Content, "new process") {
		t.Fatal("picker suggests native session resume in tmux")
	}
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEnter)
	args := formArgs(m.commands["agent update"].Definition, p.form.initial, p.form.values)
	if !strings.Contains(strings.Join(args, " "), "--session-policy=persistent") || strings.Contains(m.View().Content, "Resume (persistent)") {
		t.Fatal("lost explicit thread grouping", args, m.View().Content)
	}
}

func TestTUIDeadline(t *testing.T) {
	m := navModel(t)
	m.resize(30, 14)
	m.form("mail send", map[string]string{"to": "alice", "text": "Question", "deadline": "tomorrow"})
	p := m.top()
	pressKey(m, 's', tea.ModCtrl)
	if m.busy || m.top() != p || p.form.def.Fields[p.cursor].Key != "deadline" || p.form.input.Value() != "tomorrow" || !strings.Contains(m.View().Content, "T12:00:00Z") {
		t.Fatal(m.View().Content)
	}
	p.form.input.SetValue("2030-01-03T12:00:00+02:00")
	if m.submit(p) == nil || !m.busy {
		t.Fatal("valid deadline rejected")
	}
}
