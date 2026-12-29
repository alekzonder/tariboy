package shim

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func (t SessionTarget) Drain(ctx context.Context) json.RawMessage {
	r, err := t.Call(ctx, SessionRequest{Method: telemetryMethod})
	if err != nil || len(r.Telemetry) > 64<<10 {
		return nil
	}
	return r.Telemetry
}

var sessionActions = map[string]string{
	"send": "send", "send-idle": "send", "send-request": "send",
	"history-page": "history", "history": "history",
	"steer": "steer", "respond": "respond", "cancel": "cancel",
	"fork-source": "fork", "unload": "unload", "remove": "unload",
}

func (s *sessionServer) start(ctx context.Context, c harnesskit.Config) (harnesskit.Harness, error) {
	ctx, end := s.telemetry.Begin(ctx, "shim.session.start")
	ctx, ready := s.telemetry.Begin(ctx, "shim.harness.start")
	h, err := startSession(ctx, c)
	ready(err)
	end(err)
	return h, err
}

func (s *sessionServer) dispatch(q SessionRequest, r *SessionReply) error {
	if q.Method == telemetryMethod {
		r.Telemetry = s.telemetry.Drain()
		return nil
	}
	ctx := context.Background()
	if name := sessionActions[q.Method]; s.telemetry != nil && name != "" {
		ctx, end := s.telemetry.Begin(observe.Extract(ctx, q.Traceparent), "shim.session."+name)
		err := s.execute(ctx, q, r)
		end(err)
		return err
	}
	return s.execute(ctx, q, r)
}

func (s *sessionServer) harness(ctx context.Context, action string, call func() error) error {
	if s.telemetry == nil || action == "fork" || action == "unload" || action == "" {
		return call()
	}
	ctx, end := s.telemetry.Begin(ctx, "shim.harness."+action)
	started := false
	if action == "send" && s.cancelIteration == nil {
		if st := s.h.Status(); st.RequestID == "" {
			s.turn.start(ctx, s.telemetry, st.Seq, st.Outcome)
			started = true
		}
	}
	err := call()
	if err != nil && started {
		s.turn.finish(err)
	}
	end(err)
	return err
}

// Events can arrive before Send returns. Measure the turn independently
// of the acknowledgment and exclude queued events from a previous turn.
type sessionTurn struct {
	mu          sync.Mutex
	after       uint64
	first, done func(error)
}

func (t *sessionTurn) start(ctx context.Context, b *observe.Buffer, after uint64, prior string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.close(turnError(prior))
	t.after = after
	ctx, t.done = b.Begin(ctx, "shim.harness.turn")
	_, t.first = b.Begin(ctx, "shim.harness.first")
}

func (s *sessionServer) add(e harnesskit.Event) {
	s.log.add(e)
	if s.telemetry == nil || e.Kind == "started" || e.Kind == "user" {
		return
	}
	t := &s.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done == nil || e.Seq <= t.after {
		return
	}
	switch {
	case e.Kind == "error":
		t.close(harnesskit.ErrClosed)
	case e.Kind == "done":
		t.close(turnError(e.Status))
	case t.first != nil:
		t.first(nil)
		t.first = nil
	}
}

func (t *sessionTurn) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.close(err)
}

func (t *sessionTurn) close(err error) {
	if t.first != nil {
		t.first(err)
		t.first = nil
	}
	if t.done != nil {
		t.done(err)
		t.done = nil
	}
}

func turnError(status string) error {
	switch status {
	case "completed", "end_turn":
		return nil
	case "cancelled", "interrupted":
		return context.Canceled
	default:
		return harnesskit.ErrClosed
	}
}

// A parent must never displace a valid command near the frame limit.
func (q SessionRequest) marshal(limit int) ([]byte, error) {
	data, err := json.Marshal(q)
	if q.Traceparent != "" && len(data) >= limit {
		q.Traceparent = ""
		return json.Marshal(q)
	}
	return data, err
}
