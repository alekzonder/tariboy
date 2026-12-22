package tfile

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"gopkg.in/yaml.v3"
)

// Keep the original entry index through inheritance, deduplication and filtering.
type position struct {
	field string
	line  int
}

func (p position) Locate(d *diagnostickit.Diagnostic) *diagnostickit.Diagnostic {
	return d.WithFile(Filename).WithField(p.field).WithLine(p.line)
}

func entry(n yaml.Node, key string, i int) position {
	p := position{field: fmt.Sprintf("%s[%d]", key, i)}
	if n.Kind != yaml.SequenceNode || i >= len(n.Content) {
		return p
	}
	item := n.Content[i]
	p.line = item.Line
	if item.Kind == yaml.MappingNode {
		for k := 0; k < len(item.Content); k += 2 {
			switch item.Content[k].Value {
			case "file", "dir", "url", "git", "runtime":
				p.field += "." + item.Content[k].Value
				p.line = item.Content[k].Line
				return p
			}
		}
	}
	return p
}

func (p PromptEntry) Failure(err error) *diagnostickit.Diagnostic {
	d := diagnostickit.New("image.prompt_invalid", "Cannot load prompt").WithHint("Check the prompt path, file type and size.")
	if errors.Is(err, fs.ErrNotExist) {
		d = diagnostickit.New("image.prompt_not_found", "Prompt file does not exist").WithHint("Create the file or correct the prompt path.")
	}
	// Arbitrary filenames can themselves be credentials.
	switch p.File {
	case "./prompt.md", "./role.md", "./instructions.md":
		d.WithDetail("path", p.File)
	}
	return p.Locate(d.WithCause(err))
}

func (s SkillEntry) Failure(err error) *diagnostickit.Diagnostic {
	return s.Locate(diagnostickit.New("image.skill_invalid", "Cannot load skill").WithHint("Check the skill directory, SKILL.md and file limits.").WithCause(err))
}

var yamlLine = regexp.MustCompile(`^(?:yaml: |  )line ([0-9]+):`)

func decodeFailure(err error, fields map[string]yaml.Node) *diagnostickit.Diagnostic {
	d := diagnostickit.New("image.yaml_invalid", "Malformed YAML").WithHint("Check YAML syntax and indentation.").WithFile(Filename).WithCause(err)
	var typ *yaml.TypeError
	msg := err.Error()
	if errors.As(err, &typ) && len(typ.Errors) > 0 {
		d = schemaFailure("", 0, err)
		msg = "  " + typ.Errors[0]
	}
	if parts := yamlLine.FindStringSubmatch(msg); parts != nil {
		line, _ := strconv.Atoi(parts[1])
		d.WithLine(line)
		if typ != nil {
			if strings.Contains(msg, ": field ") && strings.Contains(msg, " not found in type ") {
				return unknownField(msg, fields, line, err)
			}
			for _, key := range []string{"schema_version", "skills", "prompts", "capabilities", "from", "mcp"} {
				if fields[key].Line == line {
					return schemaFailure(key, line, err)
				}
			}
		}
	}
	return d
}

// A YAML key is user input. Only repeat recognized public names in diagnostics.
func unknownField(msg string, fields map[string]yaml.Node, line int, err error) *diagnostickit.Diagnostic {
	d := schemaFailure("", line, err)
	d.Message = "Unknown configuration field"
	switch {
	case strings.HasSuffix(msg, " in type tfile.File"):
		_, key, _ := strings.Cut(msg, ": field ")
		node := fields[strings.TrimSuffix(key, " not found in type tfile.File")]
		if fields["capabilities"].Kind == 0 && namedEntries(node) {
			return d.WithHint(`Rename this field to "capabilities". Keep the list of name entries.`)
		}
	case strings.HasSuffix(msg, " in type tfile.MCPEntry"):
		return d.WithField("mcp").WithHint("Use name, dir, command and optional args in an MCP entry.")
	case strings.HasSuffix(msg, " in type tfile.SkillEntry"):
		return d.WithField("skills").WithHint("Use dir, git, path, ref, url or only in a skill entry.")
	case strings.HasSuffix(msg, " in type tfile.PromptEntry"):
		return d.WithField("prompts").WithHint("Use file, runtime, git, path, ref, url or only in a prompt entry.")
	case strings.HasSuffix(msg, " in type tfile.Capability"):
		return d.WithField("capabilities").WithHint("Use name in a capability entry.")
	}
	return d.WithHint("Use schema_version, from, capabilities, skills, prompts or mcp at the top level.")
}

func namedEntries(node yaml.Node) bool {
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
		return false
	}
	for _, item := range node.Content {
		if item.Kind != yaml.MappingNode || len(item.Content) != 2 || item.Content[0].Value != "name" {
			return false
		}
	}
	return true
}

// A rule contains only public guidance, never values from the manifest.
type rule string

func (r rule) Error() string { return string(r) }

func schemaFailure(field string, line int, err error) *diagnostickit.Diagnostic {
	hint := "Use a mapping with schema_version 4 or 5."
	section, _, _ := strings.Cut(field, "[")
	switch section {
	case "schema_version":
		hint = "Use schema_version 4 or 5."
	case "from":
		hint = "Use an image reference or a path starting with ./, ../ or /."
	case "capabilities":
		hint = "Use a list of entries with a unique, nonempty name."
	case "mcp":
		hint = "Use schema_version 5 and a list of MCP servers with name, dir, command and optional string args."
	case "skills":
		hint = "Use a list of skills. Specify exactly one of dir, git or url per entry."
	case "prompts":
		hint = "Use a list of prompts. Specify exactly one of file, runtime, git or url per entry."
	}
	if strings.HasSuffix(field, ".runtime") {
		hint = "Use each runtime placeholder at most once. Valid names are " + strings.Join(runtimeNames, ", ") + "."
	}
	if r, ok := err.(rule); ok {
		hint = r.Error()
	}
	return diagnostickit.New("image.schema_invalid", "Invalid image configuration").WithFile(Filename).WithLine(line).WithField(field).WithHint(hint).WithCause(err)
}
