package observe

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func TestObserve(t *testing.T) {
	off := New("cli", Policy{})
	ctx, end := off.Begin(t.Context(), "cli.rpc.call")
	end(nil)
	if off != nil || off.Drain() != nil || Parent(ctx) != "" {
		t.Fatal("enabled")
	}
	b := New("shim", Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"})
	ctx, end = b.Begin(Extract(ctx, "00-11111111111111111111111111111111-2222222222222222-01"), "shim.session.send")
	if len(Parent(ctx)) != 55 {
		t.Fatal("missing W3C parent")
	}
	early := b.Drain()
	end(errors.New("PRIVATE"))
	late := b.Drain()
	if bytes.Contains(late, []byte("PRIVATE")) || !bytes.Contains(early, []byte("operation.started")) || !bytes.Contains(late, []byte("operation.finished")) {
		t.Fatal(string(early), string(late))
	}
	var records []record
	if json.Unmarshal(late, &records) != nil || len(records) != 2 {
		t.Fatal(string(late))
	}
	for _, r := range records {
		if r.TraceID != "11111111111111111111111111111111" || r.SpanID != Parent(ctx)[36:52] || r.Component != "shim.session" {
			t.Fatal(r)
		}
		if r.Kind == "span" && (r.ParentSpanID != "2222222222222222" || r.Status != "ERROR") {
			t.Fatal(r)
		}
	}
	if b.Drain() != nil {
		t.Fatal("duplicate records")
	}
}

func TestBounded(t *testing.T) {
	b := New("cli", Policy{Logs: true, LogLevel: "ERROR"})
	var wg sync.WaitGroup
	for i := range 160 {
		wg.Go(func() {
			_, end := b.Begin(t.Context(), "cli.rpc.call")
			if i%2 == 0 {
				end(nil)
			} else {
				end(errors.New("PRIVATE"))
			}
		})
	}
	wg.Wait()
	data := b.Drain()
	var records []record
	if len(data) > 65536 || json.Unmarshal(data, &records) != nil || len(records) != 64 || bytes.Contains(data, []byte("PRIVATE")) {
		t.Fatal("invalid batch", len(data), len(records))
	}
	for _, r := range records {
		if r.Kind != "log" || r.Level != "ERROR" || r.TraceID != "" {
			t.Fatal(r)
		}
	}
}

func TestUnknownAction(t *testing.T) {
	policy := Policy{Tracing: true}
	if New("PRIVATE", policy) != nil {
		t.Error("unknown service")
	}
	b := New("shim", policy)
	for _, name := range []string{"shim.session.PRIVATE", "provider.rpc.call", "shim.session.send"} {
		_, finish := b.Begin(t.Context(), name)
		finish(nil)
	}
	data := b.Drain()
	var records []record
	if json.Unmarshal(data, &records) != nil || len(records) != 1 || records[0].Name != "shim.session.send" {
		t.Fatal("unexpected actions in batch")
	}
}
