package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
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
	if peer == nil || len(s.watches[in.Method]) == 0 || in.ID == "" || len(in.ID) > 128 {
		return false, &rpckit.Error{Code: -32602, Message: "watch requires a WebSocket, id and watchable method"}
	}
	live, release, err := reserve(ctx, in.ID)
	if err != nil {
		return false, err
	}
	sub := s.subscribe(in.Method)
	if in.Params == nil {
		in.Params = json.RawMessage("{}")
	}
	var first json.RawMessage
	initial, end := context.WithCancel(ctx)
	unlink := context.AfterFunc(live, end)
	err = s.reg.Call(initial, in.Method, in.Params, &first)
	unlink()
	end()
	if err == nil {
		err = peer.Notify(live, "daemon.changed", change{in.ID, first})
	}
	if err != nil {
		sub.stop()
		release()
		return false, err
	}
	go s.refresh(live, peer, in, sub, first)
	return true, nil
}

type subscription struct {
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

func (s *Server) refresh(ctx context.Context, peer *rpckit.Peer, in watchRequest, sub subscription, previous json.RawMessage) {
	defer func() { sub.stop() }()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-sub.operations:
		case e, ok := <-sub.events:
			if ok && !matches(e, s.watches[in.Method]) {
				continue
			}
		}
		// Coalesce a burst. A closed queue means events were lost.
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
		if drainClosed(sub.events) {
			sub.stop()
			sub = s.subscribe(in.Method)
		}
		var next json.RawMessage
		err := s.reg.Call(ctx, in.Method, in.Params, &next)
		if err == nil && !bytes.Equal(previous, next) {
			err = peer.Notify(ctx, "daemon.changed", change{in.ID, next})
		}
		if err != nil {
			if ctx.Err() == nil {
				peer.Close()
			}
			return
		}
		previous = next
	}
}

func matches(e core.Event, prefixes []string) bool {
	for _, p := range prefixes {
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

func reserve(ctx context.Context, id string) (context.Context, func(), error) {
	ss := ctx.Value(sessionKey{}).(*session)
	ss.mu.Lock()
	if ss.active[id] != nil || len(ss.active) >= 16 {
		ss.mu.Unlock()
		return nil, nil, &rpckit.Error{Code: -32602, Message: "duplicate id or watch limit reached"}
	}
	live, cancel := context.WithCancel(ss.ctx)
	ss.active[id] = cancel
	ss.mu.Unlock()
	return live, func() {
		ss.mu.Lock()
		if live.Err() == nil {
			delete(ss.active, id)
		}
		ss.mu.Unlock()
		cancel()
	}, nil
}
