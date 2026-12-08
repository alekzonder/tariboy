package modkit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"

	"github.com/alekzonder/tariboy/internal/apischema"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Command is one operator command of a module. The embedded declaration goes
// into the manifest; the daemon registers it, validates the arguments and
// calls the handler through POST /commands/<path>.
type Command struct {
	modproto.Command
	// Handler runs the command and returns its result, which WriteOK wraps.
	Handler func(ctx context.Context, r Request) (any, error)
}

// WithResult declares the result type T of c (a named struct, or a slice of
// one) and fills the result schema and the component schemas of the manifest
// through internal/apischema, the way registry.WithResult does for the daemon.
func WithResult[T any](c Command) Command {
	t := reflect.TypeFor[T]()
	array := t.Kind() == reflect.Slice
	if array {
		t = t.Elem()
	}
	result, schemas := apischema.ResultSchemas(t)
	merged := make(map[string]map[string]any, len(c.Schemas)+len(schemas))
	for k, v := range c.Schemas {
		merged[k] = v
	}
	for k, v := range schemas {
		if old, ok := merged[k]; ok && !reflect.DeepEqual(old, v) {
			panic(fmt.Sprintf("%s result: component schema %s already declared differently", c.Path, k))
		}
		merged[k] = v
	}
	c.Schemas = merged
	c.ResultSchema = result
	if array {
		c.ResultSchema = map[string]any{"type": "array", "items": result}
	}
	return c
}

// Request is one command call: the bound parameters and who called.
type Request struct {
	// Params are the bound command parameters.
	Params map[string]any
	// Caller is "operator" or "agent".
	Caller string
	// Principal is the authenticated principal, for example "user:customer".
	Principal string
	// Agent is the calling agent on an agent route.
	Agent string
	// Iteration is the iteration id of the calling agent.
	Iteration string
}

func badParam(name, msg string) error {
	return Error{Status: 400, Code: "bad_param", Msg: name + " " + msg}
}

// String returns the string parameter name; a missing or empty parameter or
// one of another type is a 400 bad_param error.
func (r Request) String(name string) (string, error) {
	v, ok, err := r.OptString(name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", Error{Status: 400, Code: "missing_param", Msg: "missing required argument: " + name}
	}
	return v, nil
}

// OptString returns the string parameter name and whether it is present and
// not empty.
func (r Request) OptString(name string) (string, bool, error) {
	raw, ok := r.Params[name]
	if !ok || raw == nil {
		return "", false, nil
	}
	s, isString := raw.(string)
	if !isString {
		return "", false, badParam(name, "must be a string")
	}
	return s, s != "", nil
}

// Int returns the integer parameter name; a missing parameter or one that is
// not a whole number is a 400 error.
func (r Request) Int(name string) (int, error) {
	v, ok, err := r.OptInt(name)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, Error{Status: 400, Code: "missing_param", Msg: "missing required argument: " + name}
	}
	return v, nil
}

// OptInt returns the integer parameter name and whether it is present.
func (r Request) OptInt(name string) (int, bool, error) {
	raw, ok := r.Params[name]
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch n := raw.(type) {
	case int:
		return n, true, nil
	case int64:
		return int(n), true, nil
	case float64:
		if n != math.Trunc(n) || math.Abs(n) > 1<<53 {
			return 0, false, badParam(name, "must be a whole number")
		}
		return int(n), true, nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false, badParam(name, "must be a whole number")
		}
		return int(i), true, nil
	}
	return 0, false, badParam(name, "must be a number")
}
