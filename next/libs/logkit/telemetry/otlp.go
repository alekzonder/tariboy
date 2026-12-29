package telemetry

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	logpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	traces "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Remote controls the host's optional OTLP/HTTP destination.
type Remote struct {
	Endpoint     string
	Token        string `json:"-" yaml:"-"`
	Traces, Logs bool
	Levels       Levels
}

func (o Remote) Validate() error {
	if !o.Logs && !o.Traces && o.Endpoint == "" {
		return nil
	}
	invalid := errors.New("invalid OTLP endpoint")
	u, err := url.Parse(o.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(o.Endpoint, "?#") || strings.HasSuffix(u.Host, ":") {
		return invalid
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return invalid
		}
	}
	addr, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && addr.IsLoopback()) {
		return invalid
	}
	return nil
}

// No environment proxies or application-installed HTTP instrumentation.
var otlpClient = http.Client{
	Timeout:       2 * time.Second,
	Transport:     &http.Transport{IdleConnTimeout: 90 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var errDelivery = errors.New("OTLP delivery failed")

func (o Remote) post(ctx context.Context, signal string, payload, response proto.Message) error {
	data, err := proto.Marshal(payload)
	if err != nil {
		return errDelivery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.Endpoint, "/")+"/v1/"+signal, bytes.NewReader(data))
	if err != nil {
		return errDelivery
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	if o.Token != "" {
		req.Header.Set("Authorization", "Bearer "+o.Token)
	}
	res, err := otlpClient.Do(req)
	if err != nil {
		return errDelivery
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errDelivery
	}
	const limit = 64 << 10
	data, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit || proto.Unmarshal(data, response) != nil {
		return errDelivery
	}
	return nil
}

func (o Remote) send(ctx context.Context, batch []Record) error {
	var spans tracepb.ExportTraceServiceRequest
	var records logpb.ExportLogsServiceRequest
	for _, r := range batch {
		res := &resource.Resource{Attributes: []*common.KeyValue{{Key: "service.name", Value: otlpValue(r.Service)}}}
		scope := &common.InstrumentationScope{Name: r.Component}
		switch r.Kind {
		case "span":
			spans.ResourceSpans = append(spans.ResourceSpans, &traces.ResourceSpans{
				Resource: res, ScopeSpans: []*traces.ScopeSpans{{Scope: scope, Spans: []*traces.Span{r.otlpSpan()}}},
			})
		case "log":
			records.ResourceLogs = append(records.ResourceLogs, &logs.ResourceLogs{
				Resource: res, ScopeLogs: []*logs.ScopeLogs{{Scope: scope, LogRecords: []*logs.LogRecord{r.otlpLog()}}},
			})
		}
	}
	var err error
	if len(spans.ResourceSpans) > 0 {
		var response tracepb.ExportTraceServiceResponse
		if o.post(ctx, "traces", &spans, &response) != nil || response.GetPartialSuccess().GetRejectedSpans() != 0 {
			err = errDelivery
		}
	}
	if len(records.ResourceLogs) > 0 {
		var response logpb.ExportLogsServiceResponse
		if o.post(ctx, "logs", &records, &response) != nil || response.GetPartialSuccess().GetRejectedLogRecords() != 0 {
			err = errDelivery
		}
	}
	return err
}

func otlpValue(v any) *common.AnyValue {
	switch x := v.(type) {
	case string:
		return &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: x}}
	case bool:
		return &common.AnyValue{Value: &common.AnyValue_BoolValue{BoolValue: x}}
	case int:
		return otlpValue(int64(x))
	case uint64:
		if x > math.MaxInt64 {
			return otlpValue(strconv.FormatUint(x, 10))
		}
		return otlpValue(int64(x))
	case int64:
		return &common.AnyValue{Value: &common.AnyValue_IntValue{IntValue: x}}
	case float64:
		return &common.AnyValue{Value: &common.AnyValue_DoubleValue{DoubleValue: x}}
	}
	return nil
}

func otlpAttrs(attrs map[string]any) []*common.KeyValue {
	var out []*common.KeyValue
	for k, v := range attrs {
		if value := otlpValue(v); value != nil {
			out = append(out, &common.KeyValue{Key: k, Value: value})
		}
	}
	return out
}

func (r Record) otlpAttrs() []*common.KeyValue {
	attrs := otlpAttrs(r.Attrs)
	for k, v := range map[string]string{
		"code": r.Code, "request_id": r.RequestID, "thread_id": r.ThreadID,
		"run_id": r.RunID, "iteration_id": r.IterationID, "agent_instance_id": r.AgentInstanceID,
	} {
		if v != "" {
			attrs = append(attrs, &common.KeyValue{Key: k, Value: otlpValue(v)})
		}
	}
	if r.OperationID != 0 {
		attrs = append(attrs, &common.KeyValue{Key: "operation_id", Value: otlpValue(r.OperationID)})
	}
	return attrs
}

// IDs and timestamps were validated at admission.
func otlpID(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}

func otlpTime(s string) uint64 {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return uint64(t.UnixNano())
}

func (r Record) otlpSpan() *traces.Span {
	kind := traces.Span_SpanKind_value["SPAN_KIND_"+strings.ToUpper(r.SpanKind)]
	if kind == 0 {
		kind = int32(traces.Span_SPAN_KIND_INTERNAL)
	}
	start := otlpTime(r.Time)
	s := &traces.Span{
		TraceId: otlpID(r.TraceID), SpanId: otlpID(r.SpanID), ParentSpanId: otlpID(r.ParentSpanID),
		Name: r.Name, Kind: traces.Span_SpanKind(kind), StartTimeUnixNano: start,
		EndTimeUnixNano: start + uint64(math.Round(r.DurationMS*1e6)),
		Status:          &traces.Status{Code: traces.Status_StatusCode(traces.Status_StatusCode_value["STATUS_CODE_"+r.Status])},
		Attributes:      r.otlpAttrs(), DroppedEventsCount: uint32(r.DroppedEvents),
	}
	for _, e := range r.Events {
		s.Events = append(s.Events, &traces.Span_Event{TimeUnixNano: otlpTime(e.Time), Name: e.Name, Attributes: otlpAttrs(e.Attrs)})
	}
	for _, l := range r.Links {
		s.Links = append(s.Links, &traces.Span_Link{TraceId: otlpID(l.TraceID), SpanId: otlpID(l.SpanID)})
	}
	return s
}

func (r Record) otlpLog() *logs.LogRecord {
	return &logs.LogRecord{
		TimeUnixNano: otlpTime(r.Time), TraceId: otlpID(r.TraceID), SpanId: otlpID(r.SpanID),
		SeverityNumber: logs.SeverityNumber(logs.SeverityNumber_value["SEVERITY_NUMBER_"+r.Level]),
		SeverityText:   r.Level, Body: otlpValue(r.Message), Attributes: r.otlpAttrs(),
	}
}
