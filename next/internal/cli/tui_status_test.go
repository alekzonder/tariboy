package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIAgentActivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     int
			Method string
			Params struct{ Name, After string }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		var result any = []string{}
		switch q.Method {
		case "core.thread.list":
		case "core.agent.list":
			if q.Params.After == "" {
				result = []map[string]any{{"name": "automatic", "running": true}, {"name": "manual"}, {"name": "offline"}}
			}
		case "core.iteration.list":
			switch q.Params.Name {
			case "automatic":
				result = []core.Iteration{{ID: "a", Status: "completed"}}
			case "manual":
				result = []core.Iteration{{ID: "b", Status: "running"}, {ID: "c", Status: "failed"}}
			default:
				w.WriteHeader(503)
				return
			}
		default:
			t.Error(q.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
	}))
	defer srv.Close()
	rows, err := readSessions(t.Context(), &rpckit.HTTPClient{URL: srv.URL, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.replaceRows(rows)
	view := ansi.Strip(m.sidebar(21))
	for _, line := range []string{"automatic Idle", "manual Working", "offline Unknown"} {
		if !strings.Contains(strings.Join(strings.Fields(view), " "), line) {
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

func TestTUIQueuedRefresh(t *testing.T) {
	m := newWorkspace(t.Context(), options{}, config.Config{}, Builtins(nil))
	m.refreshing = true
	m.Update(tick{})
	if m.refreshAgain {
		t.Fatal("timer queued overlapping refresh")
	}
	m.refresh()
	if !m.refreshAgain {
		t.Fatal("dropped refresh after mutation")
	}
}

func TestTUIThreadTitle(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.CWD, th.Harness = "ABCDEFGH1234", "/work/tariboy", "codex"
	if row := threadRow(th); row.title != "tariboy · ABCDEF" {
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
