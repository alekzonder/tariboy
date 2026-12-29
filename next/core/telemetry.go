package core

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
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
	ctx = r.shimContext(ctx)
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
		if outcome == "error" {
			reason := diagnosticReason(err)
			r.annotate(ctx, attribute.String("reason", reason))
			fields = append(fields, "reason", reason)
		}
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

func diagnosticReason(err error) string {
	switch {
	case errors.Is(err, harnesskit.ErrSessionLost):
		return "session_lost"
	case errors.Is(err, harnesskit.ErrInvalid):
		return "invalid"
	case errors.Is(err, harnesskit.ErrUnsupported):
		return "unsupported"
	case errors.Is(err, harnesskit.ErrClosed):
		return "closed"
	case errors.Is(err, sql.ErrNoRows):
		return "not_found"
	default:
		return "internal"
	}
}

// The caller holds the runtime lock across lookup and mutation.
func (s *Agents) getForChange(ctx context.Context, name string) (Agent, error) {
	a, err := s.Get(ctx, name)
	if err == nil {
		s.annotateInstance(ctx, name)
	}
	return a, err
}

func (s *Agents) annotateInstance(ctx context.Context, name string) {
	if s.r.opts.TracerProvider == nil || !trace.SpanFromContext(ctx).IsRecording() {
		return
	}
	var id string
	if storage.Scan(ctx, s.r.store.DB, agent.WithGrants(name).Select("agents.instance"), &id) == nil {
		s.r.annotate(ctx, attribute.String("agent_instance_id", id))
	}
}
