package commands

import (
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func moduleUIList() dispatch.Command {
	return registry.WithResult[[]modulemanifest.UIRegistration](dispatch.Command{
		Path: "module.ui-list", Summary: "List approved module screens", CLIHidden: true,
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/module-ui"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			if len(p.Params) > 0 {
				return nil, invalidUIParams()
			}
			if c.ModuleUI != nil {
				if list := c.ModuleUI.UICatalog(); list != nil {
					return list, nil
				}
			}
			return []modulemanifest.UIRegistration{}, nil
		},
	})
}

func moduleUIAction() dispatch.Command {
	return registry.WithResult[protocol.UIResult](dispatch.Command{
		Path: "module.ui-action", Summary: "Run a declared module screen action", CLIHidden: true,
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/module-ui/actions"},
		Args: []registry.Arg{
			{Name: "module", Type: registry.String, Required: true, Help: "module name"},
			{Name: "revision", Type: registry.String, Required: true, Help: "registration revision"},
			{Name: "screen", Type: registry.String, Required: true, Help: "screen ID"},
			{Name: "action", Type: registry.String, Required: true, Help: "action ID"},
			{Name: "agent", Type: registry.String, Help: "selected agent"},
			{Name: "fields", Type: registry.JSONObject, Help: "form values", Schema: map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}},
		},
		Handler: callModuleUI,
	})
}

func invalidUIParams() error {
	return api.UserError{Code: "invalid_param", Status: 400, Msg: "Invalid module UI parameters"}
}

func callModuleUI(c *dispatch.Ctx, p registry.Request) (any, error) {
	for key := range p.Params {
		switch key {
		case "module", "revision", "screen", "action", "agent":
			if p.Trimmed(key) == "" {
				return nil, invalidUIParams()
			}
		case "fields":
		default:
			return nil, invalidUIParams()
		}
	}
	q := modulemanifest.UIRequest{Module: p.String("module"), Revision: p.String("revision"), Screen: p.String("screen"), Action: p.String("action"), Agent: p.String("agent")}
	if p.Has("fields") {
		if err := p.Decode("fields", &q.Fields); err != nil {
			return nil, invalidUIParams()
		}
		for _, value := range q.Fields {
			if !protocol.ValidUIText(value, 4096) {
				return nil, invalidUIParams()
			}
		}
	}
	if q.Agent != "" {
		if _, err := getAgent(c, q.Agent); err != nil {
			return nil, err
		}
	}
	if c.ModuleUI == nil {
		return nil, api.UserError{Code: "module_unavailable", Status: 503, Msg: "Module UI unavailable"}
	}
	return c.ModuleUI.CallUI(p.Ctx, q)
}
