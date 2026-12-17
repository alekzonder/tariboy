package commands

import (
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/shim"
)

func agentScreen() dispatch.Command {
	return registry.WithResult[AgentScreenResult](dispatch.Command{
		Path:    "agent.screen",
		Summary: "Capture the interactive screen (tmux capture-pane)",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/screen"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			out, err := c.Control.Screen(p.String("name"))
			if err != nil {
				return nil, api.UserError{Code: "screen_failed", Msg: err.Error()}
			}
			return AgentScreenResult{Screen: out}, nil
		},
	})
}

func agentSendKeys() dispatch.Command {
	return registry.WithResult[AgentSendKeysResult](dispatch.Command{
		Path:    "agent.send-keys",
		Summary: "Send keys into the interactive session (raw items, or a line+Enter)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "keys", Type: registry.String, Help: "line to send (a trailing Enter is added)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/send-keys"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			name := p.String("name")
			// The web UI sends raw per-keystroke items ({text}|{key}), transmitted
			// with NO trailing Enter. The CLI still sends a single `keys` line,
			// which keeps the legacy line+Enter behavior.
			if items, ok := parseKeyItems(p.Params["items"]); ok {
				if err := c.Control.SendKeysItems(name, items); err != nil {
					return nil, api.UserError{Code: "send_keys_failed", Msg: err.Error()}
				}
				return AgentSendKeysResult{Name: name, Sent: len(items)}, nil
			}
			if err := c.Control.SendKeys(name, p.String("keys")); err != nil {
				return nil, api.UserError{Code: "send_keys_failed", Msg: err.Error()}
			}
			return AgentSendKeysResult{Name: name, Sent: true}, nil
		},
	})
}

// parseKeyItems decodes a JSON `items` array (already decoded into
// registry.Params as []any of {text|key} objects) into []shim.KeyItem. Returns
// ok=false when the field is absent, not an array, or yields no valid items.
func parseKeyItems(v any) ([]shim.KeyItem, bool) {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil, false
	}
	out := make([]shim.KeyItem, 0, len(arr))
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		it := shim.KeyItem{}
		if t, ok := m["text"].(string); ok {
			it.Text = t
		}
		if k, ok := m["key"].(string); ok {
			it.Key = k
		}
		if it.Text != "" || it.Key != "" {
			out = append(out, it)
		}
	}
	return out, len(out) > 0
}
