package telemetry

import (
	"context"
	"log/slog"
	"strings"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// The synchronous processors only project safe fields and enqueue. Each destination
// owns its own batching and I/O, so a failed endpoint cannot stall local diagnostics.
func (p *Pipeline) providers() {
	p.Provider = noop.NewTracerProvider()
	if !p.opts.Tracing && !p.opts.Remote.Logs {
		return
	}
	e := exporter{p}
	if p.opts.Tracing {
		p.spans = sdktrace.NewTracerProvider(sdktrace.WithResource(resource.Empty()), sdktrace.WithSampler(sdktrace.AlwaysSample()),
			sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{
				AttributeValueLengthLimit: 256, AttributeCountLimit: 64, EventCountLimit: 128,
				LinkCountLimit: 32, AttributePerEventCountLimit: 16,
			}), sdktrace.WithSyncer(e))
		p.Provider = p.spans
	}
	p.logs = sdklog.NewLoggerProvider(sdklog.WithResource(resource.Empty()), sdklog.WithAttributeCountLimit(64),
		sdklog.WithAttributeValueLengthLimit(2048), sdklog.WithProcessor(sdklog.NewSimpleProcessor(e)))
	p.bridge = otelslog.NewHandler(p.opts.Service, otelslog.WithLoggerProvider(p.logs))
}

type exporter struct{ p *Pipeline }

func (e exporter) Shutdown(context.Context) error { return nil }

func (e exporter) ForceFlush(context.Context) error { return nil }

func (e exporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	for _, s := range spans {
		if !safeName(s.Name()) || !safeName(s.InstrumentationScope().Name) || !e.p.opts.allowed(s.Name()) || !e.p.opts.allowed(s.InstrumentationScope().Name) {
			continue
		}
		sc := s.SpanContext()
		r := Record{Kind: "span", Time: stamp(s.StartTime()), Name: s.Name(), Component: s.InstrumentationScope().Name,
			TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String(), SpanKind: s.SpanKind().String(),
			DurationMS: float64(s.EndTime().Sub(s.StartTime())) / 1e6, Status: strings.ToUpper(s.Status().Code.String()), DroppedEvents: s.DroppedEvents()}
		if parent := s.Parent(); parent.IsValid() {
			r.ParentSpanID = parent.SpanID().String()
		}
		for _, a := range s.Attributes() {
			r.attr(a)
		}
		for _, ev := range s.Events() {
			if !safeName(ev.Name) || !e.p.opts.allowed(ev.Name) {
				continue
			}
			var attrs Record
			for _, a := range ev.Attributes {
				attrs.attr(a)
			}
			r.Events = append(r.Events, Event{Time: stamp(ev.Time), Name: ev.Name, Attrs: attrs.Attrs})
		}
		for _, link := range s.Links() {
			if l := link.SpanContext; l.IsValid() {
				r.Links = append(r.Links, Link{TraceID: l.TraceID().String(), SpanID: l.SpanID().String()})
			}
		}
		e.p.submit(r)
	}
	return nil
}

func (e exporter) Export(_ context.Context, logs []sdklog.Record) error {
	for i := range logs {
		l := &logs[i]
		r := Record{Kind: "log", Time: stamp(l.Timestamp()), Level: slog.Level(l.Severity() - 9).String(), Message: l.Body().AsString()}
		if l.TraceID().IsValid() && l.SpanID().IsValid() {
			r.TraceID = l.TraceID().String()
			r.SpanID = l.SpanID().String()
		}
		l.WalkAttributes(func(a attribute.KeyValue) bool {
			switch a.Key {
			case "component":
				r.Component = a.Value.AsString()
			case "code":
				r.Code = a.Value.AsString()
			case "request_id":
				r.RequestID = a.Value.AsString()
			case "operation_id":
				r.OperationID = a.Value.AsInt64()
			default:
				r.attr(a)
			}
			return true
		})
		e.p.submit(r)
	}
	return nil
}
