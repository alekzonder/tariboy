package core

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"go.opentelemetry.io/otel/attribute"
)

// Services resolves qualified methods and tools against live provider sessions.
type Services struct {
	runtime *Runtime
	host    interface {
		Ready(string) *module.Session
		Active() []*module.Session
	}
	snapshot func(context.Context, agentName) (moduleproto.AgentSnapshot, error)
	grants   func(context.Context, string) ([]string, error)
}

func canPublish(m moduleproto.Manifest) bool {
	need := m.Dependency("core")
	return slices.Contains(m.Permissions.Methods, "core.event.publish") && (need == "" || rpckit.CompatibleAPI(PeerAPIVersion, need))
}

// Contracts snapshots all active providers, including untyped providers with a zero Contract.
func (s *Services) Contracts() map[string]moduleproto.Contract {
	out := make(map[string]moduleproto.Contract)
	for _, session := range s.host.Active() {
		publish := canPublish(session.Manifest)
		c := session.Contract
		c.Methods = slices.Clone(c.Methods)
		for i, m := range c.Methods {
			if m.Stream != nil {
				c.Methods[i].Stream = &rpckit.Stream{Mode: m.Stream.Mode, EventSchema: bytes.Clone(m.Stream.EventSchema)}
			}
			if !publish {
				c.Methods[i].Watch = nil
			} else if m.Watch != nil {
				c.Methods[i].Watch = &rpckit.Watch{Events: slices.Clone(m.Watch.Events)}
			}
			c.Methods[i].Params = bytes.Clone(m.Params)
			c.Methods[i].Result = bytes.Clone(m.Result)
		}
		out[session.Manifest.Name] = c
	}
	return out
}

type watchOwner struct{}

// WatchContext pins all reads to the launch that advertised the watch.
func (s *Services) WatchContext(ctx context.Context, method string) (context.Context, []string, <-chan struct{}) {
	owner, _, _ := strings.Cut(method, ".")
	if p := s.host.Ready(owner); p != nil && canPublish(p.Manifest) {
		for _, decl := range p.Contract.Methods {
			if decl.Name == method && decl.Watch != nil {
				return context.WithValue(ctx, watchOwner{}, p), slices.Clone(decl.Watch.Events), p.Context.Done()
			}
		}
	}
	return ctx, nil, nil
}

// Call invokes a provider as the operator. A successful result is json.RawMessage.
func (s *Services) Call(ctx context.Context, name string, params json.RawMessage) (any, error) {
	return s.call(ctx, moduleproto.Caller{Kind: "operator", Name: "local"}, name, params, "")
}

func (s *Services) call(ctx context.Context, caller moduleproto.Caller, name string, params json.RawMessage, required string) (any, error) {
	owner, local, _ := strings.Cut(name, ".")
	session := s.host.Ready(owner)
	if pinned, ok := ctx.Value(watchOwner{}).(*module.Session); session == nil || ok && pinned != session {
		return nil, service.Denied()
	}
	group, method, _ := strings.Cut(local, ".")
	for _, decl := range session.Manifest.Services {
		if decl.Name == group && slices.Contains(decl.Methods, method) {
			if required != "" && !rpckit.CompatibleAPI(session.Contract.Version, required) {
				return nil, &rpckit.Error{Code: rpckit.IncompatibleAPI, Message: "incompatible module API"}
			}
			return s.invoke(ctx, session, local, params, caller, "")
		}
	}
	return nil, service.Denied()
}

// Tool invokes a declared binding with the agent's current image-approved grant.
func (s *Services) Tool(ctx context.Context, agent, tool string, params json.RawMessage) (any, error) {
	return s.tool(ctx, agent, "", tool, params)
}

func (s *Services) tool(ctx context.Context, agent, id, tool string, params json.RawMessage) (any, error) {
	owner, local, _ := strings.Cut(tool, ".")
	session := s.host.Ready(owner)
	if session == nil {
		return nil, service.Denied()
	}
	for _, binding := range session.Manifest.Tools {
		if binding.Name == local {
			caller := moduleproto.Caller{Kind: "agent", Name: agent, Iteration: id}
			return s.invoke(ctx, session, binding.Method, params, caller, tool)
		}
	}
	return nil, service.Denied()
}

func (s *Services) invoke(ctx context.Context, p *module.Session, method string, params json.RawMessage, caller moduleproto.Caller, tool string) (result any, err error) {
	if s.runtime != nil {
		var end func(error)
		ctx, end = s.runtime.beginModule(ctx, "core.module.invoke")
		defer func() { end(err) }()
		if caller.Iteration != "" {
			s.runtime.annotate(ctx, attribute.String("iteration_id", caller.Iteration))
		}
	}
	grant := func(ctx context.Context) bool {
		if !p.Manifest.CallerContext {
			grants, err := s.grants(ctx, caller.Name)
			return err == nil && slices.Contains(grants, tool)
		}
		snap, err := s.snapshot(ctx, agentName{caller.Name})
		if err != nil || !snap.Active ||
			(caller.Iteration != "" && snap.LatestID != caller.Iteration) ||
			(caller.Instance != "" && snap.Instance != caller.Instance) {
			return false
		}
		caller.Instance, caller.Iteration = snap.Instance, snap.LatestID
		return slices.Contains(snap.Capabilities, tool)
	}
	allowed := func(ctx context.Context) bool {
		return (tool == "" || grant(ctx)) && s.host.Ready(p.Manifest.Name) == p
	}
	return service.Checked(ctx, p.Context, allowed, func(ctx context.Context) (any, error) {
		if version := rpckit.APIVersion(ctx); tool == "" && version != "" {
			if !rpckit.CompatibleAPI(p.Contract.Version, version) {
				return nil, &rpckit.Error{Code: rpckit.IncompatibleAPI, Message: "incompatible module API"}
			}
			// The host consumed this requirement. Do not pass it on to provider callbacks.
			ctx = rpckit.WithAPIVersion(ctx, "")
		}
		if params == nil {
			params = json.RawMessage("{}")
		}
		var in any = params
		if p.Manifest.CallerContext {
			in = moduleproto.Invocation{Caller: caller, Params: params}
		}
		var out json.RawMessage
		if err := p.Peer.Call(ctx, method, in, &out); err != nil {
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

// StreamSource pins private reads to one live provider and never repeats
// the public RPC, which may have side effects.
func (s *Services) StreamSource(method string, params json.RawMessage) (string, rpckit.Source[json.RawMessage]) {
	owner, local, _ := strings.Cut(method, ".")
	p := s.host.Ready(owner)
	if p == nil {
		return "", nil
	}
	for _, decl := range p.Contract.Methods {
		if decl.Name != method || decl.Stream == nil {
			continue
		}
		var subscribed atomic.Bool
		return decl.Stream.Mode, func(ctx context.Context, c rpckit.Cursor) (rpckit.Page[json.RawMessage], error) {
			var page rpckit.Page[json.RawMessage]
			active := func(context.Context) bool { return s.host.Ready(owner) == p }
			_, err := service.Checked(ctx, p.Context, active, func(ctx context.Context) (_ any, err error) {
				if version := rpckit.APIVersion(ctx); version != "" && !rpckit.CompatibleAPI(p.Contract.Version, version) {
					return nil, &rpckit.Error{Code: rpckit.IncompatibleAPI, Message: "incompatible module API"}
				}
				// Reserve half of the private peer's pending calls for ordinary RPC.
				defer p.StreamReads.Add(-1)
				if p.StreamReads.Add(1) > 16 {
					return nil, rpckit.ErrBusy
				}
				in := moduleproto.StreamRead[json.RawMessage]{Caller: moduleproto.Caller{Kind: "operator", Name: "local"}, Params: params, Cursor: c}
				ctx = rpckit.WithTraceparent(ctx, "")
				if s.runtime != nil && subscribed.CompareAndSwap(false, true) {
					var end func(error)
					ctx, end = s.runtime.beginModule(ctx, "core.module.stream")
					defer func() { end(err) }()
				}
				return nil, p.Peer.Call(rpckit.WithAPIVersion(ctx, ""), "stream."+local, in, &page)
			})
			return page, err
		}
	}
	return "", nil
}

func (r *Runtime) beginModule(ctx context.Context, name string) (context.Context, func(error)) {
	ctx, end := r.begin(ctx, name)
	if r.opts.ProcessPolicy.Tracing {
		ctx = rpckit.WithTraceparent(ctx, observe.Parent(ctx))
	} else {
		ctx = rpckit.WithTraceparent(ctx, "")
	}
	return ctx, end
}

func (r *Runtime) deliverModule(ctx context.Context, client moduleproto.Client, event moduleproto.Event) error {
	ctx, end := r.beginModule(ctx, "core.module.event")
	err := moduleproto.Deliver(ctx, client, event)
	end(err)
	return err
}
