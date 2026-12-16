package commands

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/harness"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func init() {
	typedCallSets["modules"] = modulesTypedCalls
	typedCallSets["modules-running"] = runningModuleTypedCalls
}

// modulesTypedCalls serves the module, harness and secret responses from the
// golden fixture. Quiet covers the null types, channels and log lines; ghost
// covers the missing log; bare covers the empty secret list.
func modulesTypedCalls(t *testing.T) (*dispatch.Ctx, []typedCall) {
	f := newModulesMiscFixture(t)
	f.c.CommandSets = func() []modulemanifest.CommandSet {
		return []modulemanifest.CommandSet{{Name: "weather", Groups: []modproto.Group{{Path: "sky", Summary: "Weather"}}, Commands: []modproto.Command{{
			Path: "sky.now", Summary: "Forecast", HTTP: &modproto.HTTPRoute{Method: "GET", Path: "/api/sky"}, ResultSchema: map[string]any{"$ref": "#/components/schemas/Weather"},
		}}}}
	}
	return f.c, []typedCall{
		{"GET", "/api/modules", "/api/modules", nil},
		{"GET", "/api/modules/{name}", "/api/modules/echo", nil},
		{"GET", "/api/modules/{name}", "/api/modules/quiet", nil},
		{"GET", "/api/module-contributions", "/api/module-contributions", nil},
		{"GET", "/api/modules/{name}/logs", "/api/modules/echo/logs?tail=2", nil},
		{"GET", "/api/modules/{name}/logs", "/api/modules/quiet/logs", nil},
		{"GET", "/api/modules/{name}/logs", "/api/modules/ghost/logs", nil},
		{"POST", "/api/modules/{name}/restart", "/api/modules/echo/restart", nil},
		{"POST", "/api/modules/{name}/disable", "/api/modules/echo/disable", nil},
		{"POST", "/api/modules/{name}/enable", "/api/modules/echo/enable", nil},
		{"DELETE", "/api/modules/{name}", "/api/modules/quiet", nil},
		{"POST", "/api/modules", "/api/modules", map[string]any{"path": f.widgetSrc}},
		{"GET", "/api/harnesses/{type}/models", "/api/harnesses/claude/models", nil},
		{"GET", "/api/harnesses/{type}/models", "/api/harnesses/stub/models", nil},
		{"GET", "/api/harnesses/codex/approval-mode", "/api/harnesses/codex/approval-mode", nil},
		{"POST", "/api/harnesses/codex/approval-mode", "/api/harnesses/codex/approval-mode", map[string]any{"mode": harness.CodexApprovalApproveForMe}},
		{"POST", "/api/agents/{name}/secrets", "/api/agents/smoke/secrets", map[string]any{"key": "TOKEN", "value": "v"}},
		{"GET", "/api/agents/{name}/secrets", "/api/agents/smoke/secrets", nil},
		{"GET", "/api/agents/{name}/secrets", "/api/agents/bare/secrets", nil},
		{"DELETE", "/api/agents/{name}/secrets", "/api/agents/smoke/secrets?key=TOKEN", nil},
	}
}

// runningModuleTypedCalls serves module.routes and module.action, which need
// a running module, from a fake host. Echo answers a routes object, a status
// result and a bind response without result; silent answers an empty routes
// body (null) and a scalar result.
func runningModuleTypedCalls(t *testing.T) (*dispatch.Ctx, []typedCall) {
	c, _, _ := ctxWithStore(t)
	c.ModuleHost = &fakeModules{
		routesFn: func(name string) (map[string]any, error) {
			if name == "silent" {
				return nil, nil
			}
			return map[string]any{"routes": map[string]any{"c1": "chat:orders"}, "has_token": true}, nil
		},
		actionFn: func(name string, body map[string]any) (map[string]any, error) {
			switch {
			case name == "silent":
				return map[string]any{"result": "done"}, nil
			case body["action"] == "status":
				return map[string]any{"result": map[string]any{"connected": true}}, nil
			}
			return map[string]any{"ok": true, "subscriptions": []any{"chat:in"}}, nil
		},
	}
	return c, []typedCall{
		{"GET", "/api/modules/{name}/routes", "/api/modules/echo/routes", nil},
		{"GET", "/api/modules/{name}/routes", "/api/modules/silent/routes", nil},
		{"POST", "/api/modules/{name}/action", "/api/modules/echo/action", map[string]any{"action": "status"}},
		{"POST", "/api/modules/{name}/action", "/api/modules/echo/action", map[string]any{"action": "bind", "data": `{"chat":"c1"}`}},
		{"POST", "/api/modules/{name}/action", "/api/modules/silent/action", map[string]any{"action": "ping"}},
	}
}
