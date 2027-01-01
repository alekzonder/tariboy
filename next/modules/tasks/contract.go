package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
)

type revisionView struct {
	Revision string `json:"revision"`
}

func (s *server) readRevision(_ context.Context, call moduleproto.Invocation) (revisionView, error) {
	a, err := actor(call.Caller)
	if err != nil || !a.Operator {
		return revisionView{}, publicError("revision", store.ErrForbidden)
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(call.Params, &params) != nil || params == nil || len(params) != 0 {
		return revisionView{}, &rpckit.Error{Code: -32602, Message: "expected an empty object"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return revisionView{Revision: s.revision}, nil
}

func (s *server) registerServices(reg *rpckit.Registry) (moduleproto.Contract, error) {
	if err := rpckit.Register(reg, "items.revision", s.readRevision); err != nil {
		return moduleproto.Contract{}, err
	}
	empty, err := parameterSchema(nil)
	if err != nil {
		return moduleproto.Contract{}, err
	}
	params := map[string]json.RawMessage{"items.revision": empty}
	for _, b := range manifest.Commands {
		if err := s.registerAction(reg, b); err != nil {
			return moduleproto.Contract{}, err
		}
		schema, err := parameterSchema(b.Command.Fields)
		if err != nil {
			return moduleproto.Contract{}, fmt.Errorf("%s: %w", b.Method, err)
		}
		params[b.Method] = schema
	}
	methods := reg.Methods()
	// The private channel wraps each public command in an authenticated Invocation.
	for i, m := range methods {
		methods[i].Params = params[m.Name]
		if m.Name == "items.revision" {
			methods[i].Watch = &rpckit.Watch{Events: []string{"tasks.changed"}}
		}
		if m.Name == "items.list" || m.Name == "items.show" {
			methods[i].Watch = &rpckit.Watch{Events: []string{"tasks.created", "tasks.updated", "tasks.commented"}}
		}
	}
	return moduleproto.NewContract(manifest, "1.3.0", methods)
}

func (s *server) registerAction(reg *rpckit.Registry, b moduleproto.Binding) error {
	switch b.Name {
	case "queues":
		return bind[[]store.Queue](s, reg, b)
	case "queue-create", "queue-mode", "owners":
		return bind[store.Queue](s, reg, b)
	case "list":
		return bind[[]store.Task](s, reg, b)
	case "show", "create", "access", "done", "assign", "move", "update", "dismiss":
		return bind[store.Task](s, reg, b)
	case "comments":
		return bind[[]store.Comment](s, reg, b)
	case "comment":
		return bind[store.Comment](s, reg, b)
	case "goal", "pin", "reset":
		return bind[goalView](s, reg, b)
	default:
		return fmt.Errorf("undeclared result for %q", b.Name)
	}
}

func bind[R any](s *server, reg *rpckit.Registry, b moduleproto.Binding) error {
	return rpckit.Register(reg, b.Method, func(ctx context.Context, call moduleproto.Invocation) (R, error) {
		result, err := s.invoke(ctx, b.Name, call)
		var zero R
		if err != nil {
			return zero, publicError(b.Name, err)
		}
		out, ok := result.(R)
		if !ok {
			return zero, fmt.Errorf("unexpected result for %s", b.Name)
		}
		return out, nil
	})
}

func parameterSchema(fields []commandkit.Field) (json.RawMessage, error) {
	input := map[string]string{}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[store.Input]()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		input[name] = strings.TrimPrefix(f.Type.String(), "*")
	}
	props := map[string]any{}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	var required []string
	for _, f := range fields {
		if input[f.Key] != f.Type || f.Repeatable {
			return nil, fmt.Errorf("input mismatch for %q", f.Key)
		}
		prop := map[string]any{"type": f.Type, "description": f.Help}
		if f.Type == "int" || f.Type == "int64" {
			prop["type"] = "integer"
		}
		if f.Type == "int64" {
			prop["format"] = "int64"
		}
		if len(f.Enum) > 0 {
			prop["enum"] = f.Enum
		}
		if f.Required {
			required = append(required, f.Key)
		}
		props[f.Key] = prop
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return json.Marshal(schema)
}
