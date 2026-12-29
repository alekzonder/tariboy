package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"go.opentelemetry.io/otel/trace"
)

type sessionKey struct{}
type session struct {
	ctx    context.Context
	mu     sync.Mutex
	active map[string]context.CancelFunc
}

type watchRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}
type change struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpckit.Error   `json:"error,omitempty"`
}

func unwatch(ctx context.Context, in struct {
	ID string `json:"id"`
}) (bool, error) {
	if rpckit.PeerFromContext(ctx) == nil {
		return false, &rpckit.Error{Code: -32602, Message: "WebSocket required"}
	}
	ss := ctx.Value(sessionKey{}).(*session)
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if stop := ss.active[in.ID]; stop != nil {
		stop()
		delete(ss.active, in.ID)
		return true, nil
	}
	return false, nil
}

func (s *Server) watch(ctx context.Context, in watchRequest) (bool, error) {
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil || in.ID == "" || len(in.ID) > 128 {
		return false, &rpckit.Error{Code: -32602, Message: "watch requires a WebSocket, id and watchable method"}
	}
	live, release, err := reserve(ctx, in.ID)
	if err != nil {
		return false, err
	}
	live = rpckit.WithAPIVersion(live, rpckit.APIVersion(ctx))
	events := s.watches[in.Method]
	var done <-chan struct{}
	if len(events) == 0 && s.services != nil {
		live, events, done = s.services.WatchContext(live, in.Method)
	}
	if len(events) == 0 {
		err = &rpckit.Error{Code: -32602, Message: "method is not watchable"}
		release(err)
		return false, err
	}
	sub := s.subscribe(in.Method)
	sub.names, sub.done = events, done
	if in.Params == nil {
		in.Params = json.RawMessage("{}")
	}
	var first json.RawMessage
	initial, end := context.WithCancel(live)
	if w := streamFrom(live); w != nil {
		initial = trace.ContextWithSpanContext(initial, w.link.SpanContext)
	}
	unlink := context.AfterFunc(ctx, end)
	err = s.reg.Call(initial, in.Method, in.Params, &first)
	unlink()
	end()
	if err == nil {
		err = peer.Notify(live, "daemon.changed", change{ID: in.ID, Result: first})
	}
	if err != nil {
		sub.stop()
		release(err)
		return false, err
	}
	delivered(live, false)
	go func() {
		var err error
		defer func() { release(err) }()
		err = s.refresh(live, peer, in, sub, first)
		if err != nil && live.Err() == nil {
			failure, ok := errors.AsType[*rpckit.Error](err)
			if !ok {
				failure = &rpckit.Error{Code: -32000, Message: "watch failed"}
			}
			_ = peer.Notify(live, "daemon.changed", change{ID: in.ID, Error: failure})
		}
	}()
	return true, nil
}

type subscription struct {
	names      []string
	done       <-chan struct{}
	events     <-chan core.Event
	operations <-chan struct{}
	stop       func()
}

func (s *Server) subscribe(method string) (sub subscription) {
	if method == "daemon.operation.inspect" && s.operations != nil {
		sub.operations, sub.stop = s.operations.Subscribe()
	} else {
		sub.events, sub.stop = s.events.Subscribe()
	}
	return sub
}

func (s *Server) refresh(ctx context.Context, peer *rpckit.Peer, in watchRequest, sub subscription, previous json.RawMessage) error {
	defer func() { sub.stop() }()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case <-sub.done:
			return &rpckit.Error{Code: -32003, Message: "provider stopped"}
		case <-sub.operations:
		case e, ok := <-sub.events:
			if ok && !sub.matches(e) {
				continue
			}
		}
		// Coalesce a burst. A closed queue means events were lost.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(25 * time.Millisecond):
		}
		gap := drainClosed(sub.events)
		if gap {
			sub.stop()
			sub.events, sub.stop = s.events.Subscribe()
		}
		var next json.RawMessage
		err := s.reg.Call(ctx, in.Method, in.Params, &next)
		if err == nil && !bytes.Equal(previous, next) {
			err = peer.Notify(ctx, "daemon.changed", change{ID: in.ID, Result: next})
			if err == nil {
				delivered(ctx, gap)
			}
		}
		if err != nil {
			return err
		}
		previous = next
	}
	return nil
}

func (sub subscription) matches(e core.Event) bool {
	if sub.done != nil {
		return slices.Contains(sub.names, e.Name)
	}
	for _, p := range sub.names {
		if strings.HasPrefix(e.Name, p) {
			return true
		}
	}
	return false
}

// Drain only the current burst so a continuous writer cannot starve the read.
// Probe once more to detect a closed channel with buffered events.
func drainClosed(events <-chan core.Event) bool {
	for range len(events) + 1 {
		select {
		case _, ok := <-events:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
	return false
}

func reserve(ctx context.Context, id string) (context.Context, func(error), error) {
	ss := ctx.Value(sessionKey{}).(*session)
	ss.mu.Lock()
	if ss.active[id] != nil || len(ss.active) >= 16 {
		ss.mu.Unlock()
		return nil, nil, &rpckit.Error{Code: -32602, Message: "duplicate id or watch limit reached"}
	}
	live, cancel := context.WithCancel(ss.ctx)
	ss.active[id] = cancel
	ss.mu.Unlock()
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		live = context.WithValue(live, subscriptionKey{}, &streamTrace{tracer: span.TracerProvider().Tracer("rpc"), link: trace.Link{SpanContext: span.SpanContext()}, start: time.Now()})
	}
	return live, func(err error) {
		ss.mu.Lock()
		if live.Err() == nil {
			delete(ss.active, id)
		}
		ss.mu.Unlock()
		streamFrom(live).mark(live, "rpc.stream.finish", err)
		cancel()
	}, nil
}
