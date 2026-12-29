package moduleproto

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func providerObserver(ctx context.Context) (context.Context, *observe.Buffer) {
	var policy observe.Policy
	if json.Unmarshal([]byte(os.Getenv("TARIBOY_MODULE_TELEMETRY")), &policy) != nil {
		return ctx, nil
	}
	b := observe.New("provider", policy)
	if b == nil {
		return ctx, nil
	}
	ctx = rpckit.WithBestEffort(ctx, "core.telemetry")
	return rpckit.WithRequestObserver(ctx, func(ctx context.Context, method string) (context.Context, func(error)) {
		if method == "core.telemetry" {
			return ctx, nil
		}
		parent := rpckit.Traceparent(ctx)
		name := "provider.rpc.call"
		if strings.HasPrefix(method, "stream.") {
			// The host provides a parent on subscription, never on an idle poll.
			if parent == "" {
				return ctx, nil
			}
			name = "provider.rpc.stream"
		}
		if policy.Tracing {
			ctx = observe.Extract(ctx, parent)
		}
		ctx, finish := b.Begin(ctx, name)
		if policy.Tracing {
			ctx = rpckit.WithTraceparent(ctx, observe.Parent(ctx))
		}
		return ctx, finish
	}), b
}

func forwardTelemetry(ctx context.Context, p *rpckit.Peer, b *observe.Buffer) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.Done():
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			if records := b.Drain(); len(records) > 0 {
				_ = p.TryNotify(ctx, "core.telemetry", struct {
					Records json.RawMessage `json:"records"`
				}{records})
			}
		}
	}
}
