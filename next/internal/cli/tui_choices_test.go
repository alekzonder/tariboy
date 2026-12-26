package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
)

func selectSetting(t *testing.T, m *workspace, key string) {
	t.Helper()
	p := m.top()
	for _, field := range p.form.fields {
		if field.Key == key {
			p.form.focusField(p, key)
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
			if p.form.options.command != "harness inspect" || len(p.form.options.values) != 0 {
				t.Fatal("expected live permission lookup")
			}
			m.settingMenu(p, []byte(`{"Fields":{"permission_mode":{"Values":["default","ask","auto-review","full-access"]}}}`))
			if m.top() == p || !strings.Contains(m.View().Content, "Full access") {
				t.Fatal("missing permission menu")
			}
			if !strings.Contains(m.View().Content, "Ask for approval") {
				t.Fatal("wrong session permission choices")
			}
			m.key(tea.KeyPressMsg{Code: tea.KeyEscape})
			if p.form.input.Value() != "" {
				t.Fatal("opening choices changed permissions")
			}
			m.settingMenu(p, []byte(`{"Fields":{"permission_mode":{"Values":["default"]}}}`))
			if len(m.top().items) != 1 {
				t.Fatal("unverified choices offered")
			}
			m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
			if p.form.input.Value() != "default" {
				t.Fatal("explicit default not selected")
			}
		})
	}
}

func TestTUIAgentModeHints(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("agent create", map[string]string{"harness": "codex"})
	selectSetting(t, m, "permission_mode")
	if m.top().form.options.params["mode"] != "session" {
		t.Fatal("missing default session permissions")
	}
	selectSetting(t, m, "execution_mode")
	m.top().form.input.SetValue("exec")
	selectSetting(t, m, "permission_mode")
	if m.top().form.options.params["mode"] != "exec" {
		t.Fatal("missing exec permissions")
	}
	selectSetting(t, m, "execution_mode")
	m.top().form.input.SetValue("")
	selectSetting(t, m, "permission_mode")
	m.settingMenu(m.top(), []byte(`{"Fields":{"permission_mode":{"Values":["default","read-only"]}}}`))
	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.top().form.input.Value() != "read-only" {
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
	m.form("agent update", map[string]string{"harness": "codex", "execution_mode": "session", "permission_mode": "full-access"})
	selectSetting(t, m, "permission_mode")
	if !strings.Contains(m.View().Content, "Full access") {
		t.Fatal("missing full access warning")
	}
	m.settingMenu(m.top(), []byte(`{"Fields":{"permission_mode":{"Values":["default","full-access"]}}}`))
	m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.top().form.input.Value() != "full-access" {
		t.Fatal("picker did not start on the current mode")
	}
}

func TestTUIOpenCodeMode(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.form("thread create", map[string]string{"harness": "opencode"})
	selectSetting(t, m, "permission_mode")
	m.settingMenu(m.top(), []byte(`{"Fields":{"permission_mode":{"Values":["default","build"]}}}`))
	if len(m.top().items) != 1 || !strings.Contains(m.top().items[0].label, "Default") {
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
	if view := m.View().Content; !strings.Contains(view, "Session (default)") || !strings.Contains(view, "8/13") {
		t.Fatal(view)
	}
	selectSetting(t, m, "interval_seconds")
	typeKeys(m, "-1")
	for _, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "Run interval") && !strings.Contains(line, "-1") {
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

func TestTUICompactCreation(t *testing.T) {
	for _, cmd := range []string{"agent create", "thread create"} {
		m := navModel(t)
		m.form(cmd, map[string]string{"harness": "codex"})
		p := m.top()
		view := m.View().Content
		for _, label := range []string{"Directory", "▸ Model", "▸ Access", "Native default", p.form.action()} {
			if !strings.Contains(view, label) {
				t.Fatalf("%s missing %s\n%s", cmd, label, view)
			}
		}
		if strings.Contains(view, "Effort") {
			t.Fatal(view)
		}
		typeKeys(m, "/effort")
		pressKey(m, tea.KeyEnter)
		typeKeys(m, "high")
		pressKey(m, tea.KeyUp)
		pressKey(m, tea.KeyUp)
		pressKey(m, tea.KeyEnter)
		if !p.form.changed(p) || p.form.values["effort"] != "high" || strings.Contains(m.View().Content, "Effort") {
			t.Fatal(m.View().Content)
		}
		m.Update(tea.PasteMsg{Content: "ignored"})
		for y, line := range strings.Split(m.View().Content, "\n") {
			if strings.Contains(line, "▸ Model") {
				m.click(40, y)
				break
			}
		}
		if !strings.Contains(m.View().Content, "high") || p.form.values[""] != "" {
			t.Fatal(m.View().Content)
		}
	}
}

func TestTUIEffectiveDefaults(t *testing.T) {
	m := navModel(t)
	m.form("agent create", map[string]string{"harness": "codex"})
	p := m.top()
	for key, want := range map[string]string{"execution-mode": "session", "session-policy": "fresh"} {
		typeKeys(m, "/"+key)
		pressKey(m, tea.KeyEnter)
		pressKey(m, tea.KeyEnter)
		menu := m.top()
		if menu == p || !strings.Contains(strings.ToLower(menu.items[menu.cursor].label), want) {
			t.Fatalf("%s: %s", key, m.View().Content)
		}
		pressKey(m, tea.KeyEnter)
		if p.form.input.Value() != "" || p.form.changed(p) {
			t.Fatal("accepting default pinned it")
		}
	}
}

func TestTUISettingsFeedback(t *testing.T) {
	m := navModel(t)
	m.form("agent update", map[string]string{"name": "atlas", "harness": "codex"})
	p := m.top()
	if p.form.def.Fields[p.cursor].Key != "model" {
		t.Fatal(m.View().Content)
	}
	typeKeys(m, "/timeout")
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "abc")
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyEnd)
	pressKey(m, tea.KeyEnter)
	view := m.View().Content
	if p.form.def.Fields[p.cursor].Key != "timeout_seconds" || !strings.Contains(view, "whole seconds") || strings.Contains(view, "timeout-seconds") || m.notice != "" {
		t.Fatal(view)
	}
}

func TestTUIBoundThreadSettings(t *testing.T) {
	s := newThreadFixture(t)
	s.seed(t)
	m := s.workspace(t)
	m.form("thread update", map[string]string{"id": "abc", "run_id": "run", "session_id": "sess", "harness": "codex", "cwd": "/old", "model": ""})
	p := m.top()
	if strings.Contains(strings.ToLower(m.View().Content), "unload") {
		t.Fatal(m.View().Content)
	}
	selectSetting(t, m, "cwd")
	p.form.input.SetValue("/new")
	if !strings.Contains(m.View().Content, "new thread") {
		t.Fatal(m.View().Content)
	}
	m.submit(p)
	if !m.top().confirm || !strings.Contains(m.View().Content, "Create with these settings") {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyDown)
	threadKeys(m, tea.KeyEnter)
	if f := m.top().form; f.values["model"] != "" || f.values["permission_mode"] != "" || f.changed(m.top()) {
		t.Fatal("prefill overwritten", f.values)
	}
	if readThreadPreferences(t, s.cfg).Harnesses["codex"].PermissionMode != "full-access" {
		t.Fatal("prefill saved")
	}
	if m.busy || m.top().form.key != "thread create" || m.top().form.values["cwd"] != "/new" || m.top().form.values["id"] != "" {
		t.Fatal("incorrect new thread defaults")
	}
}

func TestTUIPermissionDetails(t *testing.T) {
	for _, name := range []string{"codex", "claude"} {
		m := navModel(t)
		m.form("thread create", map[string]string{"harness": name})
		selectSetting(t, m, "permission_mode")
		m.settingMenu(m.top(), []byte(`{"Fields":{"permission_mode":{"Values":["default","read-only","ask","deny","auto-review","accept-edits","full-access"]}}}`))
		for _, item := range m.top().items {
			if item.detail == "" {
				t.Errorf("missing explanation for %s / %s", name, item.label)
			}
		}
	}
}

func TestTUIAccessSummary(t *testing.T) {
	m := navModel(t)
	m.form("thread update", map[string]string{"id": "abc", "harness": "claude", "permission_mode": "accept-edits"})
	if view := m.View().Content; !strings.Contains(view, "Allow edits") || strings.Contains(view, "accept-edits") {
		t.Fatal(view)
	}
	m.form("agent create", map[string]string{"harness": "codex"})
	selectSetting(t, m, "execution_mode")
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyHome)
	pressKey(m, tea.KeyEnter)
	if view := m.View().Content; !strings.Contains(view, "Choose a permission mode") {
		t.Fatal(view)
	}
}

func TestTUIThreadConfirmationTarget(t *testing.T) {
	m := navModel(t)
	m.sessions = []sessionRow{{target: target{"thread", "12345678abc"}, title: "Original"}}
	m.form("thread remove", map[string]string{"id": "12345678abc"})
	if view := m.View().Content; !strings.Contains(view, "Original · 12345678") {
		t.Fatal(view)
	}
}

func TestTUIChangedImageGrants(t *testing.T) {
	m := navModel(t)
	m.form("agent update", map[string]string{"name": "atlas", "image": "old", "capabilities": `["mail"]`})
	p := m.top()
	selectSetting(t, m, "image")
	p.form.input.SetValue("new")
	selectSetting(t, m, "capabilities")
	m.settingMenu(p, []byte(`{"capabilities":["mail","tools"]}`))
	pressKey(m, tea.KeyEnd)
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyEnd)
	def := m.commands["agent update"].Definition
	args := formArgs(def, p.form.initial, p.form.values)
	if !strings.Contains(strings.Join(args, " "), `--capability=["mail"]`) {
		t.Fatalf("omitting the selected subset grants all: %s", args)
	}
}

func TestTUISettingsFollowSessionState(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Harness, th.RunID, th.Status = "t", "codex", "r", "starting"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(target{"thread", "t"})
	m.settings()
	p := m.top()
	selectSetting(t, m, "model")
	p.form.input.SetValue("gpt-test")
	if m.submit(p) != nil || m.top() != p || m.busy || !strings.Contains(p.form.problem, "Wait") {
		t.Fatal("offered unload while starting")
	}
	th.RunID, th.Status = "", "failed"
	m.replaceRows([]sessionRow{threadRow(th)})
	if m.submit(p) == nil || !m.busy || m.top() != p {
		t.Fatal("failed launch still required unload")
	}
}
