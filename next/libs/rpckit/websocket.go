package rpckit

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type peerKey struct{}

// PeerFromContext returns nil outside WebSocket handlers.
func PeerFromContext(ctx context.Context) *Peer {
	p, _ := ctx.Value(peerKey{}).(*Peer)
	return p
}

// Peer is a full duplex connection. Only the read loop consumes frames.
type Peer struct {
	conn               *websocket.Conn
	registry           *Registry
	ctx                context.Context
	cancel             context.CancelFunc
	next               atomic.Uint64
	send               chan []byte
	bestEffort         chan []byte
	handlingBestEffort atomic.Bool
	inbound            atomic.Int32
	mu                 sync.Mutex
	pending            map[string]chan response
	active             map[string]context.CancelFunc
	subscriptions      map[string]chan json.RawMessage
}

type acceptKey struct{}

// WithAcceptOptions lets host middleware specify allowed WebSocket origins and subprotocols.
func WithAcceptOptions(ctx context.Context, opts *websocket.AcceptOptions) context.Context {
	return context.WithValue(ctx, acceptKey{}, opts)
}

// Accept uses the request context for the connection. Wait on Done before returning.
func Accept(w http.ResponseWriter, q *http.Request, r *Registry) (*Peer, error) {
	opts, _ := q.Context().Value(acceptKey{}).(*websocket.AcceptOptions)
	conn, err := websocket.Accept(w, q, opts)
	if err != nil {
		return nil, err
	}
	return start(q.Context(), conn, r), nil
}

// Dial uses ctx for both the handshake and connection lifetime.
func Dial(ctx context.Context, url string, client *http.Client, headers http.Header, r *Registry) (*Peer, error) {
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers})
	if err != nil {
		return nil, err
	}
	return start(ctx, conn, r), nil
}

func start(ctx context.Context, conn *websocket.Conn, r *Registry) *Peer {
	conn.SetReadLimit(MaxMessageSize)
	p := &Peer{
		conn:          conn,
		registry:      r,
		send:          make(chan []byte, maxConcurrent),
		pending:       make(map[string]chan response),
		active:        make(map[string]context.CancelFunc),
		subscriptions: make(map[string]chan json.RawMessage),
	}
	if method, _ := ctx.Value(bestEffortKey{}).(string); method != "" {
		p.bestEffort = make(chan []byte, 1)
	}
	p.ctx, p.cancel = context.WithCancel(context.WithValue(ctx, peerKey{}, p))
	go p.read()
	go p.write()
	return p
}

func (p *Peer) Done() <-chan struct{} { return p.ctx.Done() }

func (p *Peer) Close() error {
	p.cancel()
	return p.conn.CloseNow()
}

func (p *Peer) enqueue(v any) error {
	if p.ctx.Err() != nil {
		return net.ErrClosed
	}
	b, err := encode(v)
	if err != nil {
		return err
	}
	select {
	case p.send <- b:
		return nil
	default:
		p.cancel()
		return ErrBusy
	}
}

func (p *Peer) write() {
	defer p.Close()
	for {
		var b []byte
		select {
		case b = <-p.send:
		case b = <-p.bestEffort:
			if len(p.send) > 0 {
				continue
			}
		case <-p.Done():
			return
		}
		if !Authorized(p.ctx) {
			return
		}
		ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		err := p.conn.Write(ctx, websocket.MessageText, b)
		cancel()
		if err != nil {
			return
		}
	}
}

func (p *Peer) Notify(ctx context.Context, method string, params any) error {
	q, err := newRequest(ctx, method, params, nil)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	q.Traceparent = outgoingParent(ctx)
	return p.enqueue(q)
}

func (p *Peer) Call(ctx context.Context, method string, params, result any) error {
	key := id(p.next.Add(1))
	q, err := newRequest(ctx, method, params, key)
	if err != nil {
		return err
	}
	ctx, cancel := callContext(ctx, method)
	defer cancel()
	ch := make(chan response, 1)
	p.mu.Lock()
	if len(p.pending) >= maxConcurrent {
		p.mu.Unlock()
		return ErrBusy
	}
	p.pending[string(key)] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, string(key)); p.mu.Unlock() }()
	if err = ctx.Err(); err != nil {
		return err
	}
	q.Traceparent = outgoingParent(ctx)
	if err = p.enqueue(q); err != nil {
		return err
	}
	select {
	case res := <-ch:
		return res.decode(result)
	case <-ctx.Done():
		_ = p.Notify(p.ctx, "rpc.cancel", map[string]json.RawMessage{"id": key})
		// An operation may already have published before it received cancellation.
		if ctx.Value(longCallKey{}) == method {
			select {
			case res := <-ch:
				return res.decode(result)
			case <-p.Done():
				return net.ErrClosed
			}
		}
		return ctx.Err()
	case <-p.Done():
		return net.ErrClosed
	}
}

// Subscribe diverts incoming notifications for method to one ordered queue.
// Also select on Done. Unsubscribe stops delivery without closing the channel.
func (p *Peer) Subscribe(method string) (<-chan json.RawMessage, func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return nil, nil, net.ErrClosed
	}
	if len(p.subscriptions) >= maxConcurrent {
		return nil, nil, ErrBusy
	}
	if p.subscriptions[method] != nil {
		return nil, nil, errors.New("already subscribed")
	}
	ch := make(chan json.RawMessage, 8)
	p.subscriptions[method] = ch
	stop := sync.OnceFunc(func() { p.mu.Lock(); delete(p.subscriptions, method); p.mu.Unlock() })
	return ch, stop, nil
}

func (p *Peer) notification(q request) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if q.Method == "rpc.cancel" {
		var params struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(q.Params, &params) == nil {
			if cancel := p.active[string(params.ID)]; cancel != nil {
				cancel()
			}
		}
		return true
	}
	if method, _ := p.ctx.Value(bestEffortKey{}).(string); method != "" && q.Method == method {
		if p.handlingBestEffort.CompareAndSwap(false, true) {
			go func() {
				defer p.handlingBestEffort.Store(false)
				p.registry.dispatch(p.ctx, q)
			}()
		}
		return true
	}
	if ch := p.subscriptions[q.Method]; ch != nil {
		select {
		case ch <- q.Params:
		default:
			p.cancel()
		}
		return true
	}
	return false
}

func (p *Peer) receive(f fields) {
	res, err := parseResponse(f)
	if err != nil {
		p.cancel()
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ch := p.pending[string(res.ID)]; ch != nil {
		ch <- res
		delete(p.pending, string(res.ID))
	}
}

func (p *Peer) read() {
	defer p.Close()
	for {
		kind, b, err := p.conn.Read(p.ctx)
		if err != nil || kind != websocket.MessageText {
			return
		}
		parts, batch, problem := split(b)
		if problem != nil {
			if p.enqueue(response{Version: "2.0", Error: problem}) != nil {
				return
			}
			continue
		}
		work := p.registry.prepare(p.ctx, p, parts)
		if len(work) == 0 {
			continue
		}
		if p.inbound.Add(int32(len(work))) > maxConcurrent {
			return
		}
		go func() {
			defer p.inbound.Add(-int32(len(work)))
			if out := replies(work, batch); out != nil && p.enqueue(out) != nil {
				p.cancel()
			}
		}()
	}
}

func (p *Peer) reserve(q request) func() response {
	ctx, cancel := context.WithCancel(p.ctx)
	key := string(q.ID)
	if q.ID != nil {
		p.mu.Lock()
		if p.active[key] != nil {
			p.mu.Unlock()
			cancel()
			p.cancel()
			return nil
		}
		p.active[key] = cancel
		p.mu.Unlock()
	}
	return func() response {
		defer cancel()
		if p.ctx.Err() != nil {
			return response{}
		}

		res := p.registry.dispatch(withParent(ctx, q.Traceparent, false), q)
		if q.ID != nil {
			p.mu.Lock()
			delete(p.active, key)
			p.mu.Unlock()
		}
		return res
	}
}
