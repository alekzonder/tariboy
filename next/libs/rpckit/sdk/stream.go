package sdk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

var ErrStreamCallbacks = errors.New("stream callbacks required")

type StreamEnd struct {
	Reason string
	Error  error
}

type streamState struct {
	processing chan struct{}
	cursor     rpckit.Cursor
	end        func(StreamEnd)
	deliver    func(json.RawMessage, rpckit.Cursor, bool) (rpckit.Cursor, bool, error)
	live       bool
	first      bool
}

// Stream uses the connection's shared subscription table. A transport break
// preserves the last applied position until an explicit Reconnect.
func Stream[E any](ctx context.Context, caller Caller, method string, params any, position rpckit.Cursor, onBatch func(rpckit.Batch[E]), onEnd func(StreamEnd)) (func() error, error) {
	c, ok := caller.(*Connection)
	if !ok || c == nil {
		return nil, ErrIncompatible
	}
	s, err := c.current()
	if err != nil {
		return nil, err
	}
	if onBatch == nil || onEnd == nil {
		return nil, ErrStreamCallbacks
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, errors.New("named parameters required")
	}
	var ended atomic.Bool
	done := make(chan struct{})
	stream := &streamState{cursor: position}
	stream.end = func(e StreamEnd) {
		if ended.CompareAndSwap(false, true) {
			close(done)
			s.mu.Lock()
			processing := stream.processing
			s.mu.Unlock()
			if processing != nil {
				go func() { <-processing; onEnd(e) }()
			} else {
				onEnd(e)
			}
		}
	}
	stream.deliver = func(data json.RawMessage, previous rpckit.Cursor, head bool) (rpckit.Cursor, bool, error) {
		var b rpckit.Batch[E]
		if err := json.Unmarshal(data, &b); err != nil {
			return previous, false, err
		}
		if !head && (previous.Generation != "" && previous.Generation != b.Generation || b.Seq < previous.After || b.Seq-previous.After != uint64(len(b.Events))) {
			b.Gap = true
		}
		onBatch(b)
		return rpckit.Cursor{Generation: b.Generation, After: b.Seq}, b.Complete, nil
	}
	w := &watch{cursor: cursor{ID: rand.Text()}, method: method, version: rpckit.APIVersion(ctx), params: raw, stream: stream}
	l := &listener{fail: func(err error) { stream.end(StreamEnd{Reason: "error", Error: err}) }}
	if _, err = s.start(ctx, w, l); err != nil {
		return nil, err
	}
	stop := func() error {
		if ended.Load() {
			return nil
		}
		// A handler may stop itself while Reconnect owns the connection gate.
		s.mu.Lock()
		if stream.processing != nil {
			delete(w.listeners, l)
			s.mu.Unlock()
			go func() { stream.end(StreamEnd{Reason: "unsubscribe", Error: s.stop(w, l)}) }()
			return nil
		}
		s.mu.Unlock()
		err := s.stop(w, l)
		stream.end(StreamEnd{Reason: "unsubscribe", Error: err})
		return err
	}
	go func() {
		select {
		case <-done:
		case <-ctx.Done():
			_ = stop()
		case <-s.ctx.Done():
			stream.end(StreamEnd{Reason: "unsubscribe"})
		}
	}()
	return stop, nil
}

func (s *account) streamParams(ctx context.Context, w *watch) (any, error) {
	s.mu.Lock()
	pending := w.stream.processing
	s.mu.Unlock()
	if pending != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending:
		}
	}
	doc := s.catalog.Load()
	if doc != nil {
		for _, entry := range doc.Methods {
			if entry.Name != w.method || entry.Stream == nil || !rpckit.ValidStreamMode(entry.Stream.Mode) {
				continue
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.watches[w.ID] != w || len(w.listeners) == 0 {
				return nil, nil
			}
			w.stream.live = entry.Stream.Mode == "live"
			w.stream.first = true
			if w.stream.live {
				w.stream.cursor = rpckit.Cursor{}
			}
			return struct {
				ID     string          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				rpckit.Cursor
			}{w.ID, w.method, w.params, w.stream.cursor}, nil
		}
	}
	return nil, ErrIncompatible
}

func (s *account) receiveStream(p *rpckit.Peer, raw json.RawMessage) {
	var msg struct {
		ID string `json:"subscription_id"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ID == "" {
		return
	}
	s.mu.Lock()
	w := s.watches[msg.ID]
	if w == nil || w.stream == nil || s.peer.Load() != p || s.ctx.Err() != nil || len(w.listeners) == 0 {
		s.mu.Unlock()
		return
	}
	st := w.stream
	st.processing = make(chan struct{})
	previous, head := st.cursor, st.live && st.first
	s.mu.Unlock()
	var fields struct {
		Error      *rpckit.Error   `json:"error"`
		Generation *string         `json:"generation"`
		Seq        *uint64         `json:"seq"`
		Gap        *bool           `json:"gap"`
		Events     json.RawMessage `json:"events"`
	}
	var complete bool
	var next rpckit.Cursor
	err := json.Unmarshal(raw, &fields)
	if err == nil {
		switch {
		case fields.Error != nil:
			err = fields.Error
		case fields.Generation == nil || fields.Seq == nil || fields.Gap == nil || fields.Events == nil:
			err = errors.New("invalid stream batch")
		default:
			next, complete, err = st.deliver(raw, previous, head)
		}
	}
	s.mu.Lock()
	// Even if the peer changed, the application has processed this batch.
	close(st.processing)
	st.processing = nil
	if s.watches[msg.ID] != w || len(w.listeners) == 0 || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if err == nil {
		st.cursor, st.first = next, false
	}
	if complete || err != nil {
		delete(s.watches, msg.ID)
	}
	s.mu.Unlock()
	if err != nil {
		if fields.Error == nil {
			_ = p.Notify(s.ctx, "daemon.unwatch", map[string]string{"id": msg.ID})
		}
		st.end(StreamEnd{Reason: "error", Error: err})
	} else if complete {
		st.end(StreamEnd{Reason: "complete"})
	}
}
