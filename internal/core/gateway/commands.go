// Package gateway makes the operator surface a module declares in its
// protocol 2 manifest part of the daemon's operator API: commands become
// registry commands whose HTTP routes are proxied to the module, and raw routes
// are reverse-proxied as they are.
package gateway

import (
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// CommandSets snapshots the gateway registrations missing from offline clients.
func (g *Gateway) CommandSets() []modulemanifest.CommandSet {
	g.mu.Lock()
	defer g.mu.Unlock()
	var sets []modulemanifest.CommandSet
	for _, name := range slices.Sorted(maps.Keys(g.active)) {
		api := g.active[name].manifest.API
		if len(api.Commands)+len(api.Groups) == 0 || slices.ContainsFunc(bundled.OperatorDeclarations(), func(d bundled.OperatorDeclaration) bool { return d.Name == name }) {
			continue
		}
		sets = append(sets, modulemanifest.CommandSet{Name: name, Groups: api.Groups, Commands: api.Commands})
	}
	return sets
}

// RegistryCommands converts the commands and groups of m's API into registry
// commands and groups with the same meaning. The handler of every command is a
// stub that answers 503 module_unavailable: the HTTP path goes through the
// gateway and never calls it.
func RegistryCommands(m modulehost.Manifest) ([]dispatch.Command, []registry.Group, error) {
	return modulemanifest.RegistryCommands(m.Name, m.API, unavailableHandler(m.Name))
}

func unavailableHandler(module string) dispatch.HandlerFunc {
	return func(*dispatch.Ctx, registry.Request) (any, error) {
		return nil, unavailable(module)
	}
}

// unavailable is the error of a module that is down, hung or not active.
func unavailable(module string) api.UserError {
	return api.UserError{Code: modproto.CodeModuleUnavailable, Status: http.StatusServiceUnavailable,
		Msg: fmt.Sprintf("module %s is unavailable", module)}
}
