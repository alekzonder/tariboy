package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"go.opentelemetry.io/otel/trace"
)

func rpcRecords(t *testing.T, dir, file string) []telemetry.Record {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, file+".jsonl"))
	check(t, err)
	if bytes.Contains(data, []byte("private-marker")) {
		t.Fatal("private RPC data leaked")
	}
	var records []telemetry.Record
	for row := range bytes.Lines(data) {
		var record telemetry.Record
		check(t, json.Unmarshal(row, &record))
		records = append(records, record)
	}
	return records
}

func TestRPCTrace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trace")
	pipeline, err := telemetry.Open(dir, telemetry.Options{Service: "tariboyd", Tracing: true, Allow: RPCName})
	check(t, err)
	defer pipeline.Close()
	var r rpckit.Registry
	ready, release := make(chan bool, 2), make(chan bool)
	check(t, rpckit.Register(&r, "core.agent.list", func(ctx context.Context, _ struct{}) (string, error) {
		if rpckit.PeerFromContext(ctx) != nil {
			ready <- true
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return trace.SpanContextFromContext(ctx).TraceID().String(), nil
	}))
	s, err := New(&core.Runtime{}, &r, nil, Access{Kind: Local, Settings: &Settings{Telemetry: pipeline}, Logger: slog.New(pipeline.Handler(nil))}, nil)
	check(t, err)
	defer s.Close()
	h := httptest.NewServer(s)
	defer h.Close()
	const one = "00-11111111111111111111111111111111-2222222222222222-01"
	const two = "00-33333333333333333333333333333333-4444444444444444-00"
	const three = "00-55555555555555555555555555555555-6666666666666666-01"
	p, err := rpckit.Dial(t.Context(), "ws"+strings.TrimPrefix(h.URL, "http")+"/rpc", nil, http.Header{"Traceparent": {three}}, nil)
	check(t, err)
	defer p.Close()
	results := make(chan string, 2)
	for _, parent := range []string{one, two} {
		go func() {
			var got string
			if err := p.Call(rpckit.WithTraceparent(t.Context(), parent), "core.agent.list", nil, &got); err != nil || got != parent[3:35] {
				results <- "wrong WebSocket parent"
				return
			}
			results <- ""
		}()
	}
	await(t, ready)
	await(t, ready)
	close(release)
	for range 2 {
		if failure := await(t, results); failure != "" {
			t.Fatal(failure)
		}
	}
	c := rpckit.HTTPClient{URL: h.URL + "/rpc"}
	var got string
	check(t, c.Call(rpckit.WithTraceparent(t.Context(), three), "core.agent.list", nil, &got))
	if got != three[3:35] {
		t.Fatal(got)
	}
	c.Header = http.Header{"Traceparent": {"private-marker"}}
	if err := c.Call(t.Context(), "private-marker", nil, nil); err == nil {
		t.Fatal("unknown RPC succeeded")
	}
	check(t, pipeline.Close())
	spans := rpcRecords(t, dir, "spans")
	logs := rpcRecords(t, dir, "logs")
	if len(spans) != 4 || len(logs) != 4 {
		t.Fatal(spans, logs)
	}
	parents := map[string]string{one[3:35]: one[36:52], two[3:35]: two[36:52], three[3:35]: three[36:52]}
	for _, span := range spans {
		if span.ParentSpanID != parents[span.TraceID] || span.RequestID == "" || span.SpanKind != "server" {
			t.Fatal(span)
		}
		if span.ParentSpanID == "" && (span.Name != "rpc.other" || span.Status != "ERROR") {
			t.Fatal(span)
		}
		if !slices.ContainsFunc(logs, func(log telemetry.Record) bool {
			return span.RequestID == log.RequestID && span.TraceID == log.TraceID && span.SpanID == log.SpanID
		}) {
			t.Fatal("missing correlated log", span)
		}
	}
}

func TestTelemetryPreflight(t *testing.T) {
	a := Access{Kind: Local, AllowedOrigins: []string{"http://localhost:3000"}}
	for _, tc := range []struct {
		path, method, header string
		want                 int
	}{
		{"/rpc", "POST", "Traceparent", 204},
		{"/rpc", "POST", "Baggage", 403},
		{"/rpc", "POST", "X-Tariboy-Instance", 403},
		{"/telemetry", "GET", "Authorization", 204},
		{"/telemetry", "POST", "X-Tariboy-Instance", 204},
		{"/login", "POST", "Traceparent", 403},
	} {
		q := httptest.NewRequest(http.MethodOptions, tc.path, nil)
		q.Header.Set("Origin", a.AllowedOrigins[0])
		q.Header.Set("Access-Control-Request-Method", tc.method)
		q.Header.Set("Access-Control-Request-Headers", tc.header)
		w := httptest.NewRecorder()
		if !a.cors(w, q) || w.Code != tc.want || (w.Code == 204 && !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), tc.header)) {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
}

func TestWatchTrace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trace")
	pipeline, err := telemetry.Open(dir, telemetry.Options{Service: "tariboyd", Tracing: true, Allow: RPCName})
	check(t, err)
	defer pipeline.Close()
	f := feed{subscriptions: make(chan chan core.Event, 1)}
	var r rpckit.Registry
	reads := 0
	check(t, rpckit.Register(&r, "core.agent.list", func(ctx context.Context, _ struct{}) (int, error) {
		reads++
		return reads, nil
	}))
	s, err := New(&core.Runtime{Events: f}, &r, map[string][]string{"core.agent.list": {"agent."}}, Access{Kind: Local, Settings: &Settings{Telemetry: pipeline}}, nil)
	check(t, err)
	defer s.Close()
	h := httptest.NewServer(s)
	defer h.Close()
	p, err := rpckit.Dial(t.Context(), "ws"+strings.TrimPrefix(h.URL, "http")+"/rpc", nil, nil, nil)
	check(t, err)
	defer p.Close()
	updates, _, err := p.Subscribe("daemon.changed")
	check(t, err)
	check(t, p.Call(t.Context(), "daemon.watch", watchRequest{ID: "private-marker", Method: "core.agent.list"}, nil))
	await(t, updates)
	events := await(t, f.subscriptions)
	events <- core.Event{Name: "agent.change"}
	await(t, updates)
	check(t, p.Call(t.Context(), "daemon.unwatch", map[string]string{"id": "private-marker"}, nil))
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(dir, "spans.jsonl"))
		check(t, err)
		if bytes.Contains(data, []byte("rpc.stream.finish")) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	check(t, pipeline.Close())
	spans := rpcRecords(t, dir, "spans")
	var watch telemetry.Record
	for _, span := range spans {
		if span.Name == "rpc.daemon.watch" {
			watch = span
		}
	}
	if watch.SpanID == "" {
		t.Fatal("missing watch")
	}
	var linked, children int
	for _, span := range spans {
		if span.ParentSpanID == watch.SpanID && span.Name == "rpc.core.agent.list" {
			children++
		}
		if len(span.Links) == 1 && span.Links[0].SpanID == watch.SpanID && span.TraceID != watch.TraceID {
			linked++
		}
		if span.Name == "rpc.stream.finish" && span.Attrs["count"] != float64(2) {
			t.Fatal(span)
		}
	}
	if children != 1 || linked != 3 {
		t.Fatal("missing snapshot, first delivery, refresh or final count", spans)
	}
}

func TestDisabledTraceRPC(t *testing.T) {
	s := &Server{access: Access{Settings: &Settings{}}}
	ctx := rpckit.WithTraceparent(t.Context(), "00-11111111111111111111111111111111-2222222222222222-01")
	got, end := s.requestContext(ctx, "core.thread.send")
	if end != nil || trace.SpanContextFromContext(got).IsValid() || rpckit.Traceparent(got) != "" {
		t.Fatal("remote trace context retained when disabled")
	}
}

func TestAdminTraceRPC(t *testing.T) {
	p, err := telemetry.Open(t.TempDir()+"/telemetry", telemetry.Options{Tracing: true})
	check(t, err)
	defer p.Close()
	s := &Server{access: Access{Kind: Admin, Settings: &Settings{Telemetry: p}}}
	ctx := rpckit.WithTraceparent(t.Context(), "00-11111111111111111111111111111111-2222222222222222-01")
	got, end := s.requestContext(ctx, "daemon.status")
	if end != nil || trace.SpanContextFromContext(got).IsValid() || rpckit.Traceparent(got) != "" {
		t.Fatal("admin RPC propagated caller telemetry")
	}
}

func TestRPCContextOutcome(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trace")
	p, err := telemetry.Open(dir, telemetry.Options{Tracing: true})
	check(t, err)
	s := &Server{access: Access{Kind: Local, Settings: &Settings{Telemetry: p}}}
	for _, fail := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		_, finish := s.traceRPC(ctx, "core.thread.send", newRequestID())
		cancel()
		if fail {
			finish(&rpckit.Error{Code: -32000})
		} else {
			finish(nil)
		}
	}
	check(t, p.Close())
	spans := rpcRecords(t, dir, "spans")
	if len(spans) != 2 || spans[0].Attrs["outcome"] != "canceled" || spans[1].Attrs["outcome"] != "success" {
		t.Fatal(spans)
	}
}
