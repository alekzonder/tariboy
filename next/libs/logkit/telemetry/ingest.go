package telemetry

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// Policy is the public signal policy for an authenticated connection.
type Policy struct {
	Tracing  bool   `json:"tracing"`
	Logs     bool   `json:"logs"`
	LogLevel string `json:"log_level"`
}

// Policy advertises a floor. Each destination applies its own component rules.
func (p *Pipeline) Policy() Policy {
	if p == nil {
		return Policy{}
	}
	return p.opts.Policy()
}

// Policy exposes the launch policy before the host opens its files.
func (o Options) Policy() Policy {
	if !o.Tracing && !o.Remote.Logs {
		return Policy{}
	}
	level := slog.LevelError
	include := func(l Levels) {
		level = min(level, l.Level)
		for _, v := range l.Components {
			level = min(level, v)
		}
	}
	if o.Tracing {
		include(o.Local)
	}
	if o.Remote.Logs {
		include(o.Remote.Levels)
	}
	return Policy{Tracing: o.Tracing, Logs: true, LogLevel: level.String()}
}

var errBatch = errors.New("invalid telemetry batch")

// Ingest admits a complete client batch before enqueueing any record.
// The transport supplies the authenticated channel, never the request body.
func (p *Pipeline) Ingest(data []byte, channel string) error {
	if len(data) > 64<<10 || !p.Policy().Logs {
		return errBatch
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return errBatch
	}
	if !d.More() {
		return errBatch
	}
	var batch []Record
	for count := 0; d.More(); count++ {
		var r Record
		if count == 64 || d.Decode(&r) != nil || !r.validateSource(channel) {
			return errBatch
		}
		if channel == "operator" {
			r.Service = channel + "." + r.Service
		}
		if !p.opts.Tracing {
			if r.Kind == "span" {
				continue
			}
			r.TraceID, r.SpanID = "", ""
		}
		batch = append(batch, r)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') || len(bytes.TrimSpace(data[d.InputOffset():])) != 0 {
		return errBatch
	}
	for _, r := range batch {
		p.submit(r)
	}
	return nil
}

func (r *Record) validateSource(channel string) bool {
	switch channel {
	case "operator":
		if r.Service != "web" && r.Service != "cli" {
			return false
		}
	case "shim", "provider", "tool":
		if r.Service != channel {
			return false
		}
	default:
		return false
	}
	if r.Version != 1 || !strings.HasPrefix(r.Component, r.Service+".") || !normalizeTime(&r.Time) {
		return false
	}
	if r.RequestID != "" || r.OperationID != 0 || !clientAttrs(r.Attrs) {
		return false
	}
	for k, v := range map[string]string{"thread_id": r.ThreadID, "run_id": r.RunID, "iteration_id": r.IterationID, "agent_instance_id": r.AgentInstanceID} {
		if v != "" && !safeAttr(k, v) {
			return false
		}
	}
	if (r.TraceID != "" || r.SpanID != "" || r.Kind == "span") && !validPair(r.TraceID, r.SpanID) {
		return false
	}
	switch r.Kind {
	case "span":
		return r.validateSpan()
	case "log":
		return r.validateLog()
	}
	return false
}

func validPair(t, s string) bool {
	_, te := trace.TraceIDFromHex(t)
	_, se := trace.SpanIDFromHex(s)
	return te == nil && se == nil
}

func normalizeTime(raw *string) bool {
	t, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil || t.UTC().Year() < 2000 || t.UTC().Year() >= 2200 {
		return false
	}
	*raw = stamp(t)
	return true
}

func clientAttrs(attrs map[string]any) bool {
	for k, v := range attrs {
		if n, ok := v.(json.Number); ok {
			i, err := n.Int64()
			if err != nil || i < 0 {
				return false
			}
			v, attrs[k] = i, i
		}
		if strings.HasSuffix(k, "_id") || !safeAttr(k, v) {
			return false
		}
	}
	return true
}

var clientActions = map[string][]string{
	"shim.session":  {"start", "send", "steer", "respond", "cancel", "unload", "history", "fork", "ready"},
	"shim.process":  {"start", "send", "cancel", "resize", "kill"},
	"shim.harness":  {"prepare", "start", "send", "steer", "respond", "cancel", "history", "wait", "first", "turn"},
	"provider.rpc":  {"call", "start", "stop", "stream"},
	"tool.rpc":      {"call", "mail", "invoke"},
	"web.rpc":       {"call"},
	"cli.rpc":       {"call"},
	"web.stream":    {"subscribe"},
	"cli.stream":    {"subscribe"},
	"web.thread":    {"create", "send", "cancel"},
	"web.agent":     {"start", "stop"},
	"web.iteration": {"start"},
}

func (r Record) action(name string) bool {
	for _, op := range clientActions[r.Component] {
		if name == r.Component+"."+op {
			return true
		}
	}
	return false
}

func (r *Record) validateLog() bool {
	if r.Name != "" || r.ParentSpanID != "" || r.SpanKind != "" || r.DurationMS != 0 || r.Status != "" || r.DroppedEvents != 0 || len(r.Events) != 0 || len(r.Links) != 0 {
		return false
	}
	switch r.Level {
	case "DEBUG", "INFO", "WARN", "ERROR":
	default:
		return false
	}
	if len(clientActions[r.Component]) == 0 || (r.Code != "operation.started" && r.Code != "operation.finished") {
		return false
	}
	if r.Message == "" {
		r.Message = r.Code
		return true
	}
	return r.action(r.Message)
}

func (r *Record) validateSpan() bool {
	if !r.action(r.Name) || r.Message != "" || r.Level != "" || r.Code != "" || r.DurationMS < 0 || r.DurationMS > float64((7*24*time.Hour).Milliseconds()) {
		return false
	}
	if r.Status != "UNSET" && r.Status != "ERROR" && r.Status != "OK" {
		return false
	}
	if r.SpanKind != "" && r.SpanKind != "client" && r.SpanKind != "internal" {
		return false
	}
	if r.ParentSpanID != "" && (r.ParentSpanID == r.SpanID || !validPair(r.TraceID, r.ParentSpanID)) {
		return false
	}
	if len(r.Links) > 32 {
		return false
	}
	for _, l := range r.Links {
		if !validPair(l.TraceID, l.SpanID) {
			return false
		}
	}
	return r.validateEvents()
}

func (r *Record) validateEvents() bool {
	if r.DroppedEvents < 0 || int64(r.DroppedEvents) > math.MaxUint32 || len(r.Events) > 128 {
		return false
	}
	for i := range r.Events {
		e := &r.Events[i]
		switch e.Name {
		case "first_delivery", "gap", "reconnect", "complete":
		default:
			return false
		}
		if !normalizeTime(&e.Time) || !clientAttrs(e.Attrs) {
			return false
		}
	}
	return true
}
