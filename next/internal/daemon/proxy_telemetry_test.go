package daemon

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
)

func TestProxyTelemetry(t *testing.T) {
	if proxyObserver(nil) != nil {
		t.Fatal("enabled by default")
	}
	dir := filepath.Join(t.TempDir(), "telemetry")
	var console bytes.Buffer
	p, err := telemetry.Open(dir, telemetry.Options{Console: &console, ConsoleLevels: telemetry.Levels{Level: slog.LevelDebug}, Service: "tariboyd", Tracing: true, Local: telemetry.Levels{Level: slog.LevelDebug}, Allow: diagnosticName})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	start := proxyObserver(p)
	const thread = "thread_11111111-2222-3333-4444-555555555555"
	const it = "iter_11111111-2222-3333-4444-555555555555"
	http := start(thread, "", false)
	ws := start("", it, true)
	http(aiproxy.Progress{First: true})
	http(aiproxy.Progress{Status: "ok", HTTPStatus: 200, Bytes: 135})
	ws(aiproxy.Progress{Status: "client_closed"})
	start("private-marker", "private-marker", false)(aiproxy.Progress{Status: "private-marker", HTTPStatus: 429})
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []telemetry.Record {
		data, err := os.ReadFile(filepath.Join(dir, name+".jsonl"))
		if err != nil || bytes.Contains(data, []byte("private-marker")) {
			t.Fatal("missing or unsafe diagnostics", err)
		}
		var out []telemetry.Record
		for line := range bytes.Lines(data) {
			var r telemetry.Record
			if err := json.Unmarshal(line, &r); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	if console.Len() != 0 {
		t.Fatal("proxy blocked on synchronous output")
	}
	spans, logs := read("spans"), read("logs")
	if len(spans) != 3 || len(logs) != 7 {
		t.Fatal(spans, logs)
	}
	a, b, c := spans[0], spans[1], spans[2]
	if a.Name != "proxy.request" || a.ThreadID != thread || a.Attrs["bytes"] != float64(135) || a.Attrs["http_status"] != float64(200) || len(a.Events) != 1 || a.Events[0].Name != "proxy.first_byte" || a.Attrs["first_byte_ms"] == nil {
		t.Fatal(a)
	}
	if b.TraceID == a.TraceID || b.IterationID != it || b.Attrs["transport"] != "ws" || b.Attrs["outcome"] != "canceled" || b.Status == "ERROR" || c.Status != "ERROR" || c.Attrs["proxy_status"] != nil {
		t.Fatal(b, c)
	}
	if logs[2].SpanID != a.SpanID || logs[2].Message != "proxy.first_byte" || logs[2].ThreadID != thread || logs[6].Level != "ERROR" {
		t.Fatal(logs)
	}
}
