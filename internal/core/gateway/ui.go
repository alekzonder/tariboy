package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

// UICatalog publishes only current, approved and supported declarations.
func (g *Gateway) UICatalog() []modulemanifest.UIRegistration {
	g.mu.Lock()
	active := maps.Clone(g.active)
	g.mu.Unlock()
	var catalog []modulemanifest.UIRegistration
	for _, name := range slices.Sorted(maps.Keys(active)) {
		m := active[name]
		if m.revision == "" {
			continue
		}
		ui, err := m.manifest.DecodeUI()
		if err == nil && ui.Version == protocol.UIVersion && g.currentUI(m) {
			catalog = append(catalog, modulemanifest.UIRegistration{Module: name, Revision: m.revision, UI: ui})
		}
	}
	return catalog
}

func (g *Gateway) currentUI(m *module) bool {
	return m.manifest.State.UIActive != nil && m.manifest.State.UIActive() && g.currentService(m)
}

// CallUI resolves the command on the same registration that receives the request.
func (g *Gateway) CallUI(ctx context.Context, q modulemanifest.UIRequest) (protocol.UIResult, error) {
	var zero protocol.UIResult
	g.mu.Lock()
	m := g.active[q.Module]
	g.mu.Unlock()
	if m == nil {
		return zero, unavailable(q.Module)
	}
	ui, err := m.manifest.DecodeUI()
	if err != nil || ui.Version != protocol.UIVersion {
		return zero, api.UserError{Code: "incompatible_ui", Status: 409, Msg: "Unsupported module UI"}
	}
	if m.manifest.State.UIActive == nil {
		return zero, api.UserError{Code: "permission_denied", Status: 403, Msg: "Module UI not approved"}
	}
	if q.Revision != m.revision || !g.currentUI(m) {
		return zero, unavailable(q.Module)
	}
	path, params := uiCommand(ui, q)
	if params == nil || !slices.ContainsFunc(m.commands, func(c dispatch.Command) bool {
		return c.Module == q.Module && c.Path == path && !c.CLIHidden && c.HTTP != nil
	}) {
		return zero, api.UserError{Code: "invalid_param", Status: 400, Msg: "Invalid module UI action or fields"}
	}
	body, err := json.Marshal(map[string]any{"params": params})
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, g.CommandTimeout)
	defer cancel()
	current := func() bool { return ctx.Err() == nil && g.currentUI(m) }
	// Allow space for the envelope around a 64 KiB result.
	status, _, raw, err := g.callCommand(ctx, q.Module, path, body, commandTarget{current: current, maxReply: 65 << 10})
	if err != nil || status != http.StatusOK {
		return zero, unavailable(q.Module)
	}
	fields := protocol.ExactJSONFields(raw, "ok", "result")
	out, err := protocol.DecodeUIResult(fields["result"])
	if err != nil || !json.Valid(raw) || string(fields["ok"]) != "true" {
		return zero, api.UserError{Code: "invalid_ui_result", Status: 502, Msg: "Invalid module UI result"}
	}
	if !current() {
		return zero, unavailable(q.Module)
	}
	return out, nil
}

func uiCommand(ui protocol.UI, q modulemanifest.UIRequest) (string, map[string]string) {
	for _, s := range ui.Screens {
		if s.ID != q.Screen || (s.Slot == protocol.UISlotAgent) != (q.Agent != "") {
			continue
		}
		for _, a := range s.Actions {
			if a.ID == q.Action {
				return a.Command, uiParams(a, q)
			}
		}
	}
	return "", nil
}

func uiParams(a protocol.UIAction, q modulemanifest.UIRequest) map[string]string {
	params := map[string]string{}
	for _, f := range a.Fields {
		value, ok := q.Fields[f.Name]
		if !ok && !f.Required {
			continue
		}
		if !protocol.ValidUIText(value, 4096) {
			return nil
		}
		params[f.Name] = value
	}
	if len(params) != len(q.Fields) {
		return nil
	}
	if q.Agent != "" {
		if !protocol.ValidUIText(q.Agent, 4096) {
			return nil
		}
		params["agent"] = q.Agent
	}
	return params
}
