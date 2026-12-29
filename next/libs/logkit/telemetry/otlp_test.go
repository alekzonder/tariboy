package telemetry

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	logpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	traces "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestOTLP(t *testing.T) {
	var spans tracepb.ExportTraceServiceRequest
	var logsReq logpb.ExportLogsServiceRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-protobuf" || r.Header.Get("Authorization") != "Bearer dummy" {
			t.Error("missing OTLP request headers")
		}
		var msg proto.Message
		switch r.URL.Path {
		case "/tenant/v1/traces":
			msg = &spans
		case "/tenant/v1/logs":
			msg = &logsReq
		default:
			t.Errorf("unknown OTLP path %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || proto.Unmarshal(body, msg) != nil {
			t.Errorf("invalid protobuf: %v", err)
		}
	}))
	defer server.Close()

	remote := Remote{Endpoint: server.URL + "/tenant/", Token: "dummy", Traces: true, Logs: true}
	if err := remote.Validate(); err != nil {
		t.Fatal(err)
	}
	span := Record{
		Kind: "span", SpanKind: "client", Time: "2026-01-01T00:00:00.123456789Z",
		Name: "core.thread.send", Service: "tariboyd", Component: "core.thread",
		TraceID: strings.Repeat("12", 16), SpanID: strings.Repeat("34", 8), ParentSpanID: strings.Repeat("56", 8),
		DurationMS: 13.125, Status: "ERROR", ThreadID: "thread_a", DroppedEvents: 2,
		Attrs:  map[string]any{"count": uint64(2)},
		Events: []Event{{Name: "delivery.accepted", Time: "2026-01-01T00:00:00.124456789Z", Attrs: map[string]any{"accepted": true}}},
		Links:  []Link{{TraceID: strings.Repeat("78", 16), SpanID: strings.Repeat("90", 8)}},
	}
	log := Record{
		Kind: "log", Time: span.Time, Service: span.Service, Component: span.Component,
		TraceID: span.TraceID, SpanID: span.SpanID, Level: "WARN", Message: "Retrying", Code: "thread.retry",
	}
	if err := remote.send(t.Context(), []Record{span, log}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if len(spans.ResourceSpans) != 1 || len(logsReq.ResourceLogs) != 1 {
		t.Fatal("missing OTLP signals")
	}
	rs := spans.ResourceSpans[0]
	if rs.Resource.Attributes[0].Value.GetStringValue() != "tariboyd" || rs.ScopeSpans[0].Scope.Name != "core.thread" {
		t.Fatal("wrong resource or scope")
	}
	s := rs.ScopeSpans[0].Spans[0]
	if hex.EncodeToString(s.TraceId) != span.TraceID || hex.EncodeToString(s.ParentSpanId) != span.ParentSpanID ||
		hex.EncodeToString(s.SpanId) != span.SpanID || s.Kind != traces.Span_SPAN_KIND_CLIENT ||
		s.Name != "core.thread.send" || s.Status.Code != traces.Status_STATUS_CODE_ERROR ||
		s.StartTimeUnixNano != 1767225600123456789 || s.EndTimeUnixNano-s.StartTimeUnixNano != 13125000 {
		t.Fatalf("span lost identity, timing or result: %v", s)
	}
	attrs := map[string]string{}
	for _, a := range s.Attributes {
		attrs[a.Key] = a.Value.GetStringValue()
		if a.Key == "count" && a.Value.GetIntValue() != 2 {
			t.Fatalf("bad count: %v", a)
		}
	}
	if _, ok := attrs["count"]; !ok || attrs["thread_id"] != "thread_a" {
		t.Fatalf("span lost attributes: %v", s.Attributes)
	}
	if s.DroppedEventsCount != 2 || len(s.Events) != 1 || s.Events[0].TimeUnixNano-s.StartTimeUnixNano != 1000000 ||
		!s.Events[0].Attributes[0].Value.GetBoolValue() || len(s.Links) != 1 || hex.EncodeToString(s.Links[0].TraceId) != span.Links[0].TraceID {
		t.Fatalf("event or link lost: %v", s)
	}
	l := logsReq.ResourceLogs[0].ScopeLogs[0].LogRecords[0]
	if l.SeverityNumber != logs.SeverityNumber_SEVERITY_NUMBER_WARN || l.Body.GetStringValue() != "Retrying" ||
		hex.EncodeToString(l.SpanId) != span.SpanID || hex.EncodeToString(l.TraceId) != span.TraceID || l.TimeUnixNano != s.StartTimeUnixNano {
		t.Fatalf("invalid correlated log: %v", l)
	}
}

func TestOTLPEndpoint(t *testing.T) {
	for _, endpoint := range []string{"", "http://localhost:4318", "http://192.0.2.1", "https://", "ftp://127.0.0.1", "https://user:dummy@host", "https://host?key=dummy", "https://host#dummy", "https://host:99999"} {
		if err := (Remote{Endpoint: endpoint, Logs: true}).Validate(); err == nil || strings.Contains(err.Error(), "dummy") {
			t.Errorf("expected safe rejection for %q", endpoint)
		}
	}
	for _, endpoint := range []string{"http://127.0.0.1:4318", "http://[::1]:4318", "https://example.com/tenant"} {
		if err := (Remote{Endpoint: endpoint, Logs: true}).Validate(); err != nil {
			t.Errorf("%s refused: %v", endpoint, err)
		}
	}
}

func TestOTLPFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect/v1/logs":
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
		case "/partial/v1/logs":
			body, _ := proto.Marshal(&logpb.ExportLogsServiceResponse{PartialSuccess: &logpb.ExportLogsPartialSuccess{RejectedLogRecords: 1, ErrorMessage: "dummy"}})
			w.Write(body)
		case "/slow/v1/logs":
			time.Sleep(100 * time.Millisecond)
		default:
			t.Error("followed redirect")
		}
	}))
	defer server.Close()
	for _, path := range []string{"redirect", "partial", "slow"} {
		ctx := t.Context()
		if path == "slow" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancel()
		}
		r := Remote{Endpoint: server.URL + "/" + path, Logs: true, Token: "dummy"}
		if err := r.send(ctx, []Record{{Kind: "log", Time: time.Now().Format(time.RFC3339Nano), Level: "INFO"}}); err == nil || strings.Contains(err.Error(), "dummy") {
			t.Errorf("expected safe OTLP failure on %s, got %v", path, err)
		}
	}
}
