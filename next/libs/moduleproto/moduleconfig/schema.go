package moduleconfig

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"

	"go.yaml.in/yaml/v4"
)

// ValidationError contains only a field path and a value-free explanation.
type ValidationError struct {
	Field, Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

type field struct {
	Type             string
	Label, Hint      string
	Properties       map[string]field
	Default          any
	Secret           bool
	Pattern          string
	Minimum, Maximum *int
}

var propertyName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

func parseSchema(raw []byte) (field, error) {
	var f field
	// Decode JSON with exact, unique keys. A repeated or differently cased
	// "secret" flag must not silently override the first declaration.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if !json.Valid(raw) || dec.Decode(&f) != nil || f.Type != "object" {
		return field{}, &ValidationError{"assets/config/schema.json", "invalid module schema"}
	}
	_, err := f.check("config", map[string]any{})
	return f, err
}

func (f field) check(path string, value any) (any, error) {
	switch f.Type {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, &ValidationError{path, "expected object"}
		}
		return f.object(path, obj)
	case "integer":
		n, ok := value.(int)
		if !ok {
			return nil, &ValidationError{path, "expected integer"}
		}
		if f.Minimum != nil && n < *f.Minimum || f.Maximum != nil && n > *f.Maximum {
			return nil, &ValidationError{path, "outside permitted range"}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return nil, &ValidationError{path, "expected string"}
		}
		if matched, err := regexp.MatchString(f.Pattern, s); err != nil || !matched {
			return nil, &ValidationError{path, "does not match pattern"}
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return nil, &ValidationError{path, "expected boolean"}
		}
	default:
		return nil, &ValidationError{path, "unsupported type"}
	}
	if f.Properties != nil || (f.Pattern != "" && f.Type != "string") || (f.Type != "integer" && (f.Minimum != nil || f.Maximum != nil)) {
		return nil, &ValidationError{path, "invalid field schema"}
	}
	return value, nil
}

func (f field) object(path string, obj map[string]any) (map[string]any, error) {
	if len(f.Properties) == 0 || f.Secret || f.Default != nil || f.Pattern != "" || f.Minimum != nil || f.Maximum != nil {
		return nil, &ValidationError{path, "invalid object schema"}
	}
	for key := range obj {
		if !propertyName.MatchString(key) {
			return nil, &ValidationError{path, "invalid key"}
		}
		if _, ok := f.Properties[key]; !ok {
			return nil, &ValidationError{path + "." + key, "unknown key"}
		}
	}
	out := make(map[string]any)
	for key, child := range f.Properties {
		if !propertyName.MatchString(key) {
			return nil, &ValidationError{path, "invalid property name"}
		}
		name := path + "." + key
		value, ok := obj[key]
		if !ok {
			if child.Type == "object" {
				value = map[string]any{}
			} else {
				value = child.Default
			}
		}
		checked, err := child.check(name, value)
		if err != nil {
			return nil, err
		}
		out[key] = checked
	}
	return out, nil
}

func (f field) parseValue(key, raw string) (any, error) {
	switch f.Type {
	case "string":
		return raw, nil
	case "integer":
		if n, err := strconv.Atoi(raw); err == nil {
			return n, nil
		}
	case "boolean":
		if raw == "true" || raw == "false" {
			return raw == "true", nil
		}
	}
	return nil, &ValidationError{"config." + key, "expected " + f.Type}
}

func parseYAML(raw []byte) (map[string]any, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	err := dec.Decode(&doc)
	out := map[string]any{}
	if err == io.EOF {
		return out, nil
	}
	if err != nil || dec.Decode(new(yaml.Node)) != io.EOF || !plainYAML(&doc) || doc.Decode(&out) != nil || out == nil {
		return nil, &ValidationError{filename, "expected one YAML mapping without aliases or duplicate keys"}
	}
	return out, nil
}

// An alias could expose a secret under an unrelated public field.
func plainYAML(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode || n.ShortTag() == "!!merge" {
		return false
	}
	for _, child := range n.Content {
		if !plainYAML(child) {
			return false
		}
	}
	return true
}
