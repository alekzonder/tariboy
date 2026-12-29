package harnesskit

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// MCPServer describes a verified stdio command in a pinned image.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

var mcpName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidateResources checks private launch settings without running a harness.
func (c Config) ValidateResources(req SkillBridgeRequest) error {
	c.MCP = req.MCP
	c.DisabledNativeMCP = req.DisabledNativeMCP
	if err := c.validateMCP(); err != nil {
		return err
	}
	if len(req.Skills) == 0 {
		return nil
	}
	req.BridgeDir = filepath.Join("/", "bridge", c.Harness)
	bridge, err := PlanSkills(c.Harness, req)
	if err != nil {
		return err
	}
	if (c.Harness == "cursor" || c.Harness == "codex" && !DescribeMode(c.Mode).Session) && req.missingSkill(bridge.Launch.PromptPrefix) {
		return ErrUnsupported
	}
	return nil
}

func (c Config) nativeCollision() bool {
	for _, native := range c.nativeServers() {
		if native.Status == "native" && slices.ContainsFunc(c.MCP, func(s MCPServer) bool { return s.nativeName() == native.Name }) {
			return true
		}
	}
	return false
}

func (c Config) validateMCP() error {
	if len(c.MCP) > 0 && c.nativeCollision() {
		return ErrInvalid
	}
	for _, name := range c.DisabledNativeMCP {
		if !safeNativeName(name) {
			return ErrInvalid
		}
		for _, server := range c.MCP {
			if name == server.nativeName() {
				return ErrInvalid
			}
		}
	}
	if len(c.DisabledNativeMCP) > 512 {
		return ErrInvalid
	}
	if len(c.MCP) == 0 && len(c.DisabledNativeMCP) == 0 {
		return nil
	}
	switch c.Harness {
	case "codex", "claude", "opencode":
	default:
		return ErrUnsupported
	}
	switch c.Mode {
	case "", "session", "exec", "tmux":
	default:
		return ErrUnsupported
	}
	seen := make(map[string]bool)
	for _, server := range c.MCP {
		path := server.Command
		if seen[server.Name] || !mcpName.MatchString(server.Name) || !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path || !validMCPString(path) {
			return ErrInvalid
		}
		seen[server.Name] = true
		for _, arg := range server.Args {
			if !validMCPString(arg) {
				return ErrInvalid
			}
		}
	}
	// Leave room for native keys in a single 128 KiB argument or environment entry.
	if data, _ := json.Marshal(c.MCP); len(data) > 64<<10 {
		return ErrInvalid
	}
	if c.Harness == "opencode" {
		_, err := c.openCodeEnv(c.environment())
		return err
	}
	return nil
}

func validMCPString(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func cloneMCP(servers []MCPServer) []MCPServer {
	out := slices.Clone(servers)
	for i := range out {
		out[i].Args = slices.Clone(out[i].Args)
	}
	return out
}

func (s MCPServer) nativeName() string { return "tb_" + s.Name }

func (s MCPServer) args() []string {
	if s.Args == nil {
		return []string{}
	}
	return s.Args
}

func (c Config) mcpServers() object {
	servers := object{}
	for _, s := range c.MCP {
		servers[s.nativeName()] = object{"command": s.Command, "args": s.args()}
	}
	return servers
}

func (c Config) claudeMCP(args []string) []string {
	settings := object{}
	if c.Proxy != nil && slices.Contains(c.Skills.Args, "--plugin-dir") {
		settings["disableAllHooks"] = true
	}
	if len(c.DisabledNativeMCP) > 0 {
		denied := []object{}
		for _, name := range c.DisabledNativeMCP {
			denied = append(denied, object{"serverName": name})
		}
		settings["deniedMcpServers"] = denied
	}
	if len(settings) > 0 {
		data, _ := json.Marshal(settings)
		args = append(args, "--settings", string(data))
	}
	if c.Skills.ClaudeMCPFile != "" {
		return append(args, "--mcp-config", c.Skills.ClaudeMCPFile)
	}
	if len(c.MCP) == 0 {
		return args
	}
	data, _ := json.Marshal(object{"mcpServers": c.mcpServers()})
	return append(args, "--mcp-config", string(data))
}

// Codex parses -c values as TOML. JSON strings and string arrays share its
// escapes, except that TOML also requires escaping DEL.
func codexMCPValue(value any) string {
	data, _ := json.Marshal(value)
	return strings.ReplaceAll(string(data), "\x7f", `\u007f`)
}

func (c Config) addOpenCodeMCP(config map[string]json.RawMessage) error {
	servers := make(map[string]json.RawMessage)
	if raw, ok := config["mcp"]; ok {
		if json.Unmarshal(raw, &servers) != nil || servers == nil {
			return ErrInvalid
		}
	}
	if len(c.DisabledNativeMCP) > 0 {
		for _, s := range c.nativeServers() {
			if s.Status == "native" && slices.Contains(c.DisabledNativeMCP, s.Name) {
				// OpenCode ignores a bare enabled flag. Never copy profile secrets into the environment.
				override := json.RawMessage(`{"type":"local","command":["/usr/bin/false"],"enabled":false}`)
				if s.Transport != "stdio" {
					override = json.RawMessage(`{"type":"remote","url":"https://disabled.invalid","enabled":false}`)
				}
				servers[s.Name] = override
			}
		}
	}
	for _, s := range c.MCP {
		if _, ok := servers[s.nativeName()]; ok {
			return ErrInvalid
		}
		command, _ := json.Marshal(append([]string{s.Command}, s.Args...))
		// OpenCode expands {env:...} before parsing JSON.
		escaped := strings.ReplaceAll(string(command), "{", `\u007b`)
		servers[s.nativeName()], _ = json.Marshal(object{
			"type": "local", "command": json.RawMessage(escaped),
		})
	}
	config["mcp"], _ = json.Marshal(servers)
	return nil
}

func (c Config) codexExclusions(args []string) []string {
	// Codex rejects an enabled-only override after the underlying entry is removed.
	if len(c.DisabledNativeMCP) > 0 {
		for _, s := range c.nativeServers() {
			if s.Status == "native" && slices.Contains(c.DisabledNativeMCP, s.Name) {
				args = append(args, "-c", "mcp_servers."+s.Name+".enabled=false")
			}
		}
	}
	return args
}

// OpenCode can start profile servers even for a models query.
func (c *Config) metadataOnly() {
	c.MCP = nil
	c.Skills = SkillLaunchConfig{}
	c.DisabledNativeMCP = nil
	for _, s := range c.nativeServers() {
		if s.Status == "native" {
			c.DisabledNativeMCP = append(c.DisabledNativeMCP, s.Name)
		}
	}
}
