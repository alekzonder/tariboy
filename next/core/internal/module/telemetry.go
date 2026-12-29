package module

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

const telemetryMethod = "core.telemetry"

func (h Hooks) begin(ctx context.Context, name string) (context.Context, func(error)) {
	if h.Begin == nil {
		return ctx, func(error) {}
	}
	return h.Begin(ctx, name)
}

func (h Hooks) outgoing(ctx context.Context) context.Context {
	if h.ProcessPolicy.Tracing {
		return rpckit.WithTraceparent(ctx, observe.Parent(ctx))
	}
	return rpckit.WithTraceparent(ctx, "")
}

func (h Hooks) collecting() bool {
	return h.Collect != nil && (h.ProcessPolicy.Tracing || h.ProcessPolicy.Logs)
}

type batchLimit struct {
	mu    sync.Mutex
	until time.Time
	count int
}

func (l *batchLimit) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if !now.Before(l.until) {
		l.until = now.Add(time.Minute)
		l.count = 0
	}
	if l.count >= 600 {
		return false
	}
	l.count++
	return true
}

func (h *Host) callbacks(reg *rpckit.Registry, s *Session, published <-chan struct{}) error {
	// A provider can call back as soon as the WebSocket upgrade completes.
	reg.SetRequestObserver(func(ctx context.Context, method string) (context.Context, func(error)) {
		select {
		case <-published:
		case <-ctx.Done():
			return ctx, nil
		case <-s.Context.Done():
			return ctx, nil
		}
		parent := rpckit.Traceparent(ctx)
		if parent != "" {
			ctx = rpckit.WithTraceparent(ctx, "")
		}
		if method == telemetryMethod || !h.hooks.collecting() {
			return ctx, nil
		}
		if h.hooks.ProcessPolicy.Tracing {
			ctx = observe.Extract(ctx, parent)
		}
		return h.hooks.begin(ctx, "core.module.callback")
	})
	if !h.hooks.collecting() {
		return nil
	}
	type submission struct {
		Records json.RawMessage `json:"records"`
	}
	var limit batchLimit
	return rpckit.Register(reg, telemetryMethod, func(ctx context.Context, b submission) (bool, error) {
		if len(b.Records) == 0 || len(b.Records) > 64<<10 || !limit.allow() || ctx.Err() != nil || h.Ready(s.Manifest.Name) != s {
			return false, service.Denied()
		}
		if h.hooks.Collect(b.Records, "provider") != nil {
			return false, service.Denied()
		}
		return true, nil
	})
}
