// Package observe records operations on one authenticated connection or private launch.
package observe

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type Policy struct {
	Tracing  bool   `json:"tracing"`
	Logs     bool   `json:"logs"`
	LogLevel string `json:"log_level"`
}

// Only the W3C IDs and flags travel between processes.
func Parent(ctx context.Context) string {
	h := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, h)
	return h["traceparent"]
}

func Extract(ctx context.Context, parent string) context.Context {
	if len(parent) != 55 {
		return ctx
	}
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": parent})
}

type record struct {
	SpanKind     string            `json:"span_kind,omitempty"`
	Version      int               `json:"v"`
	Kind         string            `json:"kind"`
	Time         time.Time         `json:"time"`
	Service      string            `json:"service"`
	Component    string            `json:"component"`
	Name         string            `json:"name,omitempty"`
	TraceID      string            `json:"trace_id,omitempty"`
	SpanID       string            `json:"span_id,omitempty"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	DurationMS   float64           `json:"duration_ms,omitempty"`
	Status       string            `json:"status,omitempty"`
	Level        string            `json:"level,omitempty"`
	Code         string            `json:"code,omitempty"`
	Message      string            `json:"message,omitempty"`
	Attrs        map[string]string `json:"attrs,omitempty"`
}

type Buffer struct {
	service string
	tracer  trace.Tracer
	level   slog.Level
	logs    bool
	mu      sync.Mutex
	records []json.RawMessage
	size    int
}

var actions = map[string][]string{
	"shim": {"shim.session.start", "shim.session.send", "shim.session.steer", "shim.session.respond", "shim.session.cancel", "shim.session.unload", "shim.session.history", "shim.session.fork", "shim.session.ready",
		"shim.process.start", "shim.process.send", "shim.process.cancel", "shim.process.resize", "shim.process.kill",
		"shim.harness.prepare", "shim.harness.start", "shim.harness.send", "shim.harness.steer", "shim.harness.respond", "shim.harness.cancel", "shim.harness.history", "shim.harness.wait", "shim.harness.first", "shim.harness.turn"},
	"provider": {"provider.rpc.call", "provider.rpc.start", "provider.rpc.stop", "provider.rpc.stream"},
	"tool":     {"tool.rpc.call", "tool.rpc.mail", "tool.rpc.invoke"},
	"cli":      {"cli.rpc.call", "cli.stream.subscribe"},
}

// New returns nil when disabled. A nil Buffer is safe to use.
func New(service string, policy Policy) *Buffer {
	if !policy.Tracing && !policy.Logs || actions[service] == nil {
		return nil
	}
	b := &Buffer{service: service, logs: policy.Logs}
	if policy.LogLevel != "" && b.level.UnmarshalText([]byte(policy.LogLevel)) != nil {
		b.logs = false
	}
	if policy.Tracing {
		provider := sdktrace.NewTracerProvider(sdktrace.WithResource(resource.Empty()), sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{}))
		b.tracer = provider.Tracer(service)
	}
	return b
}

// Begin accepts constant catalog names only. End receives the original operation error.
func (b *Buffer) Begin(ctx context.Context, name string) (context.Context, func(error)) {
	if b == nil || !slices.Contains(actions[b.service], name) {
		return ctx, func(error) {}
	}
	i := strings.LastIndexByte(name, '.')
	start := time.Now()
	r := record{Version: 1, Time: start.UTC(), Service: b.service, Component: name[:i]}
	var span trace.Span
	var parent string
	kind := trace.SpanKindInternal
	if b.service == "cli" || b.service == "tool" {
		kind = trace.SpanKindClient
	}
	if b.tracer != nil {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			parent = sc.SpanID().String()
		}
		ctx, span = b.tracer.Start(ctx, name, trace.WithTimestamp(start), trace.WithSpanKind(kind))
		sc := span.SpanContext()
		r.TraceID, r.SpanID = sc.TraceID().String(), sc.SpanID().String()
	}
	b.log(r, slog.LevelDebug, name, "operation.started")
	return ctx, func(err error) {
		end := time.Now()
		outcome, status, level := "success", "UNSET", slog.LevelDebug
		switch {
		case errors.Is(err, context.Canceled):
			outcome = "canceled"
		case err != nil:
			outcome, status, level = "error", "ERROR", slog.LevelError
			if errors.Is(err, context.DeadlineExceeded) {
				outcome = "timeout"
			}
		}
		r.Attrs = map[string]string{"outcome": outcome}
		if span != nil {
			if status == "ERROR" {
				span.SetStatus(codes.Error, outcome)
			}
			span.End(trace.WithTimestamp(end))
			s := r
			s.SpanKind = kind.String()
			s.Name, s.Kind, s.ParentSpanID, s.Status = name, "span", parent, status
			s.DurationMS = float64(end.Sub(start)) / 1e6
			b.add(s)
		}
		r.Time = end.UTC()
		b.log(r, level, name, "operation.finished")
	}
}

func (b *Buffer) log(r record, l slog.Level, name, code string) {
	if b.logs && l >= b.level {
		r.Kind, r.Level, r.Message, r.Code = "log", l.String(), name, code
		b.add(r)
	}
}

func (b *Buffer) add(r record) {
	data, err := json.Marshal(r)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.records) >= 64 || b.size+len(data)+2 > 64<<10 {
		return
	}
	b.records = append(b.records, data)
	b.size += len(data) + 1
}

// Drain detaches one batch. The caller owns transport and may discard it.
func (b *Buffer) Drain() json.RawMessage {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	records := b.records
	b.records, b.size = nil, 0
	b.mu.Unlock()
	if len(records) == 0 {
		return nil
	}
	data, _ := json.Marshal(records)
	return data
}
