package moduleproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// ContractMethod is private to the launch handshake, outside service namespaces.
const ContractMethod = "openrpc"

// Contract carries only public, fully qualified service declarations.
// A zero value in a host snapshot identifies a legacy provider.
type Contract struct {
	Version string          `json:"version"`
	Methods []rpckit.Method `json:"methods"`
}

// NewContract qualifies local service methods and checks the same payload the host receives.
func NewContract(m Manifest, version string, methods []rpckit.Method) (Contract, error) {
	c := Contract{Version: version, Methods: slices.Clone(methods)}
	for i := range c.Methods {
		c.Methods[i].Name = m.Name + "." + c.Methods[i].Name
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return Contract{}, err
	}
	return DecodeContract(m, raw)
}

func (c Contract) Register(r *rpckit.Registry) error {
	return rpckit.Register(r, ContractMethod, func(context.Context, struct{}) (Contract, error) { return c, nil })
}

// DecodeContract rejects extra protocol metadata and schemas that cannot be published.
func DecodeContract(m Manifest, raw []byte) (Contract, error) {
	const envelope = `{"jsonrpc":"2.0","id":18446744073709551615,"result":}`
	if len(raw)+len(envelope) > rpckit.MaxMessageSize || !json.Valid(raw) {
		return Contract{}, errors.New("oversized or invalid module contract")
	}
	var c Contract
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return Contract{}, err
	}
	if err := checkObjectKeys(json.NewDecoder(bytes.NewReader(raw)), 3); err != nil {
		return Contract{}, err
	}
	if !rpckit.ValidAPIVersion(c.Version) || c.Methods == nil {
		return Contract{}, errors.New("invalid API version or methods")
	}
	expected := map[string]bool{}
	for _, s := range m.Services {
		for _, method := range s.Methods {
			expected[m.Name+"."+s.Name+"."+method] = true
		}
	}
	components := map[string][]byte{}
	for _, method := range c.Methods {
		if !expected[method.Name] {
			return Contract{}, fmt.Errorf("unexpected or duplicate method %q", method.Name)
		}
		delete(expected, method.Name)
		if method.Watch != nil {
			if err := m.validateWatch(method.Watch.Events); err != nil {
				return Contract{}, fmt.Errorf("%s: %w", method.Name, err)
			}
		}
		prefix := method.Name[:strings.LastIndexByte(method.Name, '.')] + "."
		schemas := []json.RawMessage{method.Params, method.Result}
		if method.Stream != nil {
			if !rpckit.ValidStreamMode(method.Stream.Mode) {
				return Contract{}, fmt.Errorf("%s: invalid stream mode", method.Name)
			}
			schemas = append(schemas, method.Stream.EventSchema)
		}
		for i, schema := range schemas {
			if err := checkSchema(schema, i == 0, prefix, components); err != nil {
				return Contract{}, fmt.Errorf("%s: %w", method.Name, err)
			}
		}
	}
	if len(expected) != 0 {
		return Contract{}, errors.New("missing declared service methods")
	}
	return c, nil
}

func (m Manifest) validateWatch(events []string) error {
	if !slices.Contains(m.Permissions.Methods, "core.event.publish") {
		return errors.New("watch requires core.event.publish permission")
	}
	if len(events) == 0 {
		return errors.New("watch requires events")
	}
	seen := map[string]bool{}
	for _, event := range events {
		local, ok := strings.CutPrefix(event, m.Name+".")
		if !ok || !identifier.MatchString(local) || !slices.Contains(m.Events, local) || seen[event] {
			return fmt.Errorf("invalid or duplicate watch event %q", event)
		}
		seen[event] = true
	}
	return nil
}

var componentName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func checkSchema(raw []byte, params bool, prefix string, components map[string][]byte) error {
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&root) != nil || root == nil {
		return errors.New("expected JSON schema object")
	}
	defs, ok := root["$defs"].(map[string]any)
	if _, present := root["$defs"]; present && !ok {
		return errors.New("invalid schema definitions")
	}
	if dialect, present := root["$schema"]; present && dialect != "https://json-schema.org/draft/2020-12/schema" {
		return errors.New("unsupported schema dialect")
	}
	delete(root, "$defs")
	delete(root, "$schema")
	for name, value := range defs {
		if def, ok := value.(map[string]any); !ok || def["$ref"] != nil || !componentName.MatchString(name) {
			return fmt.Errorf("invalid schema component %q", name)
		}
		if err := checkNode(value, defs); err != nil {
			return err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if prev := components[prefix+name]; prev != nil && !bytes.Equal(prev, encoded) {
			return fmt.Errorf("conflicting schema component %q", name)
		}
		components[prefix+name] = encoded
	}
	if err := checkNode(root, defs); err != nil {
		return err
	}
	if ref, ok := root["$ref"].(string); ok {
		root, _ = defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
	}
	if params && root["type"] != "object" {
		return errors.New("expected named parameters")
	}
	return nil
}

// Definitions are checked once, so recursive references do not trigger traversal.
func checkNode(value any, defs map[string]any) error {
	if value == true { // Dynamic fields such as json.RawMessage.
		return nil
	}
	node, ok := value.(map[string]any)
	if !ok {
		return errors.New("expected schema object")
	}
	if len(node) == 0 {
		return nil
	}
	if v, present := node["$ref"]; present {
		ref, _ := v.(string)
		name, local := strings.CutPrefix(ref, "#/$defs/")
		if !local || defs[name] == nil || len(node) != 1 {
			return errors.New("invalid schema reference")
		}
		return nil
	}
	kind, _ := node["type"].(string)
	for key, v := range node {
		if !validKeyword(kind, key, v) {
			return fmt.Errorf("unsupported or invalid schema keyword %q", key)
		}
	}
	switch kind {
	case "string", "integer", "number", "boolean":
		return nil
	case "array":
		return checkNode(node["items"], defs)
	case "object":
		return checkObject(node, defs)
	default:
		return fmt.Errorf("unsupported schema type %q", kind)
	}
}

func checkObject(node, defs map[string]any) error {
	props, ok := node["properties"].(map[string]any)
	if _, present := node["properties"]; present && !ok {
		return errors.New("invalid schema properties")
	}
	for name, prop := range props {
		if !componentName.MatchString(name) || keyReserved(name) {
			return fmt.Errorf("invalid schema field %q", name)
		}
		if err := checkNode(prop, defs); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
	}
	if v, present := node["required"]; present {
		required, ok := v.([]any)
		if !ok {
			return errors.New("expected required array")
		}
		seen := map[string]bool{}
		for _, item := range required {
			key, ok := item.(string)
			if !ok || props[key] == nil || seen[key] {
				return errors.New("invalid or duplicate required property")
			}
			seen[key] = true
		}
	}
	if extra, present := node["additionalProperties"]; present && extra != false {
		return checkNode(extra, defs)
	}
	return nil
}

func keyReserved(name string) bool {
	return name == "prefixItems" || strings.HasPrefix(name, "unevaluated") || strings.HasPrefix(name, "x-tariboy-")
}

func validKeyword(kind, key string, v any) bool {
	switch key {
	case "type":
		return true
	case "title", "description", "format", "contentEncoding", "contentMediaType", "pattern":
		_, ok := v.(string)
		return ok
	case "properties", "required", "additionalProperties":
		return kind == "object"
	case "items":
		return kind == "array"
	case "maximum", "minimum", "exclusiveMaximum", "exclusiveMinimum", "multipleOf":
		_, ok := v.(json.Number)
		return ok
	case "minItems", "maxItems", "minLength", "maxLength", "minProperties", "maxProperties":
		n, ok := v.(json.Number)
		i, err := n.Int64()
		return ok && err == nil && i >= 0
	case "uniqueItems":
		_, ok := v.(bool)
		return kind == "array" && ok
	case "enum", "examples":
		values, ok := v.([]any)
		if !ok || len(values) == 0 {
			return false
		}
		seen := map[any]bool{}
		for _, value := range values {
			if !literal(kind, value) || seen[value] {
				return false
			}
			seen[value] = true
		}
		return true
	case "const", "default":
		return literal(kind, v)
	}
	return false
}

func literal(kind string, v any) bool {
	switch v.(type) {
	case string:
		return kind == "string"
	case bool:
		return kind == "boolean"
	case json.Number:
		return kind == "integer" || kind == "number"
	}
	return false
}
