package skillkit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxSkillNameLength = 64

var skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type frontmatter struct {
	Name, Description string
}

func frontmatterBytes(body []byte) ([]byte, error) {
	if !bytes.HasPrefix(body, []byte("---\n")) && !bytes.HasPrefix(body, []byte("---\r\n")) {
		return nil, errors.New("SKILL.md must start with YAML frontmatter")
	}
	lines := bytes.SplitAfter(body, []byte("\n"))
	if len(lines) < 2 {
		return nil, errors.New("SKILL.md frontmatter is not closed")
	}
	start := len(lines[0])
	offset := start
	for _, line := range lines[1:] {
		trimmed := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if bytes.Equal(trimmed, []byte("---")) {
			return body[start:offset], nil
		}
		offset += len(line)
	}
	return nil, errors.New("SKILL.md frontmatter is not closed")
}

func rejectUnsafeYAML(node *yaml.Node) error {
	if node == nil {
		return errors.New("empty YAML frontmatter")
	}
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return errors.New("YAML anchors and aliases are not allowed in SKILL.md frontmatter")
	}
	for _, child := range node.Content {
		if err := rejectUnsafeYAML(child); err != nil {
			return err
		}
	}
	return nil
}

func isStringScalar(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!str"
}

func parseFrontmatter(body []byte) (frontmatter, error) {
	raw, err := frontmatterBytes(body)
	if err != nil {
		return frontmatter{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return frontmatter{}, fmt.Errorf("parse SKILL.md frontmatter: %w", err)
	}
	if err := rejectUnsafeYAML(&doc); err != nil {
		return frontmatter{}, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return frontmatter{}, errors.New("SKILL.md frontmatter must be a YAML mapping")
	}
	var trailing yaml.Node
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = errors.New("multiple YAML documents are not allowed")
		}
		return frontmatter{}, fmt.Errorf("parse SKILL.md frontmatter: %w", err)
	}
	// Leave harness-specific values in the original document, regardless of type.
	var out frontmatter
	fields := doc.Content[0].Content
	seen := make(map[string]bool)
	for i := 0; i < len(fields); i += 2 {
		key, value := fields[i], fields[i+1]
		if !isStringScalar(key) {
			continue
		}
		if seen[key.Value] {
			return frontmatter{}, errors.New("duplicate SKILL.md frontmatter key")
		}
		seen[key.Value] = true
		if !isStringScalar(value) {
			continue
		}
		switch key.Value {
		case "name":
			out.Name = strings.TrimSpace(value.Value)
		case "description":
			out.Description = strings.TrimSpace(value.Value)
		}
	}
	if !ValidName(out.Name) {
		return frontmatter{}, fmt.Errorf("invalid Agent Skill name %q", out.Name)
	}
	if out.Description == "" {
		return frontmatter{}, errors.New("SKILL.md requires a nonempty string description")
	}
	return out, nil
}

// ReadMeta parses and validates the frontmatter of a SKILL.md body and returns
// its name and description. It reads nothing but the bytes it is given.
func ReadMeta(body []byte) (name, description string, err error) {
	fm, err := parseFrontmatter(body)
	if err != nil {
		return "", "", err
	}
	return fm.Name, fm.Description, nil
}

// ValidName checks the 64-character limit and ASCII syntax of an Agent Skill name.
func ValidName(name string) bool {
	return len(name) <= maxSkillNameLength && skillNamePattern.MatchString(name)
}
