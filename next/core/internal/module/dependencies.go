package module

import (
	"context"
	"fmt"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (h *Host) checkCycle(ctx context.Context, name string) error {
	list, err := h.List(ctx)
	if err != nil {
		return err
	}
	graph := map[string]map[string]string{}
	for _, info := range list {
		if deps := info.Manifest.APIs; deps != nil {
			graph[info.Manifest.Name] = deps.Required
		}
	}
	visiting := map[string]bool{}
	var visit func(string) error
	visit = func(owner string) error {
		if visiting[owner] {
			return fmt.Errorf("required API dependency cycle at %s", owner)
		}
		visiting[owner] = true
		for dep := range graph[owner] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		delete(graph, owner)
		delete(visiting, owner)
		return nil
	}
	return visit(name)
}

// A required provider change retires this launch even if a compatible
// replacement is already present by the time the supervisor runs again.
func (h *Host) dependencies(ctx context.Context, m moduleproto.Manifest) (context.Context, func(), error) {
	if m.APIs == nil || len(m.APIs.Required) == 0 {
		return ctx, func() {}, nil
	}
	life, cancel := context.WithCancel(ctx)
	var links []func() bool
	release := func() {
		for _, unlink := range links {
			unlink()
		}
		cancel()
	}
	for name, version := range m.APIs.Required {
		have := PeerAPIVersion
		if name != "core" {
			have = ""
			if p := h.Ready(name); p != nil {
				have = p.Contract.Version
				links = append(links, context.AfterFunc(p.Context, cancel))
			}
		}
		if !rpckit.CompatibleAPI(have, version) {
			release()
			return nil, nil, fmt.Errorf("required API %s %s unavailable or incompatible", name, version)
		}
	}
	return life, release, nil
}

func (h *Host) awaitDependencies(ctx context.Context, m moduleproto.Manifest) bool {
	for ctx.Err() == nil {
		events, stop := h.bus.Subscribe()
		_, release, err := h.dependencies(ctx, m)
		if err == nil {
			release()
			stop()
			return true
		}
		select {
		case <-events:
		case <-ctx.Done():
		}
		stop()
	}
	return false
}
