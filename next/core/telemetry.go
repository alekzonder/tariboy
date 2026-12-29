package core

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// A caller may supply an arbitrary thread or run ID before lookup.
var diagnosticID = regexp.MustCompile(`^(thread|run|iter|agent)_[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (r *Runtime) begin(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	return r.beginAt(ctx, time.Time{}, name, attrs...)
}

func (r *Runtime) beginAt(ctx context.Context, start time.Time, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	logger, provider := r.opts.Logger, r.opts.TracerProvider
	debug := logger != nil && logger.Enabled(ctx, slog.LevelDebug)
	if provider == nil && !debug {
		return ctx, func(error) {}
	}
	component := name
	if parts := strings.SplitN(name, ".", 3); len(parts) >= 2 {
		component = parts[0] + "." + parts[1]
	}
	fields := []any{"component", component}
	valid := diagnosticAttrs(attrs)
	if debug {
		for _, a := range valid {
			fields = append(fields, string(a.Key), a.Value.AsInterface())
		}
	}
	var span trace.Span
	if provider != nil {
		ctx, span = provider.Tracer(component).Start(ctx, name, trace.WithTimestamp(start), trace.WithAttributes(valid...))
	}
	if debug {
		logger.DebugContext(ctx, name, append(fields, "code", "operation.started")...)
	}
	return ctx, func(err error) {
		outcome := diagnosticOutcome(err)
		if span != nil {
			span.SetAttributes(attribute.String("outcome", outcome))
			if outcome == "error" || outcome == "timeout" {
				span.SetStatus(codes.Error, outcome)
			}
			defer span.End()
		}
		if debug {
			logger.DebugContext(ctx, name, append(fields, "code", "operation.finished", "outcome", outcome)...)
		}
	}
}

func diagnosticOutcome(err error) string {
	switch {
	case err == nil:
		return "success"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, harnesskit.ErrBusy):
		return "busy"
	default:
		return "error"
	}
}

func diagnosticAttrs(attrs []attribute.KeyValue) []attribute.KeyValue {
	valid := attrs[:0]
	for _, a := range attrs {
		if !strings.HasSuffix(string(a.Key), "_id") || diagnosticID.MatchString(a.Value.AsString()) {
			valid = append(valid, a)
		}
	}
	return valid
}

// Only attach generated IDs and public enum values to the current operation.
func (r *Runtime) annotate(ctx context.Context, attrs ...attribute.KeyValue) {
	if r.opts.TracerProvider != nil {
		trace.SpanFromContext(ctx).SetAttributes(diagnosticAttrs(attrs)...)
	}
}

func (r *Runtime) event(ctx context.Context, name string) {
	if r.opts.TracerProvider != nil {
		trace.SpanFromContext(ctx).AddEvent(name)
	}
}
