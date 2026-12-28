// Package promptkit reads and writes a single Markdown prompt with YAML metadata.
package promptkit

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const MaxBytes = 4 << 20

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

type Prompt struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
	Body        string `yaml:"-"`
}

func (p Prompt) validate() error {
	if !validName.MatchString(p.Name) {
		return errors.New("invalid or missing prompt name")
	}
	if strings.TrimSpace(p.Body) == "" {
		return errors.New("empty prompt body")
	}
	if !utf8.ValidString(p.Body) || !utf8.ValidString(p.Description) || strings.ContainsRune(p.Body, 0) {
		return errors.New("invalid prompt text")
	}
	return nil
}

// Parse retains the body exactly as written, including its line endings.
func Parse(data []byte) (Prompt, error) {
	if len(data) > MaxBytes {
		return Prompt{}, errors.New("prompt exceeds 4 MiB")
	}
	first, rest, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(bytes.TrimSuffix(first, []byte("\r"))) != "---" {
		return Prompt{}, errors.New("missing prompt frontmatter")
	}
	for remaining := rest; len(remaining) > 0; {
		line, tail, _ := bytes.Cut(remaining, []byte("\n"))
		if string(bytes.TrimSuffix(line, []byte("\r"))) == "---" {
			p, err := metadata(rest[:len(rest)-len(remaining)])
			if err != nil {
				return Prompt{}, err
			}
			p.Body = string(tail)
			if err = p.validate(); err != nil {
				return Prompt{}, err
			}
			return p, nil
		}
		remaining = tail
	}
	return Prompt{}, errors.New("unclosed prompt frontmatter")
}

func metadata(header []byte) (Prompt, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(header))
	if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || doc.Content[0].Anchor != "" {
		return Prompt{}, errors.New("invalid prompt frontmatter")
	}
	for i, node := range doc.Content[0].Content {
		if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Anchor != "" {
			return Prompt{}, errors.New("prompt metadata must contain plain string fields")
		}
		if i%2 == 0 && node.Value != "name" && node.Value != "description" {
			return Prompt{}, errors.New("unknown prompt field")
		}
	}
	var p Prompt
	if err := dec.Decode(&yaml.Node{}); err != io.EOF {
		return Prompt{}, errors.New("expected a single YAML document")
	}
	if err := doc.Decode(&p); err != nil {
		return Prompt{}, errors.New("invalid prompt fields")
	}
	return p, nil
}

// Marshal writes the metadata separately from the editable Markdown body.
func Marshal(p Prompt) ([]byte, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	header, err := yaml.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(header)+len(p.Body)+8 > MaxBytes {
		return nil, errors.New("prompt exceeds 4 MiB")
	}
	return []byte("---\n" + string(header) + "---\n" + p.Body), nil
}
