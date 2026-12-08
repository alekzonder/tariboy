package plugins

import (
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/modproto"
)

var senderRE = regexp.MustCompile(`^system:[a-z][a-z0-9-]*$`)

var (
	knownPermissions = []string{modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermAgentsRuntime, modproto.PermEventsRead}
	knownHooks       = []string{modproto.HookAgentExport, modproto.HookAgentImport, modproto.HookDataSnapshot, modproto.HookModuleStop}
	knownEvents      = []string{modproto.EventAgentCreated, modproto.EventAgentRemoved}
	knownArgTypes    = []string{modproto.ArgString, modproto.ArgBool, modproto.ArgInt, modproto.ArgIntegerList, modproto.ArgSecretFile, modproto.ArgJSONObject}
)

// IsModule reports whether the manifest is a protocol 2 module manifest.
func (m Manifest) IsModule() bool { return m.ProtocolVersion == modproto.ProtocolV2 }

// HasHook reports whether the manifest declares the hook.
func (m Manifest) HasHook(name string) bool { return slices.Contains(m.Hooks, name) }

// HasPermission reports whether the manifest declares the permission.
func (m Manifest) HasPermission(name string) bool { return slices.Contains(m.Permissions, name) }

// hasV2Sections reports whether any protocol 2 only field is set.
func (m Manifest) hasV2Sections() bool {
	api := m.API
	return m.Requires.Core != "" || len(m.Requires.Modules) > 0 ||
		len(m.Permissions) > 0 || len(m.Capabilities) > 0 ||
		len(api.Commands) > 0 || len(api.Groups) > 0 || len(api.RawRoutes) > 0 || len(api.AgentRoutes) > 0 ||
		len(m.AgentBins) > 0 || len(m.Hooks) > 0 || len(m.Events) > 0 ||
		len(m.AgentData) > 0 || len(m.LegacyTables) > 0 || len(m.UI) > 0 ||
		len(m.Mail.Senders) > 0 || len(m.Mail.LegacyKeyPrefixes) > 0
}

func (m Manifest) validateV2() error {
	for _, check := range []func() error{
		m.validateV2Names, m.validateV2Requires, m.validateV2Mail, m.validateV2API, m.validateV2Bins, m.validateV2AgentData,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (m Manifest) validateV2Names() error {
	for _, list := range []struct {
		what  string
		items []string
		known []string
	}{
		{"permission", m.Permissions, knownPermissions},
		{"hook", m.Hooks, knownHooks},
		{"event", m.Events, knownEvents},
	} {
		for _, item := range list.items {
			if !slices.Contains(list.known, item) {
				return fmt.Errorf("module %s declares unknown %s %q", m.Name, list.what, item)
			}
		}
	}
	if m.Mail.Send && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.send without permission %s", m.Name, modproto.PermMailSend)
	}
	return nil
}

func (m Manifest) validateV2Requires() error {
	if m.Requires.Core == "" {
		return nil
	}
	if _, ok := parseCoreFloor(m.Requires.Core); !ok {
		return fmt.Errorf("module %s has invalid requires.core %q (want >=X.Y.Z)", m.Name, m.Requires.Core)
	}
	return nil
}

func (m Manifest) validateV2Mail() error {
	if len(m.Mail.Senders) > 0 && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.senders without permission %s", m.Name, modproto.PermMailSend)
	}
	for _, sender := range m.Mail.Senders {
		if !senderRE.MatchString(sender) {
			return fmt.Errorf("module %s has invalid mail sender %q (want system:<component>)", m.Name, sender)
		}
	}
	if len(m.Mail.LegacyKeyPrefixes) > 0 && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.legacy_key_prefixes without permission %s", m.Name, modproto.PermMailSend)
	}
	for _, prefix := range m.Mail.LegacyKeyPrefixes {
		if prefix == "" || !strings.HasSuffix(prefix, ":") {
			return fmt.Errorf("module %s has invalid legacy key prefix %q (want a non-empty prefix ending with :)", m.Name, prefix)
		}
	}
	return nil
}

func (m Manifest) validateV2API() error {
	seen := map[string]bool{}
	for _, c := range m.API.Commands {
		if err := m.validateV2Command(c, seen); err != nil {
			return err
		}
	}
	for _, g := range m.API.Groups {
		if g.Path == "" || g.Summary == "" {
			return fmt.Errorf("module %s has a command group without path or summary", m.Name)
		}
	}
	for _, r := range m.API.RawRoutes {
		if r.Method == "" || !underPrefix(r.Path, "/api/") {
			return fmt.Errorf("module %s has invalid raw route %s %q (want a method and a path under /api/)", m.Name, r.Method, r.Path)
		}
		if r.Stream && r.Method != http.MethodGet {
			return fmt.Errorf("module %s has stream raw route %s %q (a stream route must be GET)", m.Name, r.Method, r.Path)
		}
		if r.Stream && strings.HasSuffix(r.Path, "/") {
			return fmt.Errorf("module %s has stream raw route %q (a stream route path cannot end in /: the router redirects the path without it and repeats the query)", m.Name, r.Path)
		}
	}
	for _, r := range m.API.AgentRoutes {
		if r.Method == "" || !underPrefix(r.Path, "/tools/") {
			return fmt.Errorf("module %s has invalid agent route %s %q (want a method and a path under /tools/)", m.Name, r.Method, r.Path)
		}
		if !slices.Contains(m.Capabilities, r.Capability) {
			return fmt.Errorf("module %s agent route %q names capability %q that the module does not declare", m.Name, r.Path, r.Capability)
		}
	}
	return nil
}

func (m Manifest) validateV2Command(c modproto.Command, seen map[string]bool) error {
	if c.Path == "" {
		return fmt.Errorf("module %s has a command without path", m.Name)
	}
	if seen[c.Path] {
		return fmt.Errorf("module %s declares command %q more than once", m.Name, c.Path)
	}
	seen[c.Path] = true
	if c.Summary == "" {
		return fmt.Errorf("module %s command %q has no summary", m.Name, c.Path)
	}
	if c.HTTP == nil || c.HTTP.Method == "" || !underPrefix(c.HTTP.Path, "/api/") {
		return fmt.Errorf("module %s command %q needs an HTTP route under /api/", m.Name, c.Path)
	}
	if c.HTTP.MaxBodyBytes < 0 {
		return fmt.Errorf("module %s command %q has negative max_body_bytes %d", m.Name, c.Path, c.HTTP.MaxBodyBytes)
	}
	if ref, _ := c.ResultSchema["$ref"].(string); ref == "" {
		return fmt.Errorf("module %s command %q needs a result_schema with $ref", m.Name, c.Path)
	}
	for _, arg := range c.Args {
		if arg.Name == "" || !slices.Contains(knownArgTypes, arg.Type) {
			return fmt.Errorf("module %s command %q has argument %q of unknown type %q", m.Name, c.Path, arg.Name, arg.Type)
		}
	}
	return nil
}

func (m Manifest) validateV2Bins() error {
	for _, bin := range m.AgentBins {
		if !ValidName(bin.Name) {
			return fmt.Errorf("module %s has invalid agent bin name %q", m.Name, bin.Name)
		}
		if bin.Exec == "" || filepath.IsAbs(bin.Exec) {
			return fmt.Errorf("module %s agent bin %q exec must be a relative file name, got %q", m.Name, bin.Name, bin.Exec)
		}
		clean := filepath.Clean(bin.Exec)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("module %s agent bin %q exec escapes the module dir: %q", m.Name, bin.Name, bin.Exec)
		}
	}
	return nil
}

func (m Manifest) validateV2AgentData() error {
	for _, data := range m.AgentData {
		if data.Name == "" || data.OnRemove != "delete" {
			return fmt.Errorf("module %s agent_data %q needs on_remove \"delete\", got %q", m.Name, data.Name, data.OnRemove)
		}
	}
	return nil
}

// underPrefix reports whether path starts with prefix, is longer than it and
// has no dot segments.
func underPrefix(path, prefix string) bool {
	if !strings.HasPrefix(path, prefix) || len(path) == len(prefix) {
		return false
	}
	return !slices.Contains(strings.Split(path, "/"), "..")
}
