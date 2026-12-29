package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"slices"
	"sync"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const threadWatch = "core.thread.watch"

var ErrGap = errors.New("thread cursor changed or events missing, refresh thread state")

type cursor struct {
	ID    string `json:"id"`
	RunID string `json:"run_id,omitempty"`
	After uint64 `json:"after,omitempty"`
}

type watch struct {
	stream *streamState
	cursor
	method, version string
	params          json.RawMessage
	latest          json.RawMessage
	listeners       map[*listener]bool
}

type listener struct {
	mu      sync.Mutex
	receive func(json.RawMessage, func() bool) error
	fail    func(error)
}

func (l *listener) report(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail(err)
}

func (l *listener) deliver(raw json.RawMessage, commit func() bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.receive(raw, commit); err != nil {
		l.fail(err)
	}
}

func (s *account) fail(w *watch, err error) {
	s.mu.Lock()
	listeners := slices.Collect(maps.Keys(w.listeners))
	s.mu.Unlock()
	for _, l := range listeners {
		l.report(err)
	}
}

// Watch installs routing before the subscribe call because the first snapshot
// can precede its acknowledgment. The context owns the entire subscription.
func Watch[T any](ctx context.Context, caller Caller, method string, params any, onData func(T), onError func(error)) (func() error, error) {
	c, ok := caller.(*Connection)
	if !ok || c == nil {
		return nil, ErrIncompatible
	}
	s, err := c.current()
	if err != nil {
		return nil, err
	}
	if onData == nil || onError == nil {
		return nil, errors.New("watch callbacks required")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if params == nil {
		raw = json.RawMessage("{}")
	}
	var named map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&named) != nil || named == nil {
		return nil, errors.New("named parameters required")
	}
	raw, err = json.Marshal(named)
	if err != nil {
		return nil, err
	}
	w := &watch{method: method, version: rpckit.APIVersion(ctx), params: raw}
	if method == threadWatch {
		if json.Unmarshal(raw, &w.cursor) != nil || w.ID == "" || len(w.ID) > 128 {
			return nil, errors.New("invalid thread cursor")
		}
	} else {
		w.ID = rand.Text()
	}
	l := &listener{fail: onError, receive: func(data json.RawMessage, commit func() bool) error {
		var value T
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		if commit == nil || commit() {
			onData(value)
		}
		return nil
	}}
	w, err = s.start(ctx, w, l)
	if err != nil {
		return nil, err
	}
	stop := sync.OnceValue(func() error {
		if c.active.Load() == s {
			return s.stop(w, l)
		}
		return nil
	})
	cancel := context.AfterFunc(ctx, func() {
		if err := stop(); err != nil {
			l.report(err)
		}
	})
	return func() error { cancel(); return stop() }, nil
}

func (s *account) start(ctx context.Context, w *watch, l *listener) (*watch, error) {
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if w.method != threadWatch && w.stream == nil {
		for _, existing := range s.watches {
			if existing.stream == nil && existing.method == w.method && existing.version == w.version && bytes.Equal(existing.params, w.params) {
				existing.listeners[l] = true
				latest := existing.latest
				l.mu.Lock()
				s.mu.Unlock()
				s.unlock()
				defer l.mu.Unlock()
				if latest != nil {
					if err := l.receive(latest, nil); err != nil {
						l.fail(err)
					}
				}
				return existing, nil
			}
		}
	}
	defer s.unlock()
	if len(s.watches) >= 16 || s.watches[w.ID] != nil {
		s.mu.Unlock()
		return nil, rpckit.ErrBusy
	}
	w.listeners = map[*listener]bool{l: true}
	s.watches[w.ID] = w
	s.mu.Unlock()
	if err := s.activate(ctx, w); err != nil {
		s.mu.Lock()
		delete(s.watches, w.ID)
		s.mu.Unlock()
		return nil, err
	}
	return w, nil
}

func (s *account) activate(ctx context.Context, w *watch) (err error) {
	ctx = rpckit.WithAPIVersion(ctx, w.version)
	if err := s.check(ctx, w.method, "ws", w.method != threadWatch && w.stream == nil); err != nil {
		return err
	}
	var params any
	method := "daemon.watch"
	if w.stream != nil {
		method = "daemon.stream"
		if err := s.check(rpckit.WithAPIVersion(ctx, "1.5.0"), method, "ws", false); err != nil {
			return err
		}
		var err error
		params, err = s.streamParams(w)
		if err != nil || params == nil {
			return err
		}
	} else if w.method == threadWatch {
		method = threadWatch
		s.mu.Lock()
		params = w.cursor
		s.mu.Unlock()
	} else {
		if err := s.check(rpckit.WithAPIVersion(ctx, "1.0.0"), method, "ws", false); err != nil {
			return err
		}
		params = map[string]any{"id": w.ID, "method": w.method, "params": w.params}
	}
	peer, err := s.socket(ctx)
	if err != nil {
		return err
	}
	ctx, end := s.signals.Load().begin(ctx, method, s.ctx)
	defer func() { end(err) }()
	var ok bool
	if err := peer.Call(ctx, method, params, &ok); err != nil {
		if ctx.Err() != nil {
			// The server may have accepted the subscription before cancellation.
			_ = peer.Notify(s.ctx, "daemon.unwatch", map[string]string{"id": w.ID})
		}
		return err
	}
	if !ok {
		return errors.New("watch refused")
	}
	return nil
}

func (s *account) stop(w *watch, l *listener) error {
	s.mu.Lock()
	delete(w.listeners, l)
	last := s.watches[w.ID] == w && len(w.listeners) == 0
	s.mu.Unlock()
	if !last {
		return nil
	}

	// Wait outside the gate so calls that already hold a slot can finish.
	select {
	case s.c.pending <- struct{}{}:
		defer func() { <-s.c.pending }()
	case <-s.ctx.Done():
		return nil
	}
	ctx, cancel := s.deadline(context.Background())
	defer cancel()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.mu.Lock()
	if s.watches[w.ID] != w || len(w.listeners) > 0 {
		s.mu.Unlock()
		return nil
	}
	delete(s.watches, w.ID)
	s.mu.Unlock()
	p := s.peer.Load()
	if p == nil || s.ctx.Err() != nil {
		return nil
	}
	select {
	case <-p.Done():
		return nil
	default:
	}
	return p.Call(ctx, "daemon.unwatch", map[string]string{"id": w.ID}, nil)
}

// Reconnect replaces the RPC socket and reloads discovery before restoring
// active reads. Calls whose replies were lost are never retried.
func (c *Connection) Reconnect(ctx context.Context) error {
	s, err := c.current()
	if err != nil {
		return err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	peer, watches, err := s.reopen(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, w := range watches {
		if err := s.restore(ctx, peer, w); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (s *account) reopen(ctx context.Context) (*rpckit.Peer, []*watch, error) {
	if err := s.lock(ctx); err != nil {
		return nil, nil, err
	}
	defer s.unlock()
	if p := s.peer.Swap(nil); p != nil {
		p.Close()
	}
	s.mu.Lock()
	for _, w := range s.watches {
		w.latest = nil
	}
	s.mu.Unlock()
	s.catalog.Store(nil)
	if err := s.discover(ctx); err != nil {
		return nil, nil, err
	}
	peer, err := s.socket(ctx)
	return peer, s.subscriptions(), err
}

func (s *account) restore(ctx context.Context, peer *rpckit.Peer, w *watch) error {
	// A gap handler may need the gate for a history RPC before it can commit.
	if w.stream != nil {
		s.mu.Lock()
		pending := w.stream.processing
		s.mu.Unlock()
		if pending != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-pending:
			}
		}
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.mu.Lock()
	active := s.peer.Load() == peer && s.watches[w.ID] == w && len(w.listeners) > 0
	s.mu.Unlock()
	if !active {
		return nil
	}
	if err := s.activate(ctx, w); err != nil {
		s.mu.Lock()
		delete(s.watches, w.ID)
		s.mu.Unlock()
		go s.fail(w, err)
		return err
	}
	return nil
}

func (s *account) socket(ctx context.Context) (*rpckit.Peer, error) {
	if p := s.peer.Load(); p != nil {
		return p, nil
	}
	// Dial uses one context for both the upgrade and peer lifetime.
	live, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(ctx, cancel)
	p, err := rpckit.Dial(live, s.rpc.URL, s.rpc.Client, s.rpc.Header, nil)
	stop()
	if err != nil {
		cancel()
		return nil, s.checkError(err)
	}
	changes, _, err := p.Subscribe("daemon.changed")
	if err != nil {
		cancel()
		return nil, err
	}
	threads, _, err := p.Subscribe("core.thread.events")
	if err != nil {
		cancel()
		return nil, err
	}
	streams, _, err := p.Subscribe("daemon.streamed")
	if err != nil {
		cancel()
		return nil, err
	}
	s.peer.Store(p)
	go func() {
		defer cancel()
		for {
			select {
			case <-p.Done():
				s.disconnected(p)
				return
			case raw := <-changes:
				s.receive(p, raw, false)
			case raw := <-streams:
				s.receiveStream(p, raw)
			case raw := <-threads:
				s.receive(p, raw, true)
			}
		}
	}()
	return p, nil
}

func (s *account) subscriptions() []*watch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Values(s.watches))
}

func (s *account) disconnected(p *rpckit.Peer) {
	// New subscribers can dial a fresh socket once all listeners know about the break.
	defer s.peer.CompareAndSwap(p, nil)
	if s.peer.Load() != p || s.ctx.Err() != nil {
		return
	}
	s.catalog.Store(nil)
	for _, w := range s.subscriptions() {
		if s.peer.Load() != p || s.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		active := s.peer.Load() == p && s.watches[w.ID] == w && len(w.listeners) > 0
		if active {
			w.latest = nil
		}
		s.mu.Unlock()
		if !active {
			continue
		}
		if w.stream == nil {
			s.fail(w, net.ErrClosed)
		} else if w.stream.disconnected != nil {
			w.stream.disconnected(net.ErrClosed)
		}
	}
}

type watchMessage struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpckit.Error   `json:"error"`
	RunID  *string         `json:"run_id"`
	Seq    *uint64         `json:"seq"`
	Gap    *bool           `json:"gap"`
	Events json.RawMessage `json:"events"`
}

func (s *account) receive(p *rpckit.Peer, raw json.RawMessage, thread bool) {
	var msg watchMessage
	if json.Unmarshal(raw, &msg) != nil || msg.ID == "" {
		p.Close()
		return
	}
	s.mu.Lock()
	w := s.watches[msg.ID]
	if w == nil || w.stream != nil || thread != (w.method == threadWatch) || s.peer.Load() != p || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if !thread {
		if msg.Error != nil || msg.Result == nil {
			delete(s.watches, msg.ID)
			s.mu.Unlock()
			if msg.Error != nil {
				s.fail(w, msg.Error)
			} else {
				s.fail(w, errors.New("missing watch result"))
			}
			return
		}
		w.latest = msg.Result
	}
	listeners := slices.Collect(maps.Keys(w.listeners))
	s.mu.Unlock()
	for _, l := range listeners {
		if thread {
			s.deliverThread(p, w, l, msg, raw)
		} else {
			l.deliver(msg.Result, nil)
		}
	}
}

// A thread watch has one listener. Commit only after typed decoding, before
// callbacks that may immediately reconnect.
func (s *account) deliverThread(p *rpckit.Peer, w *watch, l *listener, msg watchMessage, raw json.RawMessage) {
	var events []json.RawMessage
	if msg.RunID == nil || msg.Seq == nil || msg.Gap == nil || json.Unmarshal(msg.Events, &events) != nil {
		l.report(errors.New("invalid thread batch"))
		p.Close()
		return
	}
	l.deliver(raw, func() bool {
		s.mu.Lock()
		if s.peer.Load() != p || s.watches[msg.ID] != w || s.ctx.Err() != nil || !w.listeners[l] {
			s.mu.Unlock()
			return false
		}
		seq := *msg.Seq
		gap := *msg.Gap || (w.RunID != "" && w.RunID != *msg.RunID) || seq < w.After || seq-w.After != uint64(len(events))
		w.RunID, w.After = *msg.RunID, seq
		s.mu.Unlock()
		if gap {
			l.fail(ErrGap)
		}
		return true
	})
}
