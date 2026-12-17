package modulemanifest

import (
	"fmt"

	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// CommandSet contains the operator declarations of one active module.
type CommandSet struct {
	Name     string             `json:"name"`
	Groups   []modproto.Group   `json:"groups,omitempty"`
	Commands []modproto.Command `json:"commands,omitempty"`
}

// Manifest validates the operator surface without inventing launch metadata.
func (set CommandSet) Manifest() (Manifest, error) {
	if !ValidName(set.Name) {
		return Manifest{}, fmt.Errorf("invalid module name %q", set.Name)
	}
	m := Manifest{Name: set.Name, ProtocolVersion: modproto.ProtocolV2, API: modproto.API{Groups: set.Groups, Commands: set.Commands}}
	return m, m.validateV2API()
}

// argTypes maps the manifest argument types to the registry's.
var argTypes = map[string]registry.ArgType{
	modproto.ArgString:      registry.String,
	modproto.ArgBool:        registry.Bool,
	modproto.ArgInt:         registry.Int,
	modproto.ArgIntegerList: registry.IntegerList,
	modproto.ArgSecretFile:  registry.SecretFile,
	modproto.ArgJSONObject:  registry.JSONObject,
}

// RegistryCommands converts a module's API to commands and groups.
func RegistryCommands[C any](module string, api modproto.API, handler registry.HandlerFunc[C]) ([]registry.Command[C], []registry.Group, error) {
	cmds, err := CommandsOf(module, api.Commands, handler)
	if err != nil {
		return nil, nil, err
	}
	groups := make([]registry.Group, 0, len(api.Groups))
	for _, g := range api.Groups {
		groups = append(groups, registry.Group{Path: g.Path, Summary: g.Summary})
	}
	return cmds, groups, nil
}

// CommandsOf converts the commands of module, a bare command list, into
// registry commands as RegistryCommands does. A client that only builds
// requests from a module's command definitions (ttasks) uses it.
func CommandsOf[C any](module string, cmds []modproto.Command, handler registry.HandlerFunc[C]) ([]registry.Command[C], error) {
	out := make([]registry.Command[C], 0, len(cmds))
	for _, c := range cmds {
		cmd, err := registryCommand(module, c, handler)
		if err != nil {
			return nil, err
		}
		out = append(out, cmd)
	}
	return out, nil
}

func registryCommand[C any](module string, c modproto.Command, handler registry.HandlerFunc[C]) (registry.Command[C], error) {
	args := make([]registry.Arg, 0, len(c.Args))
	for _, a := range c.Args {
		t, ok := argTypes[a.Type]
		if !ok {
			return registry.Command[C]{}, fmt.Errorf("module %s command %s: argument %s has unknown type %q", module, c.Path, a.Name, a.Type)
		}
		args = append(args, registry.Arg{
			Name: a.Name, Flag: a.Flag, Short: a.Short, Type: t, Default: a.Default,
			Required: a.Required, Repeatable: a.Repeatable, Rest: a.Rest, Help: a.Help, Schema: a.Schema,
		})
	}
	cmd := registry.Command[C]{
		Path: c.Path, Summary: c.Summary, Help: c.Help, Args: args,
		ResultSchema: c.ResultSchema, Schemas: c.Schemas, CLIHidden: c.CLIHidden,
		Module: module, Handler: handler,
	}
	if c.HTTP != nil {
		cmd.HTTP = &registry.HTTPRoute{Method: c.HTTP.Method, Path: c.HTTP.Path, MaxBodyBytes: c.HTTP.MaxBodyBytes}
	}
	return cmd, nil
}
