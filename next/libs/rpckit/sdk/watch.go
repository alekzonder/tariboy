package sdk

import (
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
	cursor
	method, version string
	params          json.RawMessage
	decode          func(json.RawMessage) (func(), error)
	fail            func(error)
}

// Watch installs routing before the subscribe call because the first snapshot
// can precede its acknowledgment. The context owns the entire subscription.
func Watch[T any](ctx context.Context, c *Connection, method string, params any, onData func(T), onError func(error)) (func() error, error) {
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
	w := &watch{method: method, version: rpckit.APIVersion(ctx), params: raw, fail: onError}
	if method == threadWatch {
		if json.Unmarshal(raw, &w.cursor) != nil || w.ID == "" || len(w.ID) > 128 {
			return nil, errors.New("invalid thread cursor")
		}
	} else {
		w.ID = rand.Text()
	}
	w.decode = func(data json.RawMessage) (func(), error) {
		var value T
		if err := json.Unmarshal(data, &value); err != nil {
			return nil, err
		}
		return func() { onData(value) }, nil
	}
	if err := s.start(ctx, w); err != nil {
		return nil, err
	}
	stop := sync.OnceValue(func() error {
		if current := c.active.Load(); current != nil {
			return current.stop(w)
		}
		return nil
	})
	cancel := context.AfterFunc(ctx, func() {
		if err := stop(); err != nil {
			onError(err)
		}
	})
	return func() error { cancel(); return stop() }, nil
}

func (s *account) start(ctx context.Context, w *watch) error {
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.mu.Lock()
	if len(s.watches) >= 16 || s.watches[w.ID] != nil {
		s.mu.Unlock()
		return rpckit.ErrBusy
	}
	s.watches[w.ID] = w
	s.mu.Unlock()
	if err := s.activate(ctx, w); err != nil {
		s.mu.Lock()
		delete(s.watches, w.ID)
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *account) activate(ctx context.Context, w *watch) error {
	ctx = rpckit.WithAPIVersion(ctx, w.version)
	if err := s.check(ctx, w.method, "ws"); err != nil {
		return err
	}
	var params any
	method := "daemon.watch"
	if w.method == threadWatch {
		method = threadWatch
		s.mu.Lock()
		params = w.cursor
		s.mu.Unlock()
	} else {
		if err := s.check(ctx, method, "ws"); err != nil {
			return err
		}
		params = map[string]any{"id": w.ID, "method": w.method, "params": w.params}
	}
	peer, err := s.socket(ctx)
	if err != nil {
		return err
	}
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

func (s *account) stop(w *watch) error {
	ctx, cancel := s.deadline(context.Background())
	defer cancel()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.mu.Lock()
	if s.watches[w.ID] != w {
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
	return p.Call(rpckit.WithAPIVersion(ctx, w.version), "daemon.unwatch", map[string]string{"id": w.ID}, nil)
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
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if p := s.peer.Swap(nil); p != nil {
		p.Close()
	}
	s.catalog.Store(nil)
	if err := s.discover(ctx); err != nil {
		return err
	}
	if _, err := s.socket(ctx); err != nil {
		return err
	}
	var failed error
	for _, w := range s.subscriptions() {
		if err := s.activate(ctx, w); err != nil {
			s.mu.Lock()
			delete(s.watches, w.ID)
			s.mu.Unlock()
			failed = errors.Join(failed, err)
			go w.fail(err)
		}
	}
	return failed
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
	if s.peer.Load() != p || s.ctx.Err() != nil {
		return
	}
	s.catalog.Store(nil)
	for _, w := range s.subscriptions() {
		if s.peer.Load() != p || s.ctx.Err() != nil {
			return
		}
		w.fail(net.ErrClosed)
	}
}

func (s *account) receive(p *rpckit.Peer, raw json.RawMessage, thread bool) {
	var msg struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		RunID  *string         `json:"run_id"`
		Seq    *uint64         `json:"seq"`
		Gap    *bool           `json:"gap"`
		Events json.RawMessage `json:"events"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ID == "" {
		p.Close()
		return
	}
	s.mu.Lock()
	w := s.watches[msg.ID]
	s.mu.Unlock()
	if w == nil || thread != (w.method == threadWatch) || s.peer.Load() != p || s.ctx.Err() != nil {
		return
	}
	data := msg.Result

	var events []json.RawMessage
	if thread {
		if msg.RunID == nil || msg.Seq == nil || msg.Gap == nil || json.Unmarshal(msg.Events, &events) != nil {
			w.fail(errors.New("invalid thread batch"))
			p.Close()
			return
		}
		data = raw
	}
	deliver, err := w.decode(data)
	if err != nil {
		w.fail(err)
		p.Close()
		return
	}
	s.mu.Lock()
	if s.peer.Load() != p || s.watches[msg.ID] != w || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	gap := false
	if thread {
		seq := *msg.Seq
		gap = *msg.Gap || (w.RunID != "" && w.RunID != *msg.RunID) || seq < w.After || seq-w.After != uint64(len(events))
		// A callback may immediately reconnect, so publish the decoded cursor first.
		w.RunID, w.After = *msg.RunID, seq
	}
	s.mu.Unlock()
	if gap {
		w.fail(ErrGap)
	}
	deliver()
}
