package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type activityKey struct{}

// WithActivity installs the operator session check for a direct inbound call.
func WithActivity(ctx context.Context, verify func(bool) bool) context.Context {
	return context.WithValue(ctx, activityKey{}, verify)
}

func active(ctx context.Context) error {
	if verify, ok := ctx.Value(activityKey{}).(func(bool) bool); ok && !verify(true) {
		return &rpckit.Error{Code: -32001, Message: "access denied"}
	}
	return nil
}

// RegisterOperator rechecks activity only after wire validation and decoding.
func RegisterOperator[P, R any](reg *rpckit.Registry, method string, validate func(json.RawMessage) error, fn func(context.Context, P) (R, error)) error {
	return rpckit.RegisterValidated(reg, method, validate, func(ctx context.Context, p P) (R, error) {
		if err := active(ctx); err != nil {
			var zero R
			return zero, err
		}
		return fn(ctx, p)
	})
}

// A fallback name has no registry entry. Only declared provider calls count.
func providerActivity(ctx context.Context, r *core.Runtime, name string) error {
	if ctx.Value(activityKey{}) == nil {
		return nil
	}
	modules, err := r.Modules.List(ctx)
	if err == nil {
		owner, rest, _ := strings.Cut(name, ".")
		service, method, _ := strings.Cut(rest, ".")
		for _, m := range modules {
			if !m.Running || m.Manifest.Name != owner {
				continue
			}
			for _, s := range m.Manifest.Services {
				if s.Name == service && slices.Contains(s.Methods, method) {
					return active(ctx)
				}
			}
		}
	}
	return &rpckit.Error{Code: -32003, Message: "access denied"}
}
