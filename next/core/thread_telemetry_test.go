package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestThreadTelemetry(t *testing.T) {
	ctx := t.Context()
	recorder := tracetest.NewSpanRecorder()
	o := iterationOptions(t, "exit 1")
	o.TracerProvider = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	batches := make(chan []byte, 32)
	o.ProcessPolicy = observe.Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"}
	o.Collect = func(data []byte, channel string) error {
		if channel == "shim" {
			select {
			case batches <- data:
			default:
			}
		}
		return errors.New("collector offline")
	}
	bin, _ := filepath.Abs("internal/testdata")
	o.Environment = append(o.Environment, "PATH="+bin+":/bin:/usr/bin")
	launching, release := make(chan struct{}, 1), make(chan struct{})
	o.PrepareThread = func(ctx context.Context, id, run, harness string) (string, error) {
		launching <- struct{}{}
		select {
		case <-release:
			return "http://127.0.0.1:1/private-marker/v1", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	r := runtimeForIteration(t, o)
	th, err := r.Threads.Create(ctx, core.ThreadConfig{CWD: t.TempDir(), Harness: "opencode", Model: "fake", PermissionMode: "default", Title: "private-marker"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Threads.Remove(ctx, th.ID)
	sent := make(chan error, 1)
	go func() {
		_, err := r.Threads.SendRequest(ctx, core.ThreadSend{ID: th.ID, Text: "private-marker", ClientRequestID: "private-marker"})
		sent <- err
	}()
	select {
	case <-launching:
	case err := <-sent:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("launch timeout")
	}
	busy := r.Threads.Send(ctx, th.ID, "private-marker")
	timeout, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	_, historyErr := r.Threads.History(timeout, th.ID)
	cancel()
	close(release)
	if err := <-sent; err != nil || !errors.Is(busy, harnesskit.ErrBusy) || !errors.Is(historyErr, context.DeadlineExceeded) {
		t.Fatal(err, busy, historyErr)
	}
	for i := range 2 {
		if i > 0 {
			if err := r.Threads.Send(ctx, th.ID, "private-marker"); err != nil {
				t.Fatal(err)
			}
		}
		awaitIteration(t, func() bool { got, err := r.Threads.Get(ctx, th.ID); return err == nil && got.Status == "permission" })
		if err := r.Threads.Cancel(ctx, th.ID); err != nil {
			t.Fatal(err)
		}
		awaitIteration(t, func() bool { got, err := r.Threads.Get(ctx, th.ID); return err == nil && got.Status == "ready" })
	}
	checkShimParents(t, batches, recorder)
	if err := r.Threads.Unload(ctx, th.ID); err != nil {
		t.Fatal(err)
	}

	counts := map[string]int{}
	var sends []sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if strings.Contains(fmt.Sprint(span.Name(), span.Attributes(), span.Events(), span.Status()), "private-marker") {
			t.Fatal("private text leaked")
		}
		counts[span.Name()]++
		if span.Name() == "core.thread.finish" && !strings.Contains(fmt.Sprint(span.Attributes()), "thread_status") {
			t.Fatal(span.Attributes())
		}
		if span.Name() == "core.thread.send" {
			sends = append(sends, span)
		}
	}
	for name, want := range map[string]int{"create": 1, "send": 3, "launch": 1, "history": 1, "history_wait": 1, "ensure": 2, "delivery": 2, "cancel": 2, "unload": 1, "finish": 1} {
		if counts["core.thread."+name] != want {
			t.Fatalf("expected %d spans for %s, got %v", want, name, counts)
		}
	}
	for i, send := range sends {
		children := map[string]bool{}
		for _, span := range recorder.Ended() {
			if span.Parent().SpanID() == send.SpanContext().SpanID() {
				children[span.Name()] = true
			}
		}
		if i == 0 {
			if len(children) > 0 || !strings.Contains(fmt.Sprint(send.Attributes()), "busy") {
				t.Fatalf("busy send: %v %v", children, send.Attributes())
			}
			continue
		}
		if !children["core.thread.read"] || !children["core.thread.ensure"] || !children["core.thread.delivery"] || !strings.Contains(fmt.Sprint(send.Events()), "delivery.accepted") {
			t.Fatalf("send: %v %v", children, send.Events())
		}
	}
}

func TestThreadTelemetryRefresh(t *testing.T) {
	ctx := t.Context()
	recorder := tracetest.NewSpanRecorder()
	o := iterationOptions(t, "exit 0")
	o.TracerProvider = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	finishing, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	o.FinishedThread = func(id, run string) {
		close(finishing)
		<-release
	}
	r := runtimeForIteration(t, o)
	th := newProcessThread(t, r, "exec")
	if err := r.Threads.Send(ctx, th.ID, "launch"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finishing:
	case <-time.After(5 * time.Second):
		t.Fatal("process completion timeout")
	}
	timeout, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := r.Threads.Send(timeout, th.ID, "late"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	var reads, waits, processes int
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "core.thread.read":
			reads++
		case "core.thread.process":
			processes++
		case "core.thread.refresh_wait":
			waits++
			if !strings.Contains(fmt.Sprint(span.Attributes()), "timeout") || !span.EndTime().After(span.StartTime()) {
				t.Fatalf("unmeasured refresh wait %v", span.Attributes())
			}
		}
	}
	if reads != 1 || waits != 1 || processes != 1 {
		t.Fatalf("reads=%d waits=%d processes=%d", reads, waits, processes)
	}
}

func checkShimParents(t *testing.T, batches <-chan []byte, recorder *tracetest.SpanRecorder) {
	t.Helper()
	parents := map[string]string{}
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "core.thread.delivery", "core.thread.launch":
			sc := span.SpanContext()
			parents[sc.SpanID().String()] = sc.TraceID().String()
		}
	}
	timeout := time.After(4 * time.Second)
	for len(parents) > 0 {
		select {
		case data := <-batches:
			var rows []map[string]any
			if strings.Contains(string(data), "private-marker") || json.Unmarshal(data, &rows) != nil {
				t.Fatal("unsafe shim batch")
			}
			for _, row := range rows {
				if row["name"] != "shim.session.start" && row["name"] != "shim.session.send" {
					continue
				}
				id, _ := row["parent_span_id"].(string)
				if parents[id] != row["trace_id"] {
					t.Fatal("wrong parent", row)
				}
				delete(parents, id)
			}
		case <-timeout:
			t.Fatal("missing shim spans", parents)
		}
	}
}
