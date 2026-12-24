package clientgen

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/contract"
)

type generator struct {
	client
	ts    bool
	names map[string]bool
	types strings.Builder
}

func (g *generator) declare(name string, schema any) error {
	if g.names[name] {
		return fmt.Errorf("duplicate type %s", name)
	}
	g.names[name] = true
	value, err := g.typ(schema)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if g.ts {
		fmt.Fprintf(&g.types, "export type %s = %s\n", name, value)
	} else {
		fmt.Fprintf(&g.types, "type %s %s\n", name, value)
	}
	return nil
}

func (g *generator) typ(schema any) (string, error) {
	if schema == true {
		return g.dynamic(), nil
	}
	s, ok := schema.(object)
	if !ok {
		return "", fmt.Errorf("expected a schema object")
	}
	if len(s) == 0 {
		return g.dynamic(), nil
	}
	if _, ok := s["$ref"]; ok {
		return g.reference(s)
	}
	for _, key := range []string{"oneOf", "allOf", "anyOf", "not", "$defs", "$id"} {
		if _, ok := s[key]; ok {
			return "", fmt.Errorf("unsupported schema keyword %s", key)
		}
	}
	if g.ts {
		if v := tsLiteral(s); v != "" {
			return v, nil
		}
	}
	if types, ok := s["type"].([]any); ok {
		return g.nullable(s, types)
	}
	return g.primitive(s)
}

func (g *generator) nullable(s object, types []any) (string, error) {
	if len(types) != 2 || !slices.Contains(types, any("null")) {
		return "", fmt.Errorf("expected a nullable type")
	}
	sub := maps.Clone(s)
	sub["type"] = types[0]
	if types[0] == "null" {
		sub["type"] = types[1]
	}
	value, err := g.primitive(sub)
	if g.ts {
		return value + " | null", err
	}
	if sub["type"] == "array" || strings.HasPrefix(value, "map[") {
		return value, err
	}
	return "*" + value, err
}

func (g *generator) primitive(s object) (string, error) {
	switch s["type"] {
	case "integer":
		format := stringAt(s, "format")
		if format == "int64" || format == "uint64" {
			if g.ts {
				return "bigint", nil
			}
			return format, nil
		}
		if g.ts {
			return "number", nil
		}
		return "int", nil
	case "number":
		if g.ts {
			return "number", nil
		}
		return "float64", nil
	case "string":
		return "string", nil
	case "boolean":
		if g.ts {
			return "boolean", nil
		}
		return "bool", nil
	case "array":
		item, err := g.typ(s["items"])
		if err != nil {
			return "", err
		}
		if g.ts {
			return "Array<" + item + ">", nil
		}
		return "[]" + item, nil
	case "object":
		return g.objectType(s)
	}
	return "", fmt.Errorf("unsupported schema %s", literal(s))
}

func (g *generator) dynamic() string {
	if g.ts {
		return "unknown"
	}
	return "json.RawMessage"
}

func (g *generator) objectType(s object) (string, error) {
	props, valid := s["properties"].(object)
	if _, present := s["properties"]; present && !valid {
		return "", fmt.Errorf("invalid properties")
	}
	required, valid := s["required"].([]any)
	if _, present := s["required"]; present && !valid {
		return "", fmt.Errorf("invalid required")
	}
	mandatory := map[string]bool{}
	for _, k := range required {
		name, ok := k.(string)
		if !ok || props[name] == nil || mandatory[name] {
			return "", fmt.Errorf("invalid required field %q", name)
		}
		mandatory[name] = true
	}
	if len(props) == 0 && s["additionalProperties"] != false {
		item := g.dynamic()
		if sub, ok := s["additionalProperties"]; ok {
			var err error
			if item, err = g.typ(sub); err != nil {
				return "", err
			}
		}
		if g.ts {
			return "Record<string, " + item + ">", nil
		}
		return "map[string]" + item, nil
	}
	if g.ts && len(props) == 0 {
		return "Record<string, never>", nil
	}
	seen := map[string]bool{}
	fields := []string{}
	for _, name := range keys(props) {
		if !ident.MatchString(name) || seen[title(name)] {
			return "", fmt.Errorf("invalid or duplicate field %q", name)
		}
		seen[title(name)] = true
		field, err := g.typ(props[name])
		if err != nil {
			return "", err
		}
		optional := !mandatory[name]
		tag := ""
		if g.ts {
			if optional {
				tag = "?"
			}
			fields = append(fields, fmt.Sprintf("%q%s: %s", name, tag, field))
		} else {
			if optional {
				tag = ",omitempty"
				field = "*" + field
			}
			fields = append(fields, fmt.Sprintf("%s %s `json:\"%s%s\"`", title(name), field, name, tag))
		}
	}
	if g.ts {
		return "{ " + strings.Join(fields, "; ") + " }", nil
	}
	return "struct{" + strings.Join(fields, ";") + "}", nil
}

func numeric(schema any) any {
	switch stringAt(schema, "format") {
	case "uint64", "int64":
		return object{"format": stringAt(schema, "format")}
	}
	out := object{}
	if ref := stringAt(schema, "$ref"); ref != "" {
		out["$ref"] = ref
	}
	for _, k := range []string{"items", "additionalProperties"} {
		if sub := get(schema, k); sub != nil {
			if child := numeric(sub); child != nil {
				out[k] = child
			}
		}
	}
	if props, ok := get(schema, "properties").(object); ok {
		values := object{}
		for k, v := range props {
			if child := numeric(v); child != nil {
				values[k] = child
			}
		}
		if len(values) > 0 {
			out["properties"] = values
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (g *generator) codecs() string {
	data := object{}
	for key, value := range g.schemas {
		data[key] = numeric(value)
		if data[key] == nil {
			data[key] = true
		}
	}
	b, _ := json.MarshalIndent(data, "", "  ")
	return string(b)
}

func tsLiteral(s object) string {
	if val, ok := s["const"]; ok {
		return literal(val)
	}
	if values, ok := s["enum"].([]any); ok && len(values) > 0 {
		var options []string
		for _, v := range values {
			options = append(options, literal(v))
		}
		return "(" + strings.Join(options, " | ") + ")"
	}
	return ""
}

func (g *generator) reference(s object) (string, error) {
	name, local := strings.CutPrefix(stringAt(s, "$ref"), contract.Ref)
	if !local || g.schemas[name] == nil || len(s) != 1 {
		return "", fmt.Errorf("invalid schema reference %v", s["$ref"])
	}
	return "Schema" + title(name), nil
}
