// Package contract builds the same public OpenRPC documents offline and at runtime.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const CoreVersion = "1.13.0"
const Version = "1.1.0"
const Ref = "#/components/schemas/"

type Source struct {
	Version  string
	Methods  []rpckit.Method
	Commands map[string]*commandkit.Command
}

type Document struct {
	OpenRPC    string            `json:"openrpc"`
	Info       map[string]string `json:"info"`
	APIs       map[string]string `json:"x-tariboy-apis"`
	Untyped    []string          `json:"x-tariboy-untyped-modules,omitempty"`
	Methods    []Method          `json:"methods"`
	Components struct {
		Schemas map[string]any `json:"schemas"`
	} `json:"components"`
}
type Method struct {
	Name           string       `json:"name"`
	Summary        string       `json:"summary,omitempty"`
	ParamStructure string       `json:"paramStructure"`
	Params         []Descriptor `json:"params"`
	Result         *Descriptor  `json:"result,omitempty"`
	Errors         []RPCError   `json:"errors,omitempty"`
	Transports     []string     `json:"x-tariboy-transports"`
	Stream         *Stream      `json:"x-tariboy-stream,omitempty"`
	Watch          *Watch       `json:"x-tariboy-watch,omitempty"`
	Direction      string       `json:"x-tariboy-direction,omitempty"`
}
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type Stream struct {
	Mode        string `json:"mode"`
	EventSchema any    `json:"eventSchema"`
}
type Watch struct {
	Events    []string `json:"events,omitempty"`
	Subscribe string   `json:"subscribe"`
	Notify    string   `json:"notify"`
	Cancel    string   `json:"cancel"`
}
type Descriptor struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Schema   any    `json:"schema"`
}

func Build(owner string, sources map[string]Source) (Document, error) {
	d := Document{OpenRPC: "1.4.0", Info: map[string]string{"title": owner, "version": sources[owner].Version}, APIs: map[string]string{}}
	d.Components.Schemas = map[string]any{}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		src := sources[name]
		if src.Version == "" {
			d.Untyped = append(d.Untyped, name)
			continue
		}
		d.APIs[name] = src.Version
		for _, decl := range src.Methods {
			if seen[decl.Name] {
				return Document{}, fmt.Errorf("duplicate RPC %q", decl.Name)
			}
			seen[decl.Name] = true
			m, err := d.method(name, decl, src.Commands[decl.Name])
			if err != nil {
				return Document{}, fmt.Errorf("%s: %w", decl.Name, err)
			}
			d.Methods = append(d.Methods, m)
		}
	}
	d.Components.Schemas = d.UsedSchemas()
	for _, schema := range d.Components.Schemas {
		nullableCollections(schema, false)
	}
	for _, m := range d.Methods {
		if m.Stream != nil {
			nullableCollections(m.Stream.EventSchema, true)
		}
		if m.Result != nil {
			nullableCollections(m.Result.Schema, true)
		}
		if m.Direction == "server-to-client" {
			for _, p := range m.Params {
				nullableCollections(p.Schema, p.Required)
			}
		}
	}
	slices.SortFunc(d.Methods, func(a, b Method) int { return strings.Compare(a.Name, b.Name) })
	return d, nil
}

func (d *Document) method(owner string, decl rpckit.Method, cmd *commandkit.Command) (Method, error) {
	m := Method{Name: decl.Name, ParamStructure: "by-name", Params: []Descriptor{}, Transports: []string{"http", "ws"}}
	namespace, service, ok := strings.Cut(decl.Name, ".")
	if !ok || namespace != owner && !(owner == "core" && namespace == "daemon") {
		return m, fmt.Errorf("invalid method owner")
	}
	service, _, _ = strings.Cut(service, ".")
	prefix := namespace + "." + service
	input, err := d.schema(prefix, decl.Params)
	if err != nil {
		return m, err
	}
	in, _ := input.(map[string]any)
	if ref, ok := in["$ref"].(string); ok {
		in, _ = d.Components.Schemas[strings.TrimPrefix(ref, Ref)].(map[string]any)
	}
	if in["type"] != "object" {
		return m, fmt.Errorf("named params require an object")
	}
	if err = m.parameters(in, cmd); err != nil {
		return m, err
	}
	if decl.Stream != nil {
		event, err := d.schema(prefix, decl.Stream.EventSchema)
		if err != nil || !rpckit.ValidStreamMode(decl.Stream.Mode) {
			return m, fmt.Errorf("invalid stream declaration")
		}
		m.Stream = &Stream{Mode: decl.Stream.Mode, EventSchema: event}
	}
	if decl.Watch != nil {
		m.Watch = &Watch{Subscribe: "daemon.watch", Notify: "daemon.changed", Cancel: "daemon.unwatch", Events: decl.Watch.Events}
	}
	switch decl.Name {
	case "daemon.restart":
		m.Transports = []string{"http"}
	case "daemon.streamed", "daemon.changed", "core.thread.events":
		m.Transports = []string{"ws"}
		m.Direction = "server-to-client"
		return m, nil
	case "daemon.stream", "daemon.watch", "daemon.unwatch", "core.thread.watch":
		m.Transports = []string{"ws"}
	}
	result, err := d.schema(prefix, decl.Result)
	if err != nil {
		return m, err
	}
	m.Result = &Descriptor{Name: "result", Schema: result, Required: true}
	m.Errors = []RPCError{{-32602, "Invalid params"}, {-32000, "Application error"}, {-32003, "Access denied or provider unavailable"}}
	if owner != "core" {
		m.Errors = append(m.Errors, RPCError{-32005, "Incompatible API"})
	}
	return m, nil
}

func (m *Method) parameters(in map[string]any, cmd *commandkit.Command) error {
	props, _ := in["properties"].(map[string]any)
	required, _ := in["required"].([]any)
	if cmd != nil {
		m.Summary = cmd.Summary
		if cmd.Watchable {
			m.Watch = &Watch{Subscribe: "daemon.watch", Notify: "daemon.changed", Cancel: "daemon.unwatch"}
		}
		required = nil
		allowed := make(map[string]any)
		for _, field := range cmd.Fields {
			if _, ok := props[field.Key]; !ok {
				return fmt.Errorf("missing parameter %s", field.Key)
			}
			allowed[field.Key] = props[field.Key]
			if len(field.Enum) > 0 {
				if schema, ok := props[field.Key].(map[string]any); ok {
					schema["enum"] = field.Enum
				}
			}
			if field.Required {
				required = append(required, field.Key)
			}
		}
		props = allowed
	}
	for _, key := range slices.Sorted(maps.Keys(props)) {
		schema := props[key]
		if schema == true {
			schema = map[string]any{}
		}
		m.Params = append(m.Params, Descriptor{key, slices.Contains(required, any(key)), schema})
	}
	slices.SortStableFunc(m.Params, func(a, b Descriptor) int {
		if a.Required == b.Required {
			return 0
		}
		if a.Required {
			return -1
		}
		return 1
	})
	return nil
}

// Lift per-type Draft 2020-12 definitions to owner-scoped Draft 7 references.
func (d *Document) schema(owner string, raw json.RawMessage) (any, error) {
	var root any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	obj, _ := root.(map[string]any)
	defs, _ := obj["$defs"].(map[string]any)
	delete(obj, "$schema")
	delete(obj, "$defs")
	prefix := owner + "."
	if err := rewrite(root, prefix, defs); err != nil {
		return nil, err
	}
	for key, value := range defs {
		if err := rewrite(value, prefix, defs); err != nil {
			return nil, err
		}
		name := prefix + key
		if old, ok := d.Components.Schemas[name]; ok {
			a, _ := json.Marshal(old)
			b, _ := json.Marshal(value)
			if !bytes.Equal(a, b) {
				return nil, fmt.Errorf("ambiguous component %s", name)
			}
		}
		d.Components.Schemas[name] = value
	}
	if root == true {
		return map[string]any{}, nil
	}
	return root, nil
}

func rewrite(v any, prefix string, defs map[string]any) error {
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "$ref" {
				ref, _ := child.(string)
				name, ok := strings.CutPrefix(ref, "#/$defs/")
				if !ok || defs[name] == nil || len(value) != 1 {
					return fmt.Errorf("invalid schema reference %q", ref)
				}
				value[key] = Ref + prefix + name
			} else if strings.HasPrefix(key, "$") || key == "prefixItems" || strings.HasPrefix(key, "unevaluated") {
				return fmt.Errorf("unsupported schema keyword %q", key)
			} else if err := rewrite(child, prefix, defs); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := rewrite(child, prefix, defs); err != nil {
				return err
			}
		}
	}
	return nil
}

// UsedSchemas excludes private fields of parameter types filtered by commandkit.
func (d Document) UsedSchemas() map[string]any {
	used := map[string]any{}
	var visit func(any)
	visit = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				key := strings.TrimPrefix(ref, Ref)
				if _, found := used[key]; !found {
					used[key] = d.Components.Schemas[key]
					visit(used[key])
				}
			}
			for _, v := range x {
				visit(v)
			}
		case []any:
			for _, v := range x {
				visit(v)
			}
		}
	}
	for _, m := range d.Methods {
		for _, p := range m.Params {
			visit(p.Schema)
		}
		if m.Result != nil {
			visit(m.Result.Schema)
		}
		if m.Stream != nil {
			visit(m.Stream.EventSchema)
		}
	}
	return used
}

// Go encodes nil slices and maps as null unless omitempty drops the field.
func nullableCollections(schema any, required bool) {
	obj, ok := schema.(map[string]any)
	if !ok {
		return
	}
	if required && (obj["type"] == "array" || obj["type"] == "object" && obj["properties"] == nil && obj["additionalProperties"] != false) {
		obj["type"] = []any{obj["type"], "null"}
	}
	fields, _ := obj["properties"].(map[string]any)
	names, _ := obj["required"].([]any)
	for name, field := range fields {
		nullableCollections(field, slices.Contains(names, any(name)))
	}
	nullableCollections(obj["items"], true)
	nullableCollections(obj["additionalProperties"], true)
}
