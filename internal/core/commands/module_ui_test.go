package commands

import (
	"context"
	"maps"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type testUI struct{ calls int }

func (*testUI) UICatalog() []modulemanifest.UIRegistration {
	screen := protocol.UIScreen{
		ID: "info", Slot: "agent", Title: "Info",
		Actions: []protocol.UIAction{{ID: "show", Label: "Show", Command: "demo.show", Fields: []protocol.UIField{{Name: "key", Label: "Key"}}}},
	}
	return []modulemanifest.UIRegistration{{
		Module: "demo", Revision: "v1", UI: protocol.UI{Version: 1, Screens: []protocol.UIScreen{screen}},
	}}
}

func (u *testUI) CallUI(_ context.Context, q modulemanifest.UIRequest) (protocol.UIResult, error) {
	u.calls++
	if q.Module != "demo" || q.Revision != "v1" || q.Screen != "info" || q.Action != "show" || q.Agent != "smoke" || q.Fields["key"] != "value" {
		return protocol.UIResult{}, api.UserError{Code: "permission_denied", Status: 403}
	}
	return protocol.UIResult{Message: "ok"}, nil
}

func uiBody() registry.Params {
	return registry.Params{"module": "demo", "revision": "v1", "screen": "info", "action": "show", "agent": "smoke", "fields": map[string]any{"key": "value"}}
}

func uiContext(t *testing.T) *dispatch.Ctx {
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest", HarnessType: "stub"}); err != nil {
		t.Fatal(err)
	}
	return c
}

func init() {
	typedCallSets["module-ui"] = func(t *testing.T) (*dispatch.Ctx, []typedCall) {
		c := uiContext(t)
		c.ModuleUI = &testUI{}
		return c, []typedCall{
			{"GET", "/api/module-ui", "/api/module-ui", nil},
			{"POST", "/api/module-ui/actions", "/api/module-ui/actions", uiBody()},
		}
	}
}

func TestModuleUI(t *testing.T) {
	t.Parallel()
	c := uiContext(t)
	ui := &testUI{}
	c.ModuleUI = ui
	call := h(t, "module.ui-action")
	for _, bad := range []registry.Params{
		{"route": "/api/agents"}, {"command": "other"}, {"module": false},
		{"agent": "unknown"}, {"agent": ""}, {"fields": []any{}},
		{"fields": map[string]any{"key": 42}}, {"fields": map[string]any{"key": nil}},
	} {
		body := uiBody()
		maps.Copy(body, bad)
		if _, err := call(c, body); err == nil || ui.calls != 0 {
			t.Fatalf("forwarded invalid %v: %v", bad, err)
		}
	}
	body := uiBody()
	body["revision"] = "stale"
	_, err := call(c, body)
	if e, ok := err.(api.UserError); !ok || e.Code != "permission_denied" || e.Status != 403 || ui.calls != 1 {
		t.Fatalf("error %v, calls %d", err, ui.calls)
	}
	if out, err := call(c, uiBody()); err != nil || out.(protocol.UIResult).Message != "ok" || ui.calls != 2 {
		t.Fatalf("valid action returned %v, %v, calls %d", out, err, ui.calls)
	}
}
