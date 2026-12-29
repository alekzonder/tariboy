// Package logkit writes and reads private, rotating system logs.
package logkit

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/trace"
)

type Options struct {
	Level     slog.Level
	Component string
	MaxSize   int64
	MaxFiles  int
	MaxAge    time.Duration
}

type Record struct {
	Time        time.Time  `json:"time"`
	Level       slog.Level `json:"level"`
	Component   string     `json:"component"`
	Message     string     `json:"message"`
	TraceID     string     `json:"trace_id,omitempty"`
	SpanID      string     `json:"span_id,omitempty"`
	RequestID   string     `json:"request_id,omitempty"`
	OperationID int64      `json:"operation_id,omitempty"`
	Code        string     `json:"code,omitempty"`
}

type Log struct {
	Logger  *slog.Logger
	level   slog.LevelVar
	mu      sync.Mutex
	opts    Options
	dir     *os.Root
	name    string
	file    *os.File
	failure error
}

type ids struct {
	request   string
	operation int64
}

type idsKey struct{}

func WithIDs(ctx context.Context, request string, operation int64) context.Context {
	return context.WithValue(ctx, idsKey{}, ids{request, operation})
}

// IDs returns the request and operation IDs, or zero values when absent.
func IDs(ctx context.Context) (string, int64) {
	v, _ := ctx.Value(idsKey{}).(ids)
	return v.request, v.operation
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
var sensitive = regexp.MustCompile(`(?i)://|bearer\s|(?:password|token|secret|api[_-]?key|authorization)\s*[:=]|sk-[a-z0-9_-]{10,}`)

func id(s string) string {
	if identifier.MatchString(s) && !sensitive.MatchString(s) {
		return s
	}
	return ""
}

// Sanitized attaches correlation IDs and applies the system log redaction policy.
func (r Record) Sanitized(ctx context.Context) Record {
	r.RequestID, r.OperationID = IDs(ctx)
	sc := trace.SpanContextFromContext(ctx)
	if sc.IsValid() {
		r.TraceID, r.SpanID = sc.TraceID().String(), sc.SpanID().String()
	}
	r.sanitize()
	return r
}

func (r *Record) sanitize() {
	if r.TraceID != "" || r.SpanID != "" {
		_, traceErr := trace.TraceIDFromHex(r.TraceID)
		_, spanErr := trace.SpanIDFromHex(r.SpanID)
		if traceErr != nil || spanErr != nil {
			r.TraceID, r.SpanID = "", ""
		}
	}
	r.RequestID = id(r.RequestID)
	r.Code = id(r.Code)
	r.Component = id(r.Component)
	if r.Component == "" {
		r.Component = "system"
	}
	if len(r.Message) > 2048 || sensitive.MatchString(r.Message) || strings.IndexFunc(r.Message, func(c rune) bool { return !unicode.IsPrint(c) }) >= 0 {
		r.Message = "[redacted]"
	}
}

type handler struct {
	log             *Log
	component, code string
	grouped         bool
}

func (l *Log) SetLevel(level slog.Level) { l.level.Set(level) }

func (h handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.log.level.Level() }
func (h *handler) attr(a slog.Attr) bool {
	if !h.grouped && a.Value.Kind() == slog.KindString {
		switch a.Key {
		case "component":
			h.component = a.Value.String()
		case "code":
			h.code = a.Value.String()
		}
	}
	return true
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for _, a := range attrs {
		h.attr(a)
	}
	return h
}

func (h handler) WithGroup(name string) slog.Handler {
	h.grouped = h.grouped || name != ""
	return h
}

func (h handler) Handle(ctx context.Context, s slog.Record) error {
	s.Attrs(h.attr)
	r := Record{Time: s.Time.UTC(), Level: s.Level, Component: h.component, Message: s.Message, Code: h.code}.Sanitized(ctx)
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return h.log.write(append(b, '\n'), syscall.LOCK_EX)
}
