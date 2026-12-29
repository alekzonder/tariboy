package core_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func tracedAgent(t *testing.T, o *core.Options) (*core.Runtime, *tracetest.SpanRecorder) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	t.Cleanup(func() { provider.Shutdown(context.Background()) })
	o.TracerProvider = provider
	r := runtimeForIteration(t, *o)
	if _, err := r.Images.Build(project(t, "private-marker"), "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(t.Context(), core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	return r, rec
}

func agentSpans(t *testing.T, rec *tracetest.SpanRecorder, names ...string) map[string]sdktrace.ReadOnlySpan {
	t.Helper()
	spans := make(map[string]sdktrace.ReadOnlySpan)
	for _, s := range rec.Ended() {
		if strings.Contains(fmt.Sprint(s.Name(), s.Attributes(), s.Status(), s.Events()), "private-marker") {
			t.Fatal("private data in", s.Name())
		}
		if slices.Contains(names, s.Name()) {
			if spans[s.Name()] != nil {
				t.Fatal("unexpected repeat", s.Name())
			}
			spans[s.Name()] = s
		}
	}
	for _, name := range names {
		if spans[name] == nil {
			t.Fatalf("missing %s", name)
		}
	}
	return spans
}

func TestAgentTelemetry(t *testing.T) {
	ctx := t.Context()
	o := iterationOptions(t, "exec sleep 12")
	r, rec := tracedAgent(t, &o)
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	it, err := r.Iterations.StartWithPrompt(ctx, "bob", "private-marker")
	if err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool { st, e := r.Iterations.Status(ctx, it.ID); return e == nil && st.PID > 0 })
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeForIteration(t, o)
	if err = r.Iterations.Cancel(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		current, e := r.Iterations.Get(ctx, it.ID)
		return e == nil && current.Status == "canceled"
	})
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Remove(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	spans := agentSpans(t, rec, "core.agent.create", "core.agent.start", "core.agent.stop", "core.agent.remove", "core.iteration.start", "core.iteration.reserve", "core.iteration.prepare", "core.iteration.launch", "core.iteration.cancel", "core.iteration.recover", "core.iteration.finish")
	if !slices.Contains(spans["core.iteration.start"].Attributes(), attribute.String("iteration_id", it.ID)) || !slices.Contains(spans["core.iteration.recover"].Attributes(), attribute.String("iteration_id", it.ID)) {
		t.Fatal("missing iteration ID on start or recovery")
	}
	var instance attribute.KeyValue
	for _, a := range spans["core.iteration.reserve"].Attributes() {
		if a.Key == "agent_instance_id" {
			instance = a
		}
	}
	for _, op := range []string{"create", "start", "stop", "remove"} {
		if !slices.Contains(spans["core.agent."+op].Attributes(), instance) {
			t.Errorf("missing instance on %s", op)
		}
	}
	start := spans["core.iteration.start"].SpanContext()
	for _, stage := range []string{"reserve", "prepare", "launch"} {
		s := spans["core.iteration."+stage]
		if s.Parent().SpanID() != start.SpanID() || !slices.Contains(s.Attributes(), attribute.String("iteration_id", it.ID)) {
			t.Fatal(stage, s.Attributes(), s.Parent())
		}
	}
	finish := spans["core.iteration.finish"]
	if finish.SpanContext().TraceID() == start.TraceID() || !slices.Contains(finish.Attributes(), attribute.String("thread_id", it.ThreadID)) || !slices.Contains(finish.Attributes(), attribute.String("iteration_status", "canceled")) {
		t.Fatal(finish.Attributes())
	}
}

func TestAgentTelemetryMailFailure(t *testing.T) {
	o := iterationOptions(t, "exit 0")
	o.Prepare = func(context.Context, core.Agent, string) (map[string]string, error) {
		return nil, errors.New("private-marker")
	}
	o.MailPolicy = mailkit.DefaultPolicy()
	o.MailPolicy.ErrorMaxAttempts = 1
	r, rec := tracedAgent(t, &o)
	ctx := t.Context()
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Mail.Send(ctx, core.Operator, mailkit.SendParams{To: []string{"agent:bob"}, Text: "private-marker"}); err != nil {
		t.Fatal(err)
	}
	awaitIteration(t, func() bool {
		items, err := r.Iterations.List(ctx, "bob")
		return err == nil && len(items) == 1 && items[0].Status == "failed"
	})
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	spans := agentSpans(t, rec, "core.iteration.schedule", "core.iteration.reserve", "core.iteration.prepare", "core.iteration.finish")
	schedule := spans["core.iteration.schedule"]
	if !slices.Contains(schedule.Attributes(), attribute.String("trigger", "mail")) || spans["core.iteration.prepare"].Status().Code != codes.Error {
		t.Fatal(schedule.Attributes(), spans["core.iteration.prepare"].Status())
	}
	if spans["core.iteration.reserve"].Parent().SpanID() != schedule.SpanContext().SpanID() {
		t.Fatal("lost scheduled reservation")
	}
}
