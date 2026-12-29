package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestToolTelemetry(t *testing.T) {
	ctx := t.Context()
	id := "iter_11111111-2222-3333-4444-555555555555"
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer tp.Shutdown(context.Background())
	r := loopRuntime(t)
	cfg := mailAgent(t, r, []string{"mail"})
	r.opts.TracerProvider = tp
	r.opts.ProcessPolicy = observe.Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"}
	var received atomic.Int32
	var parent atomic.Value
	r.opts.Collect = func(data []byte, channel string) error {
		if channel != "tool" || strings.Contains(string(data), "secret") {
			t.Error("wrong channel or private data")
		}
		var records []struct {
			IterationID string `json:"iteration_id"`
			SpanID      string `json:"span_id"`
		}
		if json.Unmarshal(data, &records) == nil && len(records) > 0 {
			for _, row := range records {
				if row.IterationID != id {
					t.Error("missing verified iteration")
				}
			}
			parent.Store(records[0].SpanID)
		}
		received.Add(1)
		return nil
	}
	recordIterations(t, r, Iteration{ID: id, Agent: "bob", Status: "running"})
	dir := r.spec("bob", id).IterationDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "shim.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	if err = r.serveTools("bob", id, "secret"); err != nil {
		t.Fatal(err)
	}
	client := rpckit.UnixClient(r.toolPath(id))
	defer client.CloseIdleConnections()
	request := func(grant, token, body string, want int) {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		q, err := http.NewRequestWithContext(ctx, method, "http://local/telemetry", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("X-Tariboy-Grant", grant)
		q.Header.Set("Authorization", "Bearer "+token)
		q.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %q got %d want %d", method, grant, resp.StatusCode, want)
		}
		if want == 200 {
			var policy observe.Policy
			if json.NewDecoder(resp.Body).Decode(&policy) != nil || policy != r.opts.ProcessPolicy {
				t.Fatal(policy)
			}
		}
	}
	const batch = `[{"name":"tool.rpc.mail"}]`
	request("mail", "bad", batch, 401)
	request("mail", "secret", "", 200)
	request("other.tool", "secret", batch, 403)
	request("core.tool.list", "secret", batch, 400)
	request("mail", "secret", `[{"name":"tool.rpc.mail","iteration_id":"iter_11111111-2222-3333-4444-666666666666"}]`, 400)
	request("mail", "secret", strings.Repeat("X", 65537), 413)
	c := observe.NewToolClient(r.toolPath(id), "secret")
	defer c.Close()
	if err = c.Call(ctx, "core.mail.list", mailkit.ListParams{}, nil); err != nil {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "core.mail.list" || spans[0].Parent().SpanID().String() != parent.Load() || !strings.Contains(fmt.Sprint(spans[0].Attributes()), id) {
		t.Fatal("unlinked RPC or recursive telemetry", spans)
	}
	cfg.Capabilities = nil
	if _, err = r.Agents.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	request("mail", "secret", batch, 403)
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	request("core.tool.list", "secret", "", 403)
	if received.Load() != 1 {
		t.Fatal(received.Load())
	}
}
