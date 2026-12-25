package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func operationWorkspace(t *testing.T) *workspace {
	t.Helper()
	var reg rpckit.Registry
	reg.SetFallback(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "daemon.discover":
			return json.RawMessage(`{
				"methods":[{"name":"counter.messages.count"}],
				"commands":[{"path":["counter","count"],"method":"counter.messages.count",
					"definition":{"path":"counter.count","model":"operation","summary":"Count steps"}}]
			}`), nil
		case "core.agent.list":
			return []map[string]string{{"name": "alice", "image": "basic@sha256:" + strings.Repeat("a", 64)}}, nil
		case "daemon.operation.start":
			return json.RawMessage(`{"operation_id":42}`), nil
		case "daemon.operation.inspect", "daemon.operation.logs":
			if !strings.Contains(string(params), `"id":42`) {
				t.Errorf("wrong operation %s", params)
			}
			if method == "daemon.operation.logs" {
				return json.RawMessage(`[{"operation_id":42,"seq":1,"time":"2026-01-01T00:00:00Z","level":"INFO","message":"Counting steps"}]`), nil
			}
			return json.RawMessage(`{"id":42,"created":"2026-01-01T00:00:00Z","status":"succeeded","seq":1,"result":{"name":"basic","digest":"abcdef"}}`), nil
		}
		t.Error("unexpected request", method)
		return nil, context.Canceled
	})
	srv := httptest.NewServer(withCoreContract(&reg))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	t.Setenv("TARIBOY_RUNTIME_DIR", t.TempDir())
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	m := navModel(t)
	m.opts = options{config: []string{"--access-mode=local", "--listen=" + srv.Listener.Addr().String()}}
	return m
}

func TestTUIEmptyImage(t *testing.T) {
	for i, key := range []string{"image build", "image pull"} {
		t.Run(key, func(t *testing.T) {
			m := operationWorkspace(t)
			m.form("agent create", nil)
			agent := m.top()
			typeKeys(m, "alice")
			selectSetting(t, m, "image")
			m.settingMenu(agent, []byte(`[]`))
			if items := m.top().items; len(items) != 2 || items[0].label != "Build image" || items[1].label != "Pull image" {
				t.Fatal(m.View().Content)
			}
			m.choose(m.top(), i)
			p := m.top()
			if p.form == nil || p.form.key != key {
				t.Fatal(m.View().Content)
			}
			if key == "image build" {
				typeKeys(m, ".")
				p.form.values["name"] = "basic"
			} else {
				typeKeys(m, "example.org/basic:latest")
			}
			check := m.submit(p)().(apply)()
			if check == nil || !strings.Contains(m.View().Content, "#42") {
				t.Fatal(m.View().Content)
			}
			check().(apply)()
			if m.top() != agent || agent.form.values["name"] != "alice" || agent.form.input.Value() != "basic@sha256:abcdef" {
				t.Fatal(m.View().Content)
			}
		})
	}
}

func TestTUIEmptyImageLateResult(t *testing.T) {
	m := operationWorkspace(t)
	m.form("agent create", nil)
	selectSetting(t, m, "image")
	agent := m.top()
	check := m.operationReceipt("image build", []byte(`{"operation_id":42}`))
	m.back()
	typeKeys(m, "replacement")
	check().(apply)()
	if m.top() != agent || agent.form.input.Value() != "replacement" {
		t.Fatal("late image lookup changed the active form")
	}

	check = m.operationReceipt("image pull", []byte(`{"operation_id":42}`))
	m.choose(m.top(), 1)().(apply)()
	logs := m.top()
	check().(apply)()
	if m.top() != logs || agent.form.input.Value() != "basic@sha256:abcdef" {
		t.Fatal("image must be set without closing the log page")
	}
}

func TestTUIOperationReceipt(t *testing.T) {
	m := operationWorkspace(t)
	cfg, err := m.opts.loadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	dynamic, err := remote.DiscoverSDK(t.Context(), cfg, "counter")
	if err != nil {
		t.Fatal(err)
	}
	m.commands["counter count"] = dynamic["counter count"]
	m.form("counter count", nil)
	m.submit(m.top())().(apply)()
	receipt := m.top()
	if len(receipt.items) != 2 || !strings.Contains(receipt.title, "#42") || receipt.items[0].label != "View status" || receipt.items[1].label != "View logs" {
		t.Fatal(m.View().Content)
	}
	for i, want := range []string{"succeeded", "Counting steps"} {
		m.choose(receipt, i)().(apply)()
		if !strings.Contains(m.View().Content, want) {
			t.Fatal(m.View().Content)
		}
		pressKey(m, tea.KeyEscape)
	}
}

func TestTUIOperationReceiptEmptyLogs(t *testing.T) {
	m := navModel(t)
	m.result("operation logs", nil)
	if !strings.Contains(m.View().Content, "No log entries") {
		t.Fatal("empty operation logs look like a blank page")
	}
}

func TestTUIResultWidth(t *testing.T) {
	m := operationWorkspace(t)
	for _, width := range []int{80, 180} {
		m.resize(width, 24)
		m.form("agent list", nil)
		m.submit(m.top())().(apply)()
		text := m.top().text.GetContent()
		if !strings.Contains(text, strings.Repeat("a", 64)) || strings.Contains(text, "NAME") != (width == 180) {
			t.Fatal(width, text)
		}
	}
}
