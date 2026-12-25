package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIAgentActivity(t *testing.T) {
	var page api.CoreAgentActivityResult
	if err := json.Unmarshal([]byte(`{"items":[
		{"agent":{"name":"automatic","running":true},"latest":{"started_at":"2026-01-01T00:00:00Z","id":"a","status":"completed"}},
		{"agent":{"name":"manual"},"latest":{"started_at":"2026-01-01T00:00:00Z","id":"b","status":"running"}},
		{"agent":{"name":"offline"},"latest":{"started_at":"2026-01-01T00:00:00Z","status":"unavailable"}}
	]}`), &page); err != nil {
		t.Fatal(err)
	}
	rows, err := activityRows(t.Context(), api.CoreAgentClient{}, page)
	if err != nil {
		t.Fatal(err)
	}
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.replaceRows(rows)
	view := ansi.Strip(m.sidebar(21))
	for _, line := range []string{"automatic 0 › Idle", "manual 0 › Working", "offline 0 › Unknown"} {
		if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(view, "│", "")), " "), line) {
			t.Errorf("want %q in %s", line, view)
		}
	}
	m.open(target{"agent", "automatic"})
	if !strings.Contains(ansi.Strip(m.conversation()), "Auto on") {
		t.Fatal("missing separate automatic mode")
	}
}

func TestTUIThreadActivity(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	var th core.Thread
	th.ID = "t"
	th.Title = strings.Repeat("界", 32)
	for status, label := range map[string]string{"new": "Idle", "ready": "Idle", "unloaded": "Idle", "generating": "Working", "starting": "Starting", "cancelling": "Stopping", "permission": "Approve", "uncertain": "Unknown", "lost": "Lost"} {
		th.Status = status
		m.sessions = []sessionRow{threadRow(th)}
		view := m.sidebar(21)
		if !strings.Contains(view, label) || lipgloss.Width(view) > 21 {
			t.Errorf("%s want %s: %s", status, label, view)
		}
	}
}

func TestTUIBackgroundCompletion(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	var th core.Thread
	th.ID = "a"
	th.Status = "generating"
	m.replaceRows([]sessionRow{threadRow(th)})
	th.Status = "ready"
	th.Reason = "completed"
	for range 2 {
		m.replaceRows([]sessionRow{threadRow(th)})
	}
	if !strings.Contains(m.sidebar(21), "Done") {
		t.Fatal("completion disappeared before opening")
	}
	m.open(target{"thread", "a"})
	if !strings.Contains(m.sidebar(21), "Idle") {
		t.Fatal("completion not cleared on open")
	}
}

func TestTUIAgentCompletion(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	s := sessionRow{target: target{"agent", "a"}, title: "a", settings: core.Agent{}, status: "Idle"}
	m.replaceRows([]sessionRow{s})
	s.latest = core.Iteration{ID: "first", Status: "completed"}
	m.replaceRows([]sessionRow{s})
	if !strings.Contains(m.sidebar(21), "Done") {
		t.Fatal("missed short background run")
	}
	m.open(s.target)
	if !strings.Contains(m.sidebar(21), "Idle") {
		t.Fatal("failed to clear completion")
	}
	for _, tc := range []struct{ status, reason, want string }{
		{"failed", "", "Failed"}, {"canceled", "", "Stopped"}, {"timeout", "", "Timeout"}, {"running", "canceled", "Stopping"},
	} {
		if got := agentActivity(core.Agent{}, core.Iteration{Status: tc.status, Reason: tc.reason}); got != tc.want {
			t.Error(tc, got)
		}
	}
}

func TestTUIBusySend(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	var th core.Thread
	th.ID, th.Status = "t", "new"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(target{"thread", "t"})
	m.input.SetValue("hello")
	if m.send() == nil || !strings.Contains(m.sidebar(21), "Sending") {
		t.Fatal("idle during message delivery")
	}
}

func TestTUIStaleLists(t *testing.T) {
	m := navModel(t)
	m.refresh()
	m.refresh()
	m.receiveLists(listUpdate{epoch: m.listEpoch - 1, data: []sessionRow{{title: "stale"}}})
	if len(m.sessions) != 0 {
		t.Fatal("applied stale snapshot")
	}
}

func TestTUIThreadTitle(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Harness = "ABCDEFGH1234", "/work/tariboy", "codex"
	if row := threadRow(th); row.title != "tariboy · ABCDEF" {
		t.Fatal(row.title)
	}
	th.ID = "thread_01234567-89ab-4cde-8123-456789abcdef"
	if row := threadRow(th); row.title != "tariboy · 012345" {
		t.Fatal(row.title)
	}
	th.NativeTitle = "Native title"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(target{"thread", th.ID})
	m.input.SetValue("draft")
	m.filter = "native"
	if len(m.filtered()) != 1 || !strings.Contains(m.conversation(), "Native title") {
		t.Fatal("native title not displayed")
	}
	m.settings()
	if title := m.top().form.values["title"]; title != "" {
		t.Fatalf("copied native title to override: %q", title)
	}
	m.pages = nil
	th.Title = "Manual"
	th.NativeTitle = "Changed"
	m.filter = th.ID
	m.replaceRows([]sessionRow{threadRow(th)})
	if len(m.filtered()) != 1 || m.current().title != "Manual" || m.input.Value() != "draft" {
		t.Fatal("rename lost selection or draft")
	}
	th.Title = ""
	if row := threadRow(th); row.title != "Changed" {
		t.Fatal(row.title)
	}
}
