package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestModuleTelemetry(t *testing.T) {
	if os.Getenv("TARIBOY_TEST_TRACE_PROVIDER") == "1" {
		var reg rpckit.Registry
		type request struct {
			Text string `json:"text"`
		}
		err := rpckit.Register(&reg, "text.read", func(ctx context.Context, in request) (string, error) {
			return in.Text, rpckit.PeerFromContext(ctx).Call(ctx, "core.agent.list", nil, nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Fatal(moduleproto.Serve(t.Context(), "sample", "1", &reg))
	}
	c := isolated(t)
	dir := filepath.Join(t.TempDir(), "telemetry")
	p, err := telemetry.Open(dir, telemetry.Options{Service: "tariboyd", Tracing: true, Local: telemetry.Levels{Level: slog.LevelDebug}, Allow: diagnosticName})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	received := make(chan struct{}, 1)
	collect := func(batch []byte, channel string) error {
		err := p.Ingest(batch, channel)
		if err == nil && bytes.Contains(batch, []byte(`"name":"provider.rpc.call"`)) {
			select {
			case received <- struct{}{}:
			default:
			}
		}
		return err
	}
	r, err := core.Open(core.Options{
		BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: "true", MailBin: "true",
		TracerProvider: p.Provider, Logger: slog.New(p.Handler(nil)),
		ProcessPolicy: observe.Policy(p.Policy()), Collect: collect,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx := t.Context()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	enableTraceProvider(t, r)
	value, err := r.Services.Call(ctx, "sample.text.read", json.RawMessage(`{"text":"private-marker"}`))
	if err != nil || string(value.(json.RawMessage)) != `"private-marker"` {
		t.Fatal(value, err)
	}
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("missing provider span")
	}
	if err := r.Modules.Disable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	spans := map[string]telemetry.Record{}
	var providerLog telemetry.Record
	for _, name := range []string{"spans", "logs"} {
		data, err := os.ReadFile(filepath.Join(dir, name+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("private-marker")) || bytes.Contains(data, []byte("sample.text.read")) {
			t.Fatal("private provider input in", name)
		}
		for line := range bytes.Lines(data) {
			var row telemetry.Record
			if err := json.Unmarshal(line, &row); err != nil {
				t.Fatal(err)
			}
			switch {
			case row.Kind == "span":
				spans[row.Name] = row
			case row.Message == "provider.rpc.call":
				providerLog = row
			}
		}
	}
	host, provider, callback := spans["core.module.invoke"], spans["provider.rpc.call"], spans["core.module.callback"]
	if host.TraceID == "" || provider.Service != "provider" || provider.TraceID != host.TraceID ||
		callback.TraceID != host.TraceID || provider.ParentSpanID != host.SpanID || callback.ParentSpanID != provider.SpanID {
		t.Fatal(host, provider, callback)
	}
	if providerLog.TraceID != provider.TraceID || providerLog.SpanID != provider.SpanID {
		t.Fatal("uncorrelated provider log", providerLog)
	}
}

func enableTraceProvider(t *testing.T, r *core.Runtime) {
	t.Helper()
	ctx := t.Context()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nTARIBOY_TEST_TRACE_PROVIDER=1 exec %q -test.run='^TestModuleTelemetry$'\n", bin)
	const manifest = `{"name":"sample","version":"1","protocol":1,"binary":"serve","services":[{"name":"text","methods":["read"]}],"permissions":{"methods":["core.agent.list"]}}`
	pkg := t.TempDir()
	for file, data := range map[string]string{"module.json": manifest, "serve": script} {
		if err := os.WriteFile(filepath.Join(pkg, file), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Modules.Install(ctx, pkg, moduleproto.Permissions{Methods: []string{"core.agent.list"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
}
