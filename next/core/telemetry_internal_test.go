package core

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDeferredIterationSpan(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer provider.Shutdown(t.Context())
	r := Runtime{opts: Options{TracerProvider: provider}}
	start := time.Now().Add(-time.Second)
	ctx, end := r.beginAt(t.Context(), start, "core.iteration.launch", attribute.String("iteration_id", "PRIVATE"))
	disabled := Runtime{}
	disabled.event(ctx, "disabled")
	disabled.annotate(ctx, attribute.String("private", "PRIVATE"))
	r.event(ctx, "delivery.accepted")
	r.annotate(ctx, attribute.String("trigger", "mail"), attribute.String("agent_instance_id", "PRIVATE"))
	end(nil)
	s := rec.Ended()[0]
	if !s.StartTime().Equal(start) || len(s.Events()) != 1 || s.Events()[0].Name != "delivery.accepted" || len(s.Attributes()) != 2 {
		t.Fatalf("%v %v %v", s.StartTime(), s.Events(), s.Attributes())
	}
}

func TestDiagnosticReasons(t *testing.T) {
	for err, want := range map[error]string{harnesskit.ErrSessionLost: "session_lost", harnesskit.ErrInvalid: "invalid", harnesskit.ErrUnsupported: "unsupported", sql.ErrNoRows: "not_found"} {
		if got := diagnosticReason(fmt.Errorf("private-marker: %w", err)); got != want {
			t.Fatal(got)
		}
	}
}
