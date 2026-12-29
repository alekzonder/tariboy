package core_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRuntimeTelemetry(t *testing.T) {
	var out bytes.Buffer
	rec := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer provider.Shutdown(context.Background())
	ctx, parent := provider.Tracer("host").Start(t.Context(), "host.start")
	defer parent.End()
	open := func(on bool) *core.Runtime {
		opts := core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true",
			Logger: slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))}
		if on {
			opts.TracerProvider = provider
		}
		r, err := core.Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}
	a, b := open(true), open(false)
	if err := b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rec.Ended()) != 0 {
		t.Fatal("disabled runtime used parent provider")
	}
	canceled, cancel := context.WithCancelCause(ctx)
	cancel(errors.New("PRIVATE"))
	if !errors.Is(a.Start(canceled), context.Canceled) {
		t.Fatal("lost cancellation")
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(ctx); err == nil {
		t.Fatal("double start")
	}
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	var starts []sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.Name() == "core.runtime.start" {
			if s.Parent().SpanID() != parent.SpanContext().SpanID() {
				t.Fatal("lost caller")
			}
			starts = append(starts, s)
		}
	}
	if len(starts) != 3 || starts[0].Status().Code == codes.Error || starts[1].Status().Code == codes.Error || starts[2].Status().Code != codes.Error {
		t.Fatalf("start spans %+v", starts)
	}
	if !strings.Contains(out.String(), "core.runtime.start") || strings.Contains(out.String(), "PRIVATE") {
		t.Fatal(out.String())
	}
}

func TestAgentPatchTelemetry(t *testing.T) {
	o := iterationOptions(t, "exit 0")
	r, rec := tracedAgent(t, &o)
	prompt := "private-marker"
	if _, err := r.Agents.Patch(t.Context(), core.AgentPatch{Name: "bob", Prompt: &prompt}); err != nil {
		t.Fatal(err)
	}
	agentSpans(t, rec, "core.agent.patch")
}
