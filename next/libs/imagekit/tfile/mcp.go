package tfile

import (
	"io/fs"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"gopkg.in/yaml.v3"
)

const MaxMCPServers = 16

type MCPEntry struct {
	position `yaml:"-"`
	Name     string   `yaml:"name"`
	Dir      string   `yaml:"dir"`
	Command  string   `yaml:"command"`
	Args     []string `yaml:"args,omitempty"`
	BaseDir  string   `yaml:"-"`
}

var mcpName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func mcpPath(p string) bool {
	return fs.ValidPath(p) && p != "." && !strings.ContainsAny(p, "\\\x00")
}

// ValidMCP checks the portable command after stripping an optional leading ./ in YAML.
func ValidMCP(name, command string, args []string) bool {
	if !mcpName.MatchString(name) || !mcpPath(command) {
		return false
	}
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return false
		}
	}
	return true
}

// yaml.v3 otherwise coerces numbers and booleans to strings and skips nulls.
func stringFields(item *yaml.Node) bool {
	if item.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i < len(item.Content); i += 2 {
		key, value := item.Content[i], item.Content[i+1]
		if key.Value == "args" {
			if value.Kind != yaml.SequenceNode {
				return false
			}
			for _, arg := range value.Content {
				if arg.Tag != "!!str" {
					return false
				}
			}
		} else if value.Tag != "!!str" {
			return false
		}
	}
	return true
}

func (f *File) validateMCP(node yaml.Node) error {
	if node.Kind == 0 && len(f.MCP) == 0 {
		return nil
	}
	if f.SchemaVersion != 5 || node.Kind != yaml.SequenceNode || len(node.Content) != len(f.MCP) || len(f.MCP) > MaxMCPServers {
		return schemaFailure("mcp", node.Line, rule("Use schema_version 5 and a list of at most 16 MCP servers."))
	}
	seen := map[string]bool{}
	for i := range f.MCP {
		s := &f.MCP[i]
		s.BaseDir = f.Dir
		s.position = entry(node, "mcp", i)
		if !stringFields(node.Content[i]) || !ValidMCP(s.Name, strings.TrimPrefix(s.Command, "./"), s.Args) || !mcpPath(strings.TrimPrefix(s.Dir, "./")) || seen[s.Name] {
			return schemaFailure("mcp", node.Content[i].Line, rule("Use unique MCP names matching [a-z][a-z0-9_-]{0,31}, relative dir and command paths without .. and string args without NUL."))
		}
		seen[s.Name] = true
	}
	return nil
}

func (f *File) CheckMCPParent(hasMCP bool) error {
	if hasMCP && f.SchemaVersion != 5 {
		return schemaFailure("from", 0, rule("Use schema_version 5 to inherit an image with MCP servers."))
	}
	return nil
}

func (s MCPEntry) Failure(err error) *diagnostickit.Diagnostic {
	return s.Locate(diagnostickit.New("image.mcp_invalid", "Cannot load MCP server").WithHint("Check the directory, executable command, regular files and size limits.").WithCause(err))
}
