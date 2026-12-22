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

func TestTUIDestructiveForms(t *testing.T) {
	for key, field := range map[string]string{"agent remove": "name", "thread remove": "id", "agent session reset": "name"} {
		t.Run(key, func(t *testing.T) {
			m := navModel(t)
			m.form(key, map[string]string{field: "atlas"})
			if !m.top().confirm || m.top().cursor != 0 || !strings.Contains(m.View().Content, "atlas") {
				t.Fatal("missing confirmation for atlas")
			}
			pressKey(m, 's', tea.ModCtrl)
			pressKey(m, tea.KeyEnter)
			if m.busy || m.top() != nil {
				t.Fatal("did not cancel")
			}
			m.form(key, nil)
			typeKeys(m, "atlas")
			pressKey(m, 's', tea.ModCtrl)
			if m.busy || m.top().confirm {
				t.Fatal("save shortcut enabled")
			}
			pressKey(m, tea.KeyEnter)
			pressKey(m, tea.KeyEnd)
			pressKey(m, tea.KeyEnter)
			if !m.top().confirm {
				t.Fatal("missing confirmation")
			}
			pressKey(m, tea.KeyDown)
			if pressKey(m, tea.KeyEnter) == nil || !m.busy {
				t.Fatal("did not dispatch")
			}
		})
	}
}

func TestTUIContextForm(t *testing.T) {
	m := navModel(t)
	m.form("agent update", map[string]string{"name": "atlas", "interactive": "true"})
	p := m.top()
	for _, field := range p.form.def.Fields {
		if field.Key == "name" || field.Key == "interactive" {
			t.Fatal(field.Key)
		}
	}
	if !strings.Contains(p.title, "atlas") {
		t.Fatal(p.title)
	}
	selectSetting(t, m, "prompt")
	typeKeys(m, "review")
	if !strings.Contains(m.View().Content, "1 changed") {
		t.Fatal(m.View().Content)
	}
}

func TestTUILoadedSettings(t *testing.T) {
	m := navModel(t)
	m.form("thread update", map[string]string{"id": "abc", "run_id": "run", "session_id": "session"})
	p := m.top()
	selectSetting(t, m, "harness_options")
	p.form.input.SetValue("{")
	if !strings.Contains(m.View().Content, "JSON") || m.submit(p) != nil || m.busy {
		t.Fatal("invalid options accepted")
	}
	p.form.input.SetValue("{}")
	m.submit(p)
	if !m.top().confirm || !strings.Contains(m.View().Content, "Unload and apply") {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyEscape)
	if m.top() != p || p.form.input.Value() != "{}" {
		t.Fatal("lost edits")
	}
	p.form.input.SetValue("")
	selectSetting(t, m, "title")
	typeKeys(m, "Title")
	if m.submit(p) == nil || !m.busy {
		t.Fatal("rename required unload")
	}
}

func TestTUICompactSettings(t *testing.T) {
	m := navModel(t)
	m.resize(63, 18)
	m.form("agent create", map[string]string{"harness": "codex"})
	p := m.top()
	selectSetting(t, m, "execution_mode")
	if view := m.View().Content; !strings.Contains(view, "session (default)") || !strings.Contains(view, "8/13") {
		t.Fatal(view)
	}
	selectSetting(t, m, "interval_seconds")
	typeKeys(m, "-1")
	for _, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "interval-seconds") && !strings.Contains(line, "-1") {
			t.Fatal("short edit moved away from its label")
		}
	}
	if !strings.Contains(m.View().Content, "whole seconds") {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyEscape)
	selectSetting(t, m, "image")
	m.settingMenu(p, []byte(`[{"name":"sample","tags":["latest"],"digest":"0123456789abcdef"}]`))
	pressKey(m, tea.KeyEnter)
	if p.form.input.Value() != "sample@sha256:0123456789abcdef" || !strings.Contains(m.View().Content, "sample:latest") {
		t.Fatal(m.View().Content)
	}
}

func TestNewAgentGrantsDefaultToImage(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent create", map[string]string{"image": "basic", "harness": "codex"})
	selectSetting(t, m, "capabilities")
	p := m.top()
	m.settingMenu(p, []byte(`{"capabilities":["mail"]}`))
	pressKey(m, tea.KeyEnter)
	if p.form.input.Value() != "[]" {
		t.Fatal(p.form.input.Value())
	}
}
