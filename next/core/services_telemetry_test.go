package core

import (
	"context"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestProviderContext(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer tp.Shutdown(t.Context())
	r := Runtime{opts: Options{TracerProvider: tp, ProcessPolicy: observe.Policy{Tracing: true}}}
	var reg rpckit.Registry
	received := make(chan string, 2)
	if err := rpckit.Register(&reg, "text.run", func(ctx context.Context, _ struct{}) (bool, error) {
		received <- rpckit.Traceparent(ctx)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, moduleproto.EventMethod, func(ctx context.Context, e moduleproto.Event) (moduleproto.Ack, error) {
		received <- rpckit.Traceparent(ctx)
		return moduleproto.Ack{ID: "1"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "stream.text.run", func(ctx context.Context, _ moduleproto.StreamRead[struct{}]) (rpckit.Page[struct{}], error) {
		received <- rpckit.Traceparent(ctx)
		return rpckit.Page[struct{}]{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	peer := toolProvider(t, t.Context(), &reg)
	p := &module.Session{Context: t.Context(), Peer: peer, Manifest: moduleproto.Manifest{Name: "sample", Services: []moduleproto.Service{{Name: "text", Methods: []string{"run"}}}}}
	s := Services{host: &testModules{session: p}, runtime: &r}
	ctx, parent := tp.Tracer("host").Start(t.Context(), "request")
	defer parent.End()
	if _, err := s.Call(ctx, "sample.text.run", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.deliverModule(ctx, peer, moduleproto.Event{ID: "1", Name: "private"}); err != nil {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatal(len(spans))
	}
	for i, name := range []string{"core.module.invoke", "core.module.event"} {
		span := spans[i]
		if got := <-received; span.Name() != name || span.Parent().SpanID() != parent.SpanContext().SpanID() || len(got) != 55 || got[36:52] != span.SpanContext().SpanID().String() {
			t.Fatal(got, span.Name())
		}
	}

	if err := r.deliverModule(ctx, peer, moduleproto.Event{ID: "2", Name: "private"}); err == nil || rec.Ended()[2].Status().Code != codes.Error {
		t.Error("wrong acknowledgment marked successful")
	}
	<-received
	untraced := Runtime{}
	off, _ := untraced.beginModule(rpckit.WithTraceparent(ctx, observe.Parent(ctx)), "core.module.invoke")
	if rpckit.Traceparent(off) != "" {
		t.Error("forwarding disabled parent")
	}
	p.Contract.Methods = []rpckit.Method{{Name: "sample.text.run", Stream: &rpckit.Stream{Mode: "persistent"}}}
	_, source := s.StreamSource("sample.text.run", nil)
	for i := range 2 {
		if _, err := source(ctx, rpckit.Cursor{Generation: "resume", After: 3}); err != nil {
			t.Fatal(err)
		}
		if got := <-received; (got != "") != (i == 0) {
			t.Fatalf("poll %d parent %s", i, got)
		}
	}
}
