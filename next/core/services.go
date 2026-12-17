package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/core/internal/service"
)

// Services resolves qualified methods and tools against live provider sessions.
type Services struct {
	host interface {
		Ready(string) *module.Session
		Active() []*module.Session
	}
	grants func(context.Context, string) ([]string, error)
}

// Call invokes a provider as the operator. A successful result is json.RawMessage.
func (s *Services) Call(ctx context.Context, name string, params json.RawMessage) (any, error) {
	owner, local, _ := strings.Cut(name, ".")
	session := s.host.Ready(owner)
	if session == nil {
		return nil, service.Denied()
	}
	group, method, _ := strings.Cut(local, ".")
	for _, decl := range session.Manifest.Services {
		if decl.Name == group && slices.Contains(decl.Methods, method) {
			return s.invoke(ctx, session, local, params, nil)
		}
	}
	return nil, service.Denied()
}

// Tool invokes a declared binding with the agent's current image-approved grant.
func (s *Services) Tool(ctx context.Context, agent, tool string, params json.RawMessage) (any, error) {
	owner, local, _ := strings.Cut(tool, ".")
	session := s.host.Ready(owner)
	if session == nil {
		return nil, service.Denied()
	}
	for _, binding := range session.Manifest.Tools {
		if binding.Name == local {
			return s.invoke(ctx, session, binding.Method, params, func(ctx context.Context) bool {
				grants, err := s.grants(ctx, agent)
				return err == nil && slices.Contains(grants, tool)
			})
		}
	}
	return nil, service.Denied()
}

func (s *Services) invoke(ctx context.Context, p *module.Session, method string, params json.RawMessage, grant func(context.Context) bool) (any, error) {
	allowed := func(ctx context.Context) bool {
		return (grant == nil || grant(ctx)) && s.host.Ready(p.Manifest.Name) == p
	}
	return service.Checked(ctx, p.Context, allowed, func(ctx context.Context) (any, error) {
		if params == nil {
			params = json.RawMessage("{}")
		}
		var out json.RawMessage
		if err := p.Peer.Call(ctx, method, params, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
}

func (s *Services) Tools(ctx context.Context, agent string) ([]string, error) {
	grants, err := s.grants(ctx, agent)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, p := range s.host.Active() {
		for _, binding := range p.Manifest.Tools {
			name := p.Manifest.Name + "." + binding.Name
			if slices.Contains(grants, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}
