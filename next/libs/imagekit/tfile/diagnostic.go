package tfile

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"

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
			for _, key := range []string{"schema_version", "image_version", "skills", "prompts", "capabilities", "extends"} {
				if fields[key].Line == line {
					return schemaFailure(key, line, err)
				}
			}
		}
	}
	return d
}

func schemaFailure(field string, line int, err error) *diagnostickit.Diagnostic {
	hint := "Check field names and values against schema 2 or 3."
	switch field {
	case "schema_version":
		hint = "Use schema_version 2 or 3."
	case "image_version":
		hint = "Use a semantic version such as 1.0.0."
	}
	return diagnostickit.New("image.schema_invalid", "Invalid image configuration").WithFile(Filename).WithLine(line).WithField(field).WithHint(hint).WithCause(err)
}
