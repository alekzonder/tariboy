package shim

import (
	"context"

	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

const telemetryMethod = "telemetry"

// Telemetry is part of the private, one-shot launch frame.
type Telemetry struct {
	Policy      observe.Policy
	Traceparent string `json:",omitempty"`
}

type policyKey struct{}

// WithPolicy binds outgoing shim calls to the current host policy.
func WithPolicy(ctx context.Context, policy observe.Policy) context.Context {
	if current, _ := ctx.Value(policyKey{}).(observe.Policy); current == policy {
		return ctx
	}
	return context.WithValue(ctx, policyKey{}, policy)
}

func Traceparent(ctx context.Context) string {
	if p, _ := ctx.Value(policyKey{}).(observe.Policy); p.Tracing {
		return observe.Parent(ctx)
	}
	return ""
}

func Bootstrap(ctx context.Context) *Telemetry {
	p, _ := ctx.Value(policyKey{}).(observe.Policy)
	if !p.Tracing && !p.Logs {
		return nil
	}
	return &Telemetry{Policy: p, Traceparent: Traceparent(ctx)}
}

func (t *Telemetry) open(ctx context.Context) (context.Context, *observe.Buffer) {
	if t == nil {
		return ctx, nil
	}
	if t.Policy.Tracing {
		ctx = observe.Extract(ctx, t.Traceparent)
	}
	return ctx, observe.New("shim", t.Policy)
}
