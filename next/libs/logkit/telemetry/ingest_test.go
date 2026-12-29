package telemetry

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
)

const clientTime = "2026-12-29T11:00:00Z"
const clientTrace = "11111111111111111111111111111111"
const clientSpan = "2222222222222222"
const requestID = "req_41a39554-64b9-4c7a-958e-89ac8ef62928"
const clientLog = `{"v":1,"kind":"log","service":"web","component":"web.rpc","time":"2026-12-29T11:00:00Z","level":"INFO","code":"operation.started"}`

func clientRecord() Record {
	return Record{Version: 1, Kind: "span", Time: clientTime, Service: "web", Component: "web.rpc", Name: "web.rpc.call", SpanKind: "client",
		Status: "UNSET", TraceID: clientTrace, SpanID: clientSpan, ParentSpanID: "3333333333333333", DurationMS: 0.125,
		Attrs: map[string]any{"count": 3, "transport": "http"}, Links: []Link{{TraceID: clientTrace, SpanID: "4444444444444444"}}}
}

func TestIngestOperator(t *testing.T) {
	dir := t.TempDir() + "/telemetry"
	p, err := Open(dir, Options{Service: "tariboyd", Tracing: true, Local: Levels{Level: slog.LevelWarn, Components: map[string]slog.Level{"web.rpc": slog.LevelDebug}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Policy(); got != p.opts.Policy() || got != (Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"}) {
		t.Fatal(got)
	}
	span := clientRecord()
	log := Record{Version: 1, Kind: "log", Time: clientTime, Service: "web", Component: "web.rpc", TraceID: clientTrace, SpanID: clientSpan,
		Code: "operation.finished", Level: "DEBUG", Message: "web.rpc.call"}
	filtered := log
	filtered.Component, filtered.Service, filtered.Message = "cli.rpc", "cli", ""
	batch, _ := json.Marshal([]Record{span, log, filtered})
	if err = p.Ingest(batch, "operator"); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	logs, spans := records(t, dir, "logs.jsonl"), records(t, dir, "spans.jsonl")
	if len(logs) != 1 || len(spans) != 1 || logs[0].SpanID != span.SpanID || logs[0].Service != "operator.web" || spans[0].Service != "operator.web" || spans[0].TraceID != clientTrace || spans[0].ParentSpanID != span.ParentSpanID || spans[0].DurationMS != span.DurationMS || spans[0].Time != "2026-12-29T11:00:00.000000000Z" {
		t.Fatalf("%+v %+v", logs, spans)
	}
}

func TestIngestRejectsBeforeQueueing(t *testing.T) {
	p := &Pipeline{opts: Options{Tracing: true}, local: make(chan Record, 128)}
	for _, change := range []func(*Record){
		func(r *Record) { r.Service = "tariboyd" }, func(r *Record) { r.Version = 2 }, func(r *Record) { r.Component = "cli.rpc" },
		func(r *Record) { r.Name = "web.rpc.PRIVATE" }, func(r *Record) { r.Message = "PRIVATE" }, func(r *Record) { r.SpanKind = "server" },
		func(r *Record) { r.Time = "9999-12-29T10:00:00Z" }, func(r *Record) { r.DurationMS = -1 }, func(r *Record) { r.DurationMS = 1e15 },
		func(r *Record) { r.TraceID = strings.Repeat("0", 32) }, func(r *Record) { r.SpanID = "PRIVATE" }, func(r *Record) { r.ParentSpanID = r.SpanID },
		func(r *Record) { r.RequestID = requestID }, func(r *Record) { r.OperationID = 12 }, func(r *Record) { r.ThreadID = "thread_PRIVATE" },
		func(r *Record) { r.Links[0].TraceID = "private" }, func(r *Record) {
			r.Events = []Event{{Time: clientTime, Name: "gap", Attrs: map[string]any{"prompt": "PRIVATE"}}}
		},
		func(r *Record) { r.Attrs["input"] = "PRIVATE" }, func(r *Record) { r.Attrs["request_id"] = requestID }, func(r *Record) { r.Attrs["outcome"] = "PRIVATE" },
		func(r *Record) { r.Attrs["count"] = -1 }, func(r *Record) { r.Attrs["count"] = 0.5 }, func(r *Record) { r.Attrs["count"] = 1e24 },
	} {
		r := clientRecord()
		change(&r)
		b, _ := json.Marshal([]Record{clientRecord(), r})
		if err := p.Ingest(b, "operator"); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("expected safe rejection for %+v", r)
		}
	}
	for _, s := range []string{"[]", "null", "[" + clientLog + "][]", "[" + strings.Repeat(clientLog+",", 64) + clientLog + "]",
		"[" + strings.Repeat(" ", 65536) + clientLog + "]", "[" + clientLog[:len(clientLog)-1] + `,"input":"PRIVATE"}]`,
		"[" + strings.Replace(clientLog, "INFO", "WARN+1", 1) + "]", "[" + strings.Replace(clientLog, "operation.started", "PRIVATE", 1) + "]",
		"[" + clientLog[:len(clientLog)-1] + `,"message":"PRIVATE"}]`} {
		if p.Ingest([]byte(s), "operator") == nil {
			t.Fatal("accepted invalid batch")
		}
	}
	if p.Ingest([]byte("["+clientLog+"]"), "shim") == nil || len(p.local) > 0 {
		t.Fatal("untrusted record enqueued")
	}
}

func TestIngestLogsOnly(t *testing.T) {
	var disabled *Pipeline
	if disabled.Policy() != (Policy{}) || disabled.Ingest([]byte("["+clientLog+"]"), "operator") == nil {
		t.Fatal("nil pipeline enabled")
	}
	p := &Pipeline{opts: Options{Remote: Remote{Logs: true, Traces: true}}, remote: make(chan Record, 2)}
	log := Record{Version: 1, Kind: "log", Time: clientTime, Service: "web", Component: "web.rpc", TraceID: clientTrace, SpanID: clientSpan,
		Code: "operation.started", Level: "INFO"}
	data, _ := json.Marshal([]Record{clientRecord(), log})
	if err := p.Ingest(data, "operator"); err != nil {
		t.Fatal(err)
	}
	if p.Policy() != (Policy{Logs: true, LogLevel: "INFO"}) || len(p.remote) != 1 {
		t.Fatal(p.Policy(), len(p.remote))
	}
	r := <-p.remote
	if r.Kind != "log" || r.TraceID != "" || r.SpanID != "" || r.Message != "operation.started" || r.Service != "operator.web" {
		t.Fatal(r)
	}
}

func TestIngestAtBatchLimit(t *testing.T) {
	p := &Pipeline{opts: Options{Tracing: true, Remote: Remote{Traces: true, Logs: true}}, local: make(chan Record, 64), remote: make(chan Record, 64)}
	body := "[" + strings.Repeat(clientLog+",", 63) + clientLog + "]"
	data := []byte(body + strings.Repeat(" ", (64<<10)-len(body)))
	if err := p.Ingest(data, "operator"); err != nil || len(p.local) != 64 || len(p.remote) != 64 {
		t.Fatalf("queued %d local and %d remote: %v", len(p.local), len(p.remote), err)
	}
}

func TestRequestIDForHostSpans(t *testing.T) {
	var r Record
	r.attr(attribute.String("request_id", "PRIVATE"))
	if r.RequestID != "" {
		t.Fatal("invalid request ID")
	}
	r.attr(attribute.String("request_id", requestID))
	if r.RequestID != requestID {
		t.Fatal("lost request ID")
	}
}

func TestPrivateIngest(t *testing.T) {
	p := &Pipeline{opts: Options{Tracing: true}, local: make(chan Record, 16)}
	for channel, name := range map[string]string{"shim": "shim.session.send", "provider": "provider.rpc.call", "tool": "tool.rpc.call"} {
		r := clientRecord()
		r.Service, r.Component, r.Name = channel, name[:strings.LastIndexByte(name, '.')], name
		data, _ := json.Marshal([]Record{r})
		if p.Ingest(data, "operator") == nil || p.Ingest(data, channel) != nil {
			t.Fatal(channel)
		}
		if got := (<-p.local).Service; got != channel {
			t.Fatal(got)
		}
		r.Name = channel + ".rpc.PRIVATE"
		data, _ = json.Marshal([]Record{r})
		if p.Ingest(data, channel) == nil {
			t.Fatal("accepted arbitrary name")
		}
	}
}
