package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/logkit"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func records(t *testing.T, dir, file string) []Record {
	t.Helper()
	path := filepath.Join(dir, file)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("PRIVATE")) {
		t.Fatalf("unsafe %s: %s %v", path, data, err)
	}
	var rows []Record
	for line := range bytes.Lines(data) {
		var row Record
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestPipeline(t *testing.T) {
	t.Setenv("OTEL_LOGRECORD_ATTRIBUTE_COUNT_LIMIT", "0")
	t.Setenv("OTEL_SPAN_EVENT_COUNT_LIMIT", "0")
	t.Setenv("OTEL_ATTRIBUTE_VALUE_LENGTH_LIMIT", "1")
	dir := filepath.Join(t.TempDir(), "telemetry")
	p, err := Open(dir, Options{Service: "tariboyd", Tracing: true, Local: Levels{Level: slog.LevelDebug}})
	if err != nil {
		t.Fatal(err)
	}
	tr := p.Provider.Tracer("core.thread")
	ctx, parent := tr.Start(t.Context(), "core.thread.send")
	ctx, span := tr.Start(ctx, "core.thread.ensure", trace.WithAttributes(attribute.String("prompt", "PRIVATE"), attribute.Bool("resumed", true)))
	span.AddEvent("delivery.accepted", trace.WithAttributes(attribute.String("input", "PRIVATE")))
	span.SetStatus(codes.Error, "PRIVATE")
	logger := slog.New(p.Handler(nil)).With("component", "core.thread")
	logger.DebugContext(logkit.WithIDs(ctx, "req_1", 123), "Waiting for refresh", "prompt", "PRIVATE", "code", "thread.wait")
	span.End()
	parent.End()
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	logs := records(t, dir, "logs.jsonl")
	spans := records(t, dir, "spans.jsonl")
	if len(logs) != 1 || len(spans) != 2 {
		t.Fatalf("%+v %+v", logs, spans)
	}
	l, s := logs[0], spans[0]
	if s.ParentSpanID != spans[1].SpanID || s.SpanID == "" || s.SpanID != l.SpanID || l.TraceID != s.TraceID || l.TraceID != parent.SpanContext().TraceID().String() || l.Level != "DEBUG" || l.Code != "thread.wait" || l.RequestID != "req_1" || l.OperationID != 123 || len(s.Events) != 1 || s.Status != "ERROR" || s.Attrs["resumed"] != true {
		t.Fatalf("%+v %+v", l, s)
	}
}

func TestDisabledAndRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "telemetry")
	a, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, s := a.Provider.Tracer("core").Start(t.Context(), "core.start")
	if s.IsRecording() {
		t.Fatal("enabled")
	}
	s.End()
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	b, err := Open(dir, Options{Tracing: true, Service: "test", Rotation: logkit.Options{MaxSize: 1, MaxFiles: 2}})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		slog.New(b.Handler(nil)).Info("Started")
	}
	if err = b.Close(); err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	if len(records(t, dir, "logs.jsonl.1")) != 1 {
		t.Fatal("bad rotation")
	}
	if _, err = os.Stat(filepath.Join(dir, "logs.jsonl.2")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestStalledExport(t *testing.T) {
	wait := make(chan struct{})
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-wait
	}))
	defer server.Close()
	defer close(wait)
	dir := filepath.Join(t.TempDir(), "telemetry")
	p, err := Open(dir, Options{Tracing: true, Service: "test", Remote: Remote{Endpoint: server.URL, Logs: true}})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(p.Handler(nil))
	logger.Info("Ready")
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("no export")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for {
		if data, _ := os.ReadFile(filepath.Join(dir, "logs.jsonl")); bytes.Contains(data, []byte("Ready")) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("blocked local writer")
		case <-time.After(10 * time.Millisecond):
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = p.Close() }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("blocked close")
	}
}

func TestLogsOnly(t *testing.T) {
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/logs" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		body, _ = io.ReadAll(r.Body)
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "telemetry")
	p, err := Open(dir, Options{Service: "test", Remote: Remote{Endpoint: server.URL, Logs: true, Levels: Levels{Level: slog.LevelWarn}}})
	if err != nil {
		t.Fatal(err)
	}
	_, span := p.Provider.Tracer("core").Start(t.Context(), "core.start")
	if span.IsRecording() {
		t.Fatal("trace enabled")
	}
	span.End()
	logger := slog.New(p.Handler(nil))
	logger.Info("Filtered")
	logger.Warn("Included", "error", "PRIVATE")
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if !bytes.Contains(body, []byte("Included")) || bytes.Contains(body, []byte("Filtered")) || bytes.Contains(body, []byte("PRIVATE")) {
		t.Fatal(string(body))
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestRejectUnsafeService(t *testing.T) {
	if _, err := Open(t.TempDir(), Options{Service: "https://PRIVATE", Tracing: true}); err == nil {
		t.Fatal("unsafe service")
	}
}

func TestBusyRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "telemetry")
	p, err := Open(dir, Options{Service: "test", Tracing: true, Rotation: logkit.Options{MaxSize: 1}})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(p.Handler(nil))
	logger.Info("Started")
	logger.Info("Started")
	done := make(chan struct{})
	go func() { defer close(done); _ = p.Close() }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("blocked on reader lock")
	}
}

func TestRejectFalseIdentifiers(t *testing.T) {
	if safeAttr("thread_id", "thread_PRIVATE") {
		t.Fatal("non-ID text accepted")
	}
}

func TestHostCatalog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "telemetry")
	var out bytes.Buffer
	p, err := Open(dir, Options{Service: "test", Tracing: true, Console: &out, Allow: func(s string) bool { return s == "core" || s == "core.start" }})
	if err != nil {
		t.Fatal(err)
	}
	tr := p.Provider.Tracer("core")
	_, span := tr.Start(t.Context(), "core.start")
	span.AddEvent("PRIVATE")
	span.End()
	_, span = tr.Start(t.Context(), "PRIVATE")
	span.End()
	slog.New(p.Handler(nil)).Info("untrusted PRIVATE", "code", "PRIVATE", "component", "PRIVATE")
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "PRIVATE") || len(records(t, dir, "spans.jsonl")) != 1 || len(records(t, dir, "logs.jsonl")) != 1 {
		t.Fatal("unapproved fields")
	}
}

func TestIterationStatus(t *testing.T) {
	if !safeAttr("iteration_status", "failed") || safeAttr("iteration_status", "private") {
		t.Fatal("expected only known statuses")
	}
}

func TestAgentRunID(t *testing.T) {
	id := "iter_41a39554-64b9-4c7a-958e-89ac8ef62928"
	if !safeAttr("run_id", id) || safeAttr("thread_id", id) {
		t.Fatal("agent run ID must correlate as an iteration")
	}
}

func TestDiagnosticEnums(t *testing.T) {
	if !safeAttr("reason", "session_lost") || !safeAttr("thread_status", "interrupted") || safeAttr("reason", "private") {
		t.Fatal("diagnostic attributes")
	}
}
