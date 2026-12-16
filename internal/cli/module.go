package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ModuleHost supplies the CLI transport and command registry to module clients.
type ModuleHost struct{}

func (ModuleHost) Socket(getenv func(string) string) (string, error) {
	resolved, err := paths.Resolve(getenv)
	return resolved.Socket(), err
}

func (ModuleHost) NewCaller(socket string) modkit.CLICaller { return client.New(socket) }

func (ModuleHost) IsDaemonDown(err error) bool { return client.IsDaemonDown(err) }

// BundledManifest binds a declaration to its reserved name and the client version.
func BundledManifest(decl bundled.OperatorDeclaration) (modulemanifest.Manifest, error) {
	m, err := modulemanifest.Parse[struct{}]([]byte(decl.Manifest))
	if err != nil {
		return m, err
	}
	if m.Name != decl.Name {
		return m, fmt.Errorf("invalid bundled module %q", decl.Name)
	}
	m.Version = version.Version
	return m, m.Validate()
}

// BundledCommands builds the standalone client registry from the offline declaration.
func (h ModuleHost) BundledCommands(module string, roots map[string]bool, help map[string]string) (modkit.CLICommands, error) {
	for _, decl := range bundled.OperatorDeclarations() {
		if decl.Name != module {
			continue
		}
		m, err := BundledManifest(decl)
		if err != nil {
			return nil, err
		}
		return h.Commands(module, m.API.Commands, roots, help)
	}
	return nil, fmt.Errorf("unknown bundled module %q", module)
}

// Commands validates the complete manifest before selecting the roots exposed
// under short names in the module's own CLI.
func (ModuleHost) Commands(module string, commands []modproto.Command, roots map[string]bool, help map[string]string) (modkit.CLICommands, error) {
	converted, err := modulemanifest.CommandsOf(module, commands, requiresHTTP)
	if err != nil {
		return nil, err
	}
	set := &moduleCommands{Registry: registry.New[*Ctx]()}
	groups := map[string]bool{}
	for i, command := range converted {
		command.Path = strings.TrimPrefix(command.Path, module+".")
		parts := strings.Split(command.Path, ".")
		if !roots[parts[0]] {
			continue
		}
		command.CLIHidden = false
		if err := set.Register(command); err != nil {
			return nil, err
		}
		meta := commands[i]
		meta.Path, meta.CLIHidden = command.Path, false
		set.commands = append(set.commands, meta)
		for j := 1; j < len(parts); j++ {
			groups[strings.Join(parts[:j], ".")] = true
		}
	}
	for group := range groups {
		if err := set.RegisterGroup(group, help[group]); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(set.commands, func(a, b modproto.Command) int { return strings.Compare(a.Path, b.Path) })
	return set, nil
}

type moduleCommands struct {
	*Registry
	commands []modproto.Command
}

func (m *moduleCommands) Commands() []modproto.Command { return m.commands }

func (m *moduleCommands) Run(ctx context.Context, args []string, caller modkit.CLICaller, stdout, stderr io.Writer) int {
	return Run(ctx, m.Registry, args, caller, nil, stdout, stderr)
}
