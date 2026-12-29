package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// A provider request can outlive the initiating RPC. Correlate by the
// lease owner without trusting trace headers from the harness.
func proxyObserver(p *telemetry.Pipeline) aiproxy.Observer {
	if !p.Policy().Logs {
		return nil
	}
	logger := p.DiagnosticLogger()
	tracer := p.Provider.Tracer("proxy")
	return func(thread, iteration string, socket bool) func(aiproxy.Progress) {
		transport := "http"
		if socket {
			transport = "ws"
		}
		key, id := "iteration_id", iteration
		if thread != "" {
			key, id = "thread_id", thread
		}
		start := time.Now()
		ctx, span := tracer.Start(context.Background(), "proxy.request", trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String(key, id), attribute.String("transport", transport)))
		log := logger.With("component", "proxy", key, id, "transport", transport)
		log.DebugContext(ctx, "proxy.request", "code", "operation.started")
		return func(m aiproxy.Progress) {
			if m.First {
				elapsed := time.Since(start).Milliseconds()
				span.SetAttributes(attribute.Int64("first_byte_ms", elapsed))
				span.AddEvent("proxy.first_byte")
				log.DebugContext(ctx, "proxy.first_byte", "code", "proxy.first_byte", "first_byte_ms", elapsed)
				return
			}
			defer span.End()
			outcome, level := "success", slog.LevelDebug
			switch m.Status {
			case "ok":
			case "client_closed":
				outcome = "canceled"
			default:
				outcome, level = "error", slog.LevelError
				span.SetStatus(codes.Error, outcome)
			}
			span.SetAttributes(attribute.String("outcome", outcome), attribute.String("proxy_status", m.Status), attribute.Int("http_status", m.HTTPStatus), attribute.Int64("bytes", m.Bytes))
			log.Log(ctx, level, "proxy.request", "code", "operation.finished", "outcome", outcome, "proxy_status", m.Status, "http_status", m.HTTPStatus, "bytes", m.Bytes)
		}
	}
}
