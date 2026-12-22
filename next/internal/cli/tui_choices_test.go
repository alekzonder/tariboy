package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/config"
)

func selectSetting(t *testing.T, m *workspace, key string) {
	t.Helper()
	p := m.top()
	for i, field := range p.form.def.Fields {
		if field.Key == key {
			p.form.move(p, i)
			return
		}
	}
	t.Fatal(key)
}

func TestTUIPermissionChoices(t *testing.T) {
	for _, cmd := range []string{"agent create", "agent update", "thread create", "thread update"} {
		t.Run(cmd, func(t *testing.T) {
			m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
			m.form(cmd, map[string]string{"harness": "codex", "execution_mode": "session"})
			selectSetting(t, m, "permission_mode")
			p := m.top()
			if !strings.Contains(m.View().Content, "yolo") {
				t.Error("no inline suggestions")
			}
			m.key(tea.KeyPressMsg{Code: tea.KeyF7})
			if m.top() == p || !strings.Contains(m.View().Content, "Full access") {
				t.Fatal("missing permission menu")
			}
			m.key(tea.KeyPressMsg{Code: tea.KeyEscape})
			if p.form.input.Value() != "" {
				t.Fatal("opening choices changed permissions")
			}
			m.key(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
			if p.form.input.Value() != "yolo" {
				t.Fatal("cannot cycle permission")
			}
			selectSetting(t, m, "harness")
			p.form.input.SetValue("claude")
			selectSetting(t, m, "permission_mode")
			m.key(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
			if p.form.input.Value() != "default" {
				t.Fatal("stale harness choices")
			}
		})
	}
}

func TestTUIAgentModeHints(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent create", map[string]string{"harness": "codex"})
	selectSetting(t, m, "permission_mode")
	if !strings.Contains(m.View().Content, "yolo") {
		t.Fatal("missing default session permissions")
	}
	selectSetting(t, m, "execution_mode")
	m.top().form.input.SetValue("exec")
	selectSetting(t, m, "permission_mode")
	if !strings.Contains(m.View().Content, "execution-mode") {
		t.Fatal("missing session prerequisite")
	}
	selectSetting(t, m, "execution_mode")
	m.top().form.input.SetValue("")
	selectSetting(t, m, "permission_mode")
	m.key(tea.KeyPressMsg{Code: tea.KeyF7})
	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.top().form.input.Value() != "yolo" {
		t.Fatal("choice not inserted")
	}
	selectSetting(t, m, "effort")
	if !strings.Contains(m.View().Content, "F7") {
		t.Fatal("missing model discovery hint")
	}
}

func TestTUIInspectChoices(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent update", map[string]string{"harness": "codex", "execution_mode": "session", "cwd": "/project", "model": "small", "image": "basic", "digest": "pinned"})
	selectSetting(t, m, "effort")
	p := m.top()
	opts := p.form.options
	if opts.command != "harness inspect" || opts.params["model"] != "small" || opts.params["mode"] != "session" || opts.params["cwd"] != "/project" {
		t.Fatal(opts)
	}
	m.settingMenu(p, []byte(`{"Fields":{"effort":{"Values":["low","high"]}}}`))
	m.key(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if p.form.input.Value() != "high" {
		t.Fatal("missing model-specific effort")
	}
	selectSetting(t, m, "capabilities")
	if p.form.options.params["ref"] != "pinned" {
		t.Fatal("using mutable image tag")
	}
	m.settingMenu(p, []byte(`{"capabilities":["mail"]}`))
	m.key(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if p.form.input.Value() != `["mail"]` {
		t.Fatal(p.form.input.Value())
	}
}

func TestTUICodexWarning(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent update", map[string]string{"harness": "codex", "execution_mode": "session", "permission_mode": "yolo"})
	selectSetting(t, m, "permission_mode")
	if !strings.Contains(m.View().Content, "Full access") {
		t.Fatal("missing full access warning")
	}
	m.key(tea.KeyPressMsg{Code: tea.KeyF7})
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.top().form.input.Value() != "yolo" {
		t.Fatal("picker did not start on the current mode")
	}
}

func TestTUIOpenCodeMode(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("thread create", map[string]string{"harness": "opencode"})
	selectSetting(t, m, "permission_mode")
	if !strings.Contains(m.View().Content, "ACP mode") || len(m.top().form.options.values) != 0 {
		t.Fatal("guessed ACP permission IDs")
	}
}
