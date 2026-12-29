// Package telemetry connects per-host OpenTelemetry providers to private JSONL and OTLP.
package telemetry

import (
	"regexp"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

type Record struct {
	Version         int            `json:"v"`
	Kind            string         `json:"kind"`
	Time            string         `json:"time"`
	Service         string         `json:"service"`
	Component       string         `json:"component"`
	Name            string         `json:"name,omitempty"`
	TraceID         string         `json:"trace_id,omitempty"`
	SpanID          string         `json:"span_id,omitempty"`
	ParentSpanID    string         `json:"parent_span_id,omitempty"`
	SpanKind        string         `json:"span_kind,omitempty"`
	DurationMS      float64        `json:"duration_ms,omitempty"`
	Status          string         `json:"status,omitempty"`
	Level           string         `json:"level,omitempty"`
	Message         string         `json:"message,omitempty"`
	Code            string         `json:"code,omitempty"`
	RequestID       string         `json:"request_id,omitempty"`
	OperationID     int64          `json:"operation_id,omitempty"`
	ThreadID        string         `json:"thread_id,omitempty"`
	RunID           string         `json:"run_id,omitempty"`
	IterationID     string         `json:"iteration_id,omitempty"`
	AgentInstanceID string         `json:"agent_instance_id,omitempty"`
	Attrs           map[string]any `json:"attrs,omitempty"`
	Events          []Event        `json:"events,omitempty"`
	Links           []Link         `json:"links,omitempty"`
	DroppedEvents   int            `json:"dropped_events,omitempty"`
}

type Event struct {
	Time  string         `json:"time"`
	Name  string         `json:"name"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type Link struct {
	TraceID string `json:"trace_id"`
	SpanID  string `json:"span_id"`
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

var entityID = regexp.MustCompile(`^[a-z]+_[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

func safeName(s string) bool {
	return identifier.MatchString(s) && !strings.Contains(strings.ToLower(s), "sk-")
}

func safeAttr(key string, v any) bool {
	switch key {
	case "thread_id", "run_id", "iteration_id", "agent_instance_id":
		s, ok := v.(string)
		if !ok || !entityID.MatchString(s) {
			return false
		}
		switch key {
		case "thread_id":
			return strings.HasPrefix(s, "thread_")
		case "agent_instance_id":
			return strings.HasPrefix(s, "agent_")
		case "run_id":
			return strings.HasPrefix(s, "run_") || strings.HasPrefix(s, "iter_")
		default:
			return strings.HasPrefix(s, "iter_")
		}
	case "proxy_status":
		switch v {
		case "ok", "busy", "rejected", "accounting_error", "budget_block", "upstream_error", "auth_error", "rate_limited", "quota_probe", "client_closed", "incomplete":
			return true
		}
	case "http_status":
		n, ok := v.(int64)
		return ok && n >= 100 && n <= 599
	case "first_byte_ms":
		n, ok := v.(int64)
		return ok && n >= 0
	case "reason":
		switch v {
		case "session_lost", "invalid", "unsupported", "closed", "not_found", "internal":
			return true
		}
	case "thread_status", "iteration_status":
		switch v {
		case "completed", "failed", "canceled", "lost", "timeout", "running", "unloaded", "interrupted":
			return true
		}
	case "outcome", "trigger", "mode", "transport":
		switch v {
		case "accepted", "busy", "canceled", "error", "success", "failed", "completed", "running", "timeout", "manual", "mail", "interval", "session", "exec", "tmux", "http", "ws", "send", "steer", "recovered", "denied", "stopped", "started", "interrupted":
			return true
		}
	case "resumed", "steer", "cold", "gap":
		_, ok := v.(bool)
		return ok
	case "count", "bytes", "attempt", "seq":
		switch v.(type) {
		case int, int64, uint64:
			return true
		}
	}
	return false
}

func (r *Record) attr(a attribute.KeyValue) bool {
	k, v := string(a.Key), a.Value.AsInterface()
	if id, ok := v.(string); k == "request_id" && ok && strings.HasPrefix(id, "req_") && entityID.MatchString(id) {
		r.RequestID = id
		return true
	}
	if !safeAttr(k, v) {
		return true
	}
	switch k {
	case "thread_id":
		r.ThreadID = v.(string)
	case "run_id":
		r.RunID = v.(string)
	case "iteration_id":
		r.IterationID = v.(string)
	case "agent_instance_id":
		r.AgentInstanceID = v.(string)
	default:
		if r.Attrs == nil {
			r.Attrs = make(map[string]any)
		}
		r.Attrs[k] = v
	}
	return true
}
