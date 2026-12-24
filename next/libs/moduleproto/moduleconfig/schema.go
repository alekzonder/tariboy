package moduleconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"

	"go.yaml.in/yaml/v4"
)

type field struct {
	Type             string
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
		return field{}, errors.New("invalid config/schema.json")
	}
	_, err := f.check("config", map[string]any{})
	return f, err
}

func (f field) check(path string, value any) (any, error) {
	switch f.Type {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected object", path)
		}
		return f.object(path, obj)
	case "integer":
		n, ok := value.(int)
		if !ok {
			return nil, fmt.Errorf("%s: expected integer", path)
		}
		if f.Minimum != nil && n < *f.Minimum || f.Maximum != nil && n > *f.Maximum {
			return nil, fmt.Errorf("%s: outside permitted range", path)
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%s: expected string", path)
		}
		if matched, err := regexp.MatchString(f.Pattern, s); err != nil || !matched {
			return nil, fmt.Errorf("%s: does not match pattern", path)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return nil, fmt.Errorf("%s: expected boolean", path)
		}
	default:
		return nil, fmt.Errorf("%s: unsupported type", path)
	}
	if f.Properties != nil || (f.Pattern != "" && f.Type != "string") || (f.Type != "integer" && (f.Minimum != nil || f.Maximum != nil)) {
		return nil, fmt.Errorf("%s: invalid field schema", path)
	}
	return value, nil
}

func (f field) object(path string, obj map[string]any) (map[string]any, error) {
	if len(f.Properties) == 0 || f.Secret || f.Default != nil || f.Pattern != "" || f.Minimum != nil || f.Maximum != nil {
		return nil, fmt.Errorf("%s: invalid object schema", path)
	}
	for key := range obj {
		if !propertyName.MatchString(key) {
			return nil, fmt.Errorf("%s: invalid key", path)
		}
		if _, ok := f.Properties[key]; !ok {
			return nil, fmt.Errorf("%s.%s: unknown key", path, key)
		}
	}
	out := make(map[string]any)
	for key, child := range f.Properties {
		if !propertyName.MatchString(key) {
			return nil, fmt.Errorf("%s: invalid property name", path)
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
	return nil, fmt.Errorf("config.%s: expected %s", key, f.Type)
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
		return nil, errors.New("config.yaml: expected one YAML mapping without aliases or duplicate keys")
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
