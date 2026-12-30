package transport

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/moduleproto/moduleconfig"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type moduleSettingsResult struct {
	Instance string                `json:"instance"`
	Modules  []core.ModuleSettings `json:"modules"`
}
type configureModuleParams struct {
	Instance string            `json:"instance"`
	Name     string            `json:"name"`
	Revision string            `json:"revision"`
	Changes  map[string]string `json:"changes"`
}

func (s *Settings) moduleSettings(ctx context.Context, _ struct{}) (moduleSettingsResult, error) {
	var out moduleSettingsResult
	if err := s.authorize(ctx); err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorize(ctx); err != nil {
		return out, err
	}
	list, err := s.Runtime.Modules.List(ctx)
	if err != nil {
		return out, &rpckit.Error{Code: -32000, Message: "Cannot list installed modules."}
	}
	out.Instance = s.Identity.Instance
	for _, item := range list {
		if item.Manifest.Assets["config"] == "" {
			continue
		}
		name := item.Manifest.Name
		settings, err := s.Runtime.ModuleSettings(ctx, name, "", nil)
		if err != nil {
			settings = core.ModuleSettings{Name: name, Enabled: item.Enabled, Unavailable: true}
		}
		out.Modules = append(out.Modules, settings)
	}
	return out, ctx.Err()
}

func (s *Settings) configureModule(ctx context.Context, p configureModuleParams) (moduleSettingsResult, error) {
	var out moduleSettingsResult
	if err := s.authorize(ctx); err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorize(ctx); err != nil {
		return out, err
	}
	if len(p.Changes) == 0 {
		return out, &rpckit.Error{Code: -32602, Message: "No module settings supplied."}
	}
	conflict := &rpckit.Error{Code: -32001, Message: "The daemon or module settings changed. Refresh before saving."}
	if s.restarting || p.Instance != s.Identity.Instance {
		return out, conflict
	}
	updated, err := s.Runtime.ModuleSettings(ctx, p.Name, p.Revision, p.Changes)
	if errors.Is(err, moduleconfig.ErrConflict) {
		return out, conflict
	}
	if err != nil {
		return out, &rpckit.Error{Code: -32000, Message: "Cannot save module settings. Check the values and module installation."}
	}
	return moduleSettingsResult{Instance: s.Identity.Instance, Modules: []core.ModuleSettings{updated}}, nil
}
