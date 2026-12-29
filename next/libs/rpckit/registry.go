// Package rpckit provides a typed JSON-RPC registry and HTTP and WebSocket transports.
package rpckit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"
)

// Registry is ready to use at its zero value. Handlers may run concurrently.
type Registry struct {
	mu             sync.RWMutex
	methods        map[string]entry
	requestContext func(context.Context, string) (context.Context, func(error))
	fallback       func(context.Context, string, json.RawMessage) (any, error)
}

type Watch struct {
	Events []string `json:"events"`
}

type Method struct {
	Stream *Stream         `json:"stream,omitempty"`
	Watch  *Watch          `json:"watch,omitempty"`
	Name   string          `json:"name"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
}
type entry struct {
	Method
	invoke func(context.Context, json.RawMessage) (any, error)
}

// Schema reflects a public wire type with the same options used by Register.
func Schema[T any]() (json.RawMessage, error) {
	ref := jsonschema.Reflector{Anonymous: true, Mapper: func(t reflect.Type) *jsonschema.Schema {
		if (t.Kind() == reflect.Int64 || t.Kind() == reflect.Uint64) && !reflect.PointerTo(t).Implements(reflect.TypeFor[json.Marshaler]()) {
			return &jsonschema.Schema{Type: "integer", Format: t.Kind().String()}
		}
		return nil
	}}
	return json.Marshal(ref.ReflectFromType(reflect.TypeFor[T]()))
}

func Register[P, R any](r *Registry, name string, fn func(context.Context, P) (R, error)) error {
	return RegisterValidated(r, name, nil, fn)
}

// RegisterValidated checks the wire parameters before decoding them into P.
func RegisterValidated[P, R any](r *Registry, name string, validate func(json.RawMessage) error, fn func(context.Context, P) (R, error)) error {
	if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "rpc.") || fn == nil {
		return errors.New("invalid RPC registration")
	}
	params, err := Schema[P]()
	if err != nil {
		return err
	}
	result, err := Schema[R]()
	if err != nil {
		return err
	}
	invoke := func(ctx context.Context, data json.RawMessage) (any, error) {
		if validate != nil {
			if err := validate(data); err != nil {
				return nil, err
			}
		}
		var in P
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil {
			return nil, invalidParams()
		}
		return fn(ctx, in)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.methods == nil {
		r.methods = make(map[string]entry)
	}
	if _, ok := r.methods[name]; ok {
		return fmt.Errorf("duplicate RPC method %q", name)
	}
	r.methods[name] = entry{Method{Name: name, Params: params, Result: result}, invoke}
	return nil
}

// SetRequestContext decorates each authorized call before invoking its handler.
// The function must be concurrency-safe and derive its result from the supplied context.
func (r *Registry) SetRequestContext(fn func(context.Context) context.Context) {
	if fn == nil {
		r.SetRequestObserver(nil)
		return
	}
	r.SetRequestObserver(func(ctx context.Context, _ string) (context.Context, func(error)) {
		return fn(ctx), nil
	})
}

// SetRequestObserver replaces SetRequestContext. It supplies the registered
// method name (empty for fallback), and finishes once after the handler returns.
func (r *Registry) SetRequestObserver(fn func(context.Context, string) (context.Context, func(error))) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requestContext = fn
}

// SetFallback routes unknown application methods. The host owns authorization.
func (r *Registry) SetFallback(fn func(context.Context, string, json.RawMessage) (any, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallback = fn
}

// Methods returns a sorted local snapshot. Filter it before publishing it to callers.
func (r *Registry) Methods() []Method {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Method, 0, len(r.methods))
	for _, e := range r.methods {
		m := Method{Name: e.Name, Params: bytes.Clone(e.Params), Result: bytes.Clone(e.Result)}
		if e.Stream != nil {
			m.Stream = &Stream{Mode: e.Stream.Mode, EventSchema: bytes.Clone(e.Stream.EventSchema)}
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Method) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (r *Registry) invoke(ctx context.Context, q request) (result any, err error) {
	var finish, observed func(error)
	defer func() {
		if recover() != nil {
			result = nil
			err = internalError()
		}
		if finish != nil {
			finish(err)
		}
		if observed != nil {
			observed(err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !Authorized(ctx) {
		return nil, &Error{Code: -32001, Message: "access denied"}
	}
	if r != nil && !strings.HasPrefix(q.Method, "rpc.") {
		r.mu.RLock()
		e, ok := r.methods[q.Method]
		fallback := r.fallback
		decorate := r.requestContext
		r.mu.RUnlock()
		if decorate != nil {
			ctx, finish = decorate(ctx, e.Name)
		}
		if observe, _ := ctx.Value(observerKey{}).(requestObserver); observe != nil {
			ctx, observed = observe(ctx, e.Name)
		}
		if ok {
			return e.invoke(ctx, q.Params)
		}
		if fallback != nil {
			return fallback(ctx, q.Method, q.Params)
		}
	}
	return nil, &Error{Code: -32601, Message: "method not found"}
}

func (r *Registry) Call(ctx context.Context, method string, params, result any) error {
	q, err := newRequest(ctx, method, params, nil)
	if err != nil {
		return err
	}
	res := r.dispatch(ctx, q)
	if ctx.Err() != nil && ctx.Value(longCallKey{}) != method {
		return ctx.Err()
	}
	return res.decode(result)
}

func (r *Registry) Notify(ctx context.Context, method string, params any) error {
	return r.Call(ctx, method, params, nil)
}

type authorizationKey struct{}

// WithAuthorization guards handler invocations and transport writes.
// The check must be safe to run concurrently throughout the connection.
func WithAuthorization(ctx context.Context, check func() bool) context.Context {
	return context.WithValue(ctx, authorizationKey{}, check)
}

// Authorized rechecks the credential before an operation commits private data.
func Authorized(ctx context.Context) bool {
	check, ok := ctx.Value(authorizationKey{}).(func() bool)
	return !ok || (check != nil && check())
}
