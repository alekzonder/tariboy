// Package gateway makes the operator surface a module declares in its
// protocol 2 manifest part of the daemon's operator API: commands become
// registry commands whose HTTP routes are proxied to the module, and raw routes
// are reverse-proxied as they are.
package gateway

import (
	"fmt"
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// argTypes maps the manifest argument types to the registry's.
var argTypes = map[string]registry.ArgType{
	modproto.ArgString:      registry.String,
	modproto.ArgBool:        registry.Bool,
	modproto.ArgInt:         registry.Int,
	modproto.ArgIntegerList: registry.IntegerList,
	modproto.ArgSecretFile:  registry.SecretFile,
	modproto.ArgJSONObject:  registry.JSONObject,
}

// RegistryCommands converts the commands and groups of m's API into registry
// commands and groups with the same meaning. The handler of every command is a
// stub that answers 503 module_unavailable: the HTTP path goes through the
// gateway and never calls it.
func RegistryCommands(m plugins.Manifest) ([]dispatch.Command, []registry.Group, error) {
	cmds, err := CommandsOf(m.Name, m.API.Commands)
	if err != nil {
		return nil, nil, err
	}
	groups := make([]registry.Group, 0, len(m.API.Groups))
	for _, g := range m.API.Groups {
		groups = append(groups, registry.Group{Path: g.Path, Summary: g.Summary})
	}
	return cmds, groups, nil
}

// CommandsOf converts the commands of module, a bare command list, into
// registry commands as RegistryCommands does. A client that only builds
// requests from a module's command definitions (ttasks) uses it.
func CommandsOf(module string, cmds []modproto.Command) ([]dispatch.Command, error) {
	out := make([]dispatch.Command, 0, len(cmds))
	for _, c := range cmds {
		cmd, err := registryCommand(module, c)
		if err != nil {
			return nil, err
		}
		out = append(out, cmd)
	}
	return out, nil
}

func registryCommand(module string, c modproto.Command) (dispatch.Command, error) {
	args := make([]registry.Arg, 0, len(c.Args))
	for _, a := range c.Args {
		t, ok := argTypes[a.Type]
		if !ok {
			return dispatch.Command{}, fmt.Errorf("module %s command %s: argument %s has unknown type %q", module, c.Path, a.Name, a.Type)
		}
		args = append(args, registry.Arg{
			Name: a.Name, Flag: a.Flag, Short: a.Short, Type: t, Default: a.Default,
			Required: a.Required, Repeatable: a.Repeatable, Rest: a.Rest, Help: a.Help, Schema: a.Schema,
		})
	}
	cmd := dispatch.Command{
		Path: c.Path, Summary: c.Summary, Help: c.Help, Args: args,
		ResultSchema: c.ResultSchema, Schemas: c.Schemas, CLIHidden: c.CLIHidden,
		Module: module, Handler: unavailableHandler(module),
	}
	if c.HTTP != nil {
		cmd.HTTP = &registry.HTTPRoute{Method: c.HTTP.Method, Path: c.HTTP.Path, MaxBodyBytes: c.HTTP.MaxBodyBytes}
	}
	return cmd, nil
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
