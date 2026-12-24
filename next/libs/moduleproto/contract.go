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
		prefix := method.Name[:strings.LastIndexByte(method.Name, '.')] + "."
		for i, schema := range []json.RawMessage{method.Params, method.Result} {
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

var componentName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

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
		if _, ok := value.(map[string]any); !ok || !componentName.MatchString(name) {
			return fmt.Errorf("invalid schema component %q", name)
		}
		if err := checkReferences(value, defs); err != nil {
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
	if err := checkReferences(root, defs); err != nil {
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

func checkReferences(v any, defs map[string]any) error {
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "$ref" {
				ref, _ := child.(string)
				name, ok := strings.CutPrefix(ref, "#/$defs/")
				if !ok || defs[name] == nil || len(value) != 1 {
					return errors.New("invalid schema reference")
				}
			} else if strings.HasPrefix(key, "$") || strings.HasPrefix(key, "x-tariboy-") || key == "prefixItems" || strings.HasPrefix(key, "unevaluated") {
				return fmt.Errorf("unsupported schema keyword %q", key)
			} else if err := checkReferences(child, defs); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := checkReferences(child, defs); err != nil {
				return err
			}
		}
	}
	return nil
}
