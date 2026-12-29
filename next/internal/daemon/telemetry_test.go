package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestDaemonTelemetry(t *testing.T) {
	c := isolated(t)
	path := filepath.Join(t.TempDir(), "daemon.yaml")
	if err := os.WriteFile(path, []byte("tracing:\n  enabled: true\nlogging:\n  components:\n    core.runtime: debug\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_CONFIG", path)
	c, err := config.Load([]string{"--listen=", "--shim-bin=true", "--mail-bin=true"})
	if err != nil {
		t.Fatal(err)
	}
	c.Proxy.ExplicitRates = true
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	for {
		if _, err := os.Stat(c.PIDFile()); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("daemon stopped early: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := rpckit.UnixClient(c.Socket())
	defer client.CloseIdleConnections()
	request := func(method, instance, body string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://local/telemetry", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tariboy-Instance", instance)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("expected %d, got %d: %v", want, res.StatusCode, err)
		}
		return string(data)
	}
	var policy struct {
		Instance      string
		Tracing, Logs bool
	}
	data := request("GET", "", "", 200)
	if json.Unmarshal([]byte(data), &policy) != nil || policy.Instance == "" || !policy.Tracing || !policy.Logs || strings.Contains(data, "otlp") {
		t.Fatal(data)
	}
	body := `[{"v":1,"service":"web","component":"web.rpc","kind":"log","time":"2026-12-29T12:00:00Z","level":"INFO","code":"operation.started"}]`
	request("POST", "wrong", body, 409)
	request("POST", policy.Instance, "[]", 400)
	request("POST", policy.Instance, strings.Repeat("x", 65537), 413)
	request("POST", policy.Instance, body, 204)
	rpc := rpckit.HTTPClient{Client: client, URL: "http://local/rpc"}
	const tid = "11111111111111111111111111111111"
	ctx = rpckit.WithTraceparent(ctx, "00-"+tid+"-2222222222222222-01")
	if err := rpc.Call(ctx, "core.thread.create", map[string]string{"harness": "stub", "cwd": t.TempDir(), "execution_mode": "exec", "permission_mode": "default", "title": "private-marker"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := rpc.Call(ctx, "core.thread.cancel", map[string]string{"id": "private-marker"}, nil); err == nil {
		t.Fatal("expected invalid thread")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.BaseDir, "logs", "telemetry")
	for filename, expected := range map[string][]string{
		c.Log():                           {"core.runtime.start", "RPC request"},
		filepath.Join(dir, "spans.jsonl"): {"core.runtime.start", "rpc.core.thread.cancel", "core.thread.cancel"},
		filepath.Join(dir, "logs.jsonl"):  {"core.runtime.start", "operator.web", "core.thread.cancel", "trace_id", "span_id"},
	} {
		contents, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range expected {
			if !strings.Contains(string(contents), want) || strings.Contains(string(contents), "private-marker") {
				t.Errorf("%s missing %s or leaked private data: %.1200s", filename, want, contents)
			}
		}
	}

	var server, child, log telemetry.Record
	for _, file := range []string{"spans.jsonl", "logs.jsonl"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var r telemetry.Record
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatal(err)
			}
			switch r.Name {
			case "rpc.core.thread.create":
				server = r
			case "core.thread.create":
				child = r
			}
			if r.Message == "thread changed" {
				log = r
			}
		}
	}
	if server.TraceID != tid || server.ParentSpanID != "2222222222222222" || child.TraceID != tid || child.ParentSpanID != server.SpanID || log.TraceID != tid || log.SpanID != child.SpanID || log.ThreadID != child.ThreadID || server.RequestID == "" || server.RequestID != log.RequestID {
		t.Fatal(server, child, log)
	}
}

func TestDiagnosticCatalog(t *testing.T) {
	for _, name := range []string{"operation.canceled", "iteration.busy", "thread.lost", "Operation canceled", "Starting core.image.pull", "rpc.core.thread.send"} {
		if !diagnosticName(name) {
			t.Errorf("dropped %q", name)
		}
	}
	for _, name := range []string{"operation.private", "Starting private", "core.thread.send: private"} {
		if diagnosticName(name) {
			t.Error("allowed private data")
		}
	}
}
