package shim

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestSessionTelemetry(t *testing.T) {
	config := fixtureSession(t, "opencode")
	config.Owner, config.Run = "secret-owner", "secret-run"
	target := config.SessionTarget
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const launch = "00-11111111111111111111111111111111-2222222222222222-01"
	const send = "00-33333333333333333333333333333333-4444444444444444-01"
	config.Telemetry = &Telemetry{Policy: observe.Policy{Tracing: true, Logs: true, LogLevel: "DEBUG"}, Traceparent: launch}
	done := make(chan error, 1)
	go func() { done <- runSession(ctx, config) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	wait := func(kind string) SessionReply {
		t.Helper()
		for ctx.Err() == nil {
			r, err := target.Call(ctx, SessionRequest{Method: "watch"})
			if err == nil && r.State == kind {
				return r
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timeout", kind)
		return SessionReply{}
	}
	wait("ready")
	wrong := target
	wrong.Run = "other"
	if data := wrong.Drain(ctx); len(data) != 0 {
		t.Fatal("drain allowed for stale run")
	}
	if _, err := target.Call(WithPolicy(observe.Extract(ctx, send), config.Telemetry.Policy), SessionRequest{Method: "send", Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	r := wait("permission")
	if _, err := target.Call(ctx, SessionRequest{Method: "respond", Permission: r.Permissions[0].PermissionID, Choice: "deny"}); err != nil {
		t.Fatal(err)
	}
	wait("ready")
	var found string
	for ctx.Err() == nil && !strings.Contains(found, `"name":"shim.harness.turn"`) {
		found += string(target.Drain(ctx))
		time.Sleep(5 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("missing turn completion")
	}
	if strings.Contains(found, "secret") {
		t.Fatal("sensitive content")
	}
	for _, part := range []string{"shim.harness.first", "shim.session.respond", "shim.harness.send", `"name":"shim.session.start","trace_id":"` + launch[3:35], `"name":"shim.session.send","trace_id":"` + send[3:35], `"parent_span_id":"` + send[36:52]} {
		if !strings.Contains(found, part) {
			t.Fatalf("missing %s in %s", part, found)
		}
	}
	if data := target.Drain(ctx); len(data) != 0 {
		t.Fatalf("drain caused more records: %s", data)
	}
}

func TestSessionTelemetryOff(t *testing.T) {
	data, err := json.Marshal(SessionConfig{})
	if err != nil || strings.Contains(string(data), "Telemetry") {
		t.Fatalf("policy serialized: %s", data)
	}
}

func TestSessionTelemetryBusyDoesNotEndActiveTurn(t *testing.T) {
	b := observe.New("shim", observe.Policy{Tracing: true})
	s := sessionServer{telemetry: b, h: &approvalHarness{}}
	s.turn.start(t.Context(), b, 0, "")
	if err := s.harness(t.Context(), "send", func() error { return harnesskit.ErrBusy }); err != harnesskit.ErrBusy {
		t.Fatal(err)
	}
	if data := b.Drain(); strings.Contains(string(data), "shim.harness.turn") {
		t.Fatal("failed send ended previous turn")
	}
	s.add(harnesskit.Event{Kind: "done", Seq: 1})
	if data := b.Drain(); !strings.Contains(string(data), "shim.harness.turn") {
		t.Fatal("missing turn")
	}
}

func TestSessionTelemetryFailedTurn(t *testing.T) {
	b := observe.New("shim", observe.Policy{Tracing: true})
	s := sessionServer{telemetry: b}
	s.turn.start(t.Context(), b, 0, "")
	s.add(harnesskit.Event{Kind: "done", Status: "failed", Seq: 1})
	if data := b.Drain(); !strings.Contains(string(data), `"status":"ERROR"`) {
		t.Fatal("failed turn recorded as success")
	}
}

func TestSessionTelemetryOversizedDrain(t *testing.T) {
	target := fixtureSession(t, "opencode").SessionTarget
	ln, err := listenSession(target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var q SessionRequest
		if json.NewDecoder(c).Decode(&q) == nil {
			_ = json.NewEncoder(c).Encode(SessionReply{Owner: target.Owner, Run: target.Run, State: strings.Repeat("x", 66<<10), Telemetry: json.RawMessage("[{}]")})
		}
	}()
	if data := target.Drain(t.Context()); len(data) > 0 {
		t.Fatal("oversized frame accepted")
	}
}

func TestSessionTurnRefusal(t *testing.T) {
	for _, status := range []string{"refusal", "max_turn_requests", "max_tokens"} {
		b := observe.New("shim", observe.Policy{Tracing: true})
		s := sessionServer{telemetry: b}
		s.turn.start(t.Context(), b, 0, "")
		s.add(harnesskit.Event{Kind: "done", Status: status, Seq: 1})
		if !strings.Contains(string(b.Drain()), `"status":"ERROR"`) {
			t.Errorf("treated %s as success", status)
		}
	}
}

func TestSessionParentFits(t *testing.T) {
	q := SessionRequest{Method: "send", Text: "private"}
	expected, _ := json.Marshal(q)
	q.Traceparent = strings.Repeat("x", 55)
	if got, err := q.marshal(len(expected) + 1); err != nil || string(got) != string(expected) {
		t.Fatal("traceparent displaced payload")
	}
}

func TestSessionTurnBeforeQueuedFailure(t *testing.T) {
	b := observe.New("shim", observe.Policy{Tracing: true})
	var turn sessionTurn
	turn.start(t.Context(), b, 0, "")
	turn.start(t.Context(), b, 1, "failed")
	if !strings.Contains(string(b.Drain()), `"status":"ERROR"`) {
		t.Fatal("lost prior failure")
	}
}
