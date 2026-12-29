package telemetry

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/logkit"
)

// Levels selects the most specific whole-component override for one destination.
type Levels struct {
	Base       *slog.LevelVar // Optional live default for the system log.
	Level      slog.Level
	Components map[string]slog.Level
}

func (l Levels) enabled(component string, level slog.Level) bool {
	for len(l.Components) > 0 {
		if threshold, ok := l.Components[component]; ok {
			return level >= threshold
		}
		i := strings.LastIndexByte(component, '.')
		if i < 0 {
			break
		}
		component = component[:i]
	}
	return level >= l.threshold()
}

func (l Levels) threshold() slog.Level {
	if l.Base != nil {
		return l.Base.Level()
	}
	return l.Level
}

type destination struct {
	slog.Handler
	levels Levels
}

func (d destination) Enabled(ctx context.Context, level slog.Level) bool {
	// An inline component override is only visible when Handle receives the record.
	return (len(d.levels.Components) > 0 || level >= d.levels.threshold()) && d.Handler.Enabled(ctx, level)
}

func (d destination) Handle(ctx context.Context, r slog.Record) error {
	if len(d.levels.Components) > 0 {
		var component string
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "component" {
				component = a.Value.String()
				return false
			}
			return true
		})
		if !d.levels.enabled(component, r.Level) {
			return nil
		}
	}
	return d.Handler.Handle(ctx, r)
}

// SystemHandler applies the system levels without fan-out.
func (p *Pipeline) SystemHandler(base slog.Handler) slog.Handler {
	return destination{base, p.opts.System}
}

// Handler combines an optional system handler with the configured diagnostic sinks.
// Allow DEBUG in base when using component overrides so this handler can filter it.
func (p *Pipeline) Handler(base slog.Handler) slog.Handler {
	var handlers []slog.Handler
	if base != nil {
		// In the default setup logkit owns its live level.
		if p.bridge != nil || p.opts.Console != nil || len(p.opts.System.Components) > 0 || p.opts.System.Level != 0 || p.opts.System.Base != nil {
			base = p.SystemHandler(base)
		}
		handlers = append(handlers, base)
	}
	if p.opts.Console != nil {
		console := slog.NewTextHandler(p.opts.Console, &slog.HandlerOptions{Level: slog.LevelDebug})
		handlers = append(handlers, destination{console, p.opts.ConsoleLevels})
	}
	if p.bridge != nil {
		handlers = append(handlers, p.bridge)
	}
	if len(handlers) == 0 {
		return slog.DiscardHandler
	}
	return safeHandler{opts: &p.opts, Handler: slog.NewMultiHandler(handlers...), meta: logkit.Record{Component: p.opts.Rotation.Component}}
}

// DiagnosticLogger avoids synchronous console and system file writes
// on paths that relay model output to a client.
func (p *Pipeline) DiagnosticLogger() *slog.Logger {
	if p.bridge == nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(safeHandler{opts: &p.opts, Handler: p.bridge})
}

type safeHandler struct {
	slog.Handler
	opts    *Options
	meta    logkit.Record
	attrs   []slog.Attr
	grouped bool
}

func (h *safeHandler) collect(a slog.Attr) bool {
	if h.grouped {
		return true
	}
	switch a.Key {
	case "component":
		if a.Value.Kind() == slog.KindString {
			h.meta.Component = a.Value.String()
		}
	case "code":
		if a.Value.Kind() == slog.KindString {
			h.meta.Code = a.Value.String()
		}
	case "request_id", "operation_id", "trace_id", "span_id":
		// Only trust IDs attached to the context.
	default:
		if safeAttr(a.Key, a.Value.Any()) {
			h.attrs = append(h.attrs, a)
		}
	}
	return true
}

func (h safeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for _, a := range attrs {
		h.collect(a)
	}
	h.attrs = slices.Clip(h.attrs)
	return h
}

func (h safeHandler) WithGroup(name string) slog.Handler {
	h.grouped = h.grouped || name != ""
	return h
}

func (h safeHandler) Handle(ctx context.Context, s slog.Record) error {
	s.Attrs(h.collect)
	h.meta.Message = s.Message
	m := h.meta.Sanitized(ctx)
	if !h.opts.allowed(m.Code) {
		m.Code = ""
	}
	if !h.opts.allowed(m.Message) {
		m.Message = m.Code
		if m.Message == "" {
			m.Message = "[redacted]"
		}
	}
	if !h.opts.allowed(m.Component) {
		m.Component = "system"
	}
	r := slog.NewRecord(s.Time, s.Level, m.Message, 0)
	r.AddAttrs(slog.String("component", m.Component))
	if m.Code != "" {
		r.AddAttrs(slog.String("code", m.Code))
	}
	if m.RequestID != "" {
		r.AddAttrs(slog.String("request_id", m.RequestID))
	}
	if m.OperationID != 0 {
		r.AddAttrs(slog.Int64("operation_id", m.OperationID))
	}
	if m.TraceID != "" {
		r.AddAttrs(slog.String("trace_id", m.TraceID), slog.String("span_id", m.SpanID))
	}
	r.AddAttrs(h.attrs...)
	return h.Handler.Handle(ctx, r)
}
