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
	if err := c.validateMCP(); err != nil {
		return err
	}
	if len(req.Skills) == 0 {
		return nil
	}
	req.BridgeDir = filepath.Join(req.ImageSkillsDir, "bridge", c.Harness)
	bridge, err := PlanSkills(c.Harness, req)
	if err != nil {
		return err
	}
	if (c.Harness == "cursor" || c.Harness == "codex" && !DescribeMode(c.Mode).Session) && req.missingSkill(bridge.Launch.PromptPrefix) {
		return ErrUnsupported
	}
	return nil
}

func (c Config) validateMCP() error {
	if len(c.MCP) == 0 {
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
