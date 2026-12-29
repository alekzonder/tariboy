package transport

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// RPCName restricts telemetry to known operations. A fallback method name can
// include arbitrary client data, even when it routes to a trusted provider.
func RPCName(name string) bool {
	switch name {
	case "rpc", "RPC request", "operation.finished", "rpc.other", "rpc.stream.first", "rpc.stream.gap", "rpc.stream.recovered", "rpc.stream.finish":
		return true
	}
	method, ok := strings.CutPrefix(name, "rpc.")
	return ok && sharedMethod(method)
}

func (s *Server) traceRPC(ctx context.Context, method, requestID string) (context.Context, func(error)) {
	parent := rpckit.Traceparent(ctx)
	if parent != "" {
		ctx = rpckit.WithTraceparent(ctx, "")
	}
	settings := s.access.Settings
	if settings == nil || !settings.Telemetry.Policy().Tracing || s.access.Recovery || s.access.Kind == Admin {
		return ctx, nil
	}
	if parent != "" {
		ctx = propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": parent})
	}
	transport := "http"
	w := streamFrom(ctx)
	if rpckit.PeerFromContext(ctx) != nil || w != nil {
		transport = "ws"
	}
	if !sharedMethod(method) {
		method = "other"
	}
	name := "rpc." + method
	ctx, span := settings.Telemetry.Provider.Tracer("rpc").Start(ctx, name, trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("request_id", requestID), attribute.String("transport", transport)))
	if w != nil && span.SpanContext().TraceID() != w.link.SpanContext.TraceID() {
		span.AddLink(w.link)
	}
	return ctx, func(err error) {
		defer span.End()
		outcome := "success"
		switch {
		case err == nil:
		case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
			outcome = "canceled"
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			outcome = "timeout"
			span.SetStatus(codes.Error, outcome)
		default:
			outcome = "error"
			span.SetStatus(codes.Error, outcome)
		}
		span.SetAttributes(attribute.String("outcome", outcome))
		if s.access.Logger != nil {
			s.access.Logger.DebugContext(ctx, name, "component", "rpc", "code", "operation.finished", "outcome", outcome, "transport", transport)
		}
	}
}

type subscriptionKey struct{}

// A subscription outlives its RPC. Keep only the originating IDs and
// emit milestones, never a span for each poll or chunk.
type streamTrace struct {
	tracer trace.Tracer
	link   trace.Link
	count  int
	gap    bool
	start  time.Time
}

func streamFrom(ctx context.Context) *streamTrace {
	w, _ := ctx.Value(subscriptionKey{}).(*streamTrace)
	return w
}

func (w *streamTrace) mark(ctx context.Context, name string, err error) {
	if w == nil {
		return
	}
	_, span := w.tracer.Start(ctx, name, trace.WithLinks(w.link), trace.WithTimestamp(w.start),
		trace.WithAttributes(attribute.Int("count", w.count), attribute.Bool("gap", w.gap)))
	w.start = time.Time{}
	if ctx.Err() != nil {
		span.SetAttributes(attribute.String("outcome", "canceled"))
	} else if err != nil {
		span.SetStatus(codes.Error, "error")
	}
	span.End()
}

func delivered(ctx context.Context, gap bool) {
	w := streamFrom(ctx)
	if w == nil {
		return
	}
	w.count++
	switch {
	case w.count == 1:
		w.gap = gap
		w.mark(ctx, "rpc.stream.first", nil)
	case gap && !w.gap:
		w.gap = true
		w.mark(ctx, "rpc.stream.gap", nil)
	case !gap && w.gap:
		w.gap = false
		w.mark(ctx, "rpc.stream.recovered", nil)
	}
}
