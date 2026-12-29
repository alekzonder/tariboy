package rpckit

import (
	"context"
	"regexp"
)

type traceKey struct{}
type parent struct {
	value    string
	outgoing bool
}

var parentPattern = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// WithTraceparent explicitly propagates a W3C version 00 parent on this call.
// Incoming values are not automatically forwarded to other peers.
func WithTraceparent(ctx context.Context, value string) context.Context {
	return withParent(ctx, value, true)
}

func withParent(ctx context.Context, value string, outgoing bool) context.Context {
	if len(value) != 55 || !parentPattern.MatchString(value) || value[3:35] == "00000000000000000000000000000000" || value[36:52] == "0000000000000000" {
		if ctx.Value(traceKey{}) == nil {
			return ctx
		}
		value = ""
	}
	return context.WithValue(ctx, traceKey{}, parent{value, outgoing})
}

// Traceparent returns the call's trace context. It is not an authenticated identity.
func Traceparent(ctx context.Context) string {
	p, _ := ctx.Value(traceKey{}).(parent)
	return p.value
}

func outgoingParent(ctx context.Context) string {
	p, _ := ctx.Value(traceKey{}).(parent)
	if p.outgoing {
		return p.value
	}
	return ""
}
