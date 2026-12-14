package plugins

import (
	"context"
	"net"
	"time"
)

// StoreSourcePin binds the open stream and its control calls to one Stores
// activation. Use Context for the requests, DialContext for their transport,
// and check Alive again before accepting a reply. Release ends the pin.
type StoreSourcePin interface {
	Context() context.Context
	DialContext(context.Context, string, string) (net.Conn, error)
	Alive() bool
	Release()
}

type storeSourcePin struct {
	host   *Host
	calls  *moduleCalls
	parent context.Context
	exit   <-chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
}

// PinStoreSource admits only supervised Stores. The supervisor outlives
// parent cancellation to drain tools, but sources must stop immediately.
func (h *Host) PinStoreSource(ctx context.Context) (StoreSourcePin, bool) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	provider := h.supervised["stores"]
	if provider == nil || provider.calls == nil {
		return nil, false
	}
	h.mu.Lock()
	p := &storeSourcePin{host: h, calls: provider.calls, parent: h.rootCtx, exit: provider.exit}
	h.mu.Unlock()
	p.ctx, p.cancel = context.WithCancel(ctx)
	if !p.aliveLocked() {
		p.cancel()
		return nil, false
	}
	p.calls.sources.Go(func() {
		defer p.cancel()
		select {
		case <-p.ctx.Done():
		case <-p.calls.ctx.Done():
		case <-p.calls.life:
		case <-p.parent.Done():
		case <-p.exit:
		}
	})
	return p, true
}

func (p *storeSourcePin) Context() context.Context { return p.ctx }
func (p *storeSourcePin) Release()                 { p.cancel() }

func (p *storeSourcePin) Alive() bool {
	p.host.moduleMu.Lock()
	defer p.host.moduleMu.Unlock()
	return p.aliveLocked()
}

// Check the lifetimes synchronously even if the watcher has not run yet.
func (p *storeSourcePin) aliveLocked() bool {
	select {
	case <-p.exit:
		return false
	default:
	}
	return p.ctx.Err() == nil && p.parent.Err() == nil && p.calls.ctx.Err() == nil &&
		p.host.currentCallsLocked("stores") == p.calls
}

// DialContext matches http.Transport. The URL cannot select a destination.
func (p *storeSourcePin) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	d := net.Dialer{Timeout: 4 * time.Second}
	return p.dial(ctx, d.DialContext)
}

func (p *storeSourcePin) dial(ctx context.Context, connect func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	p.host.moduleMu.Lock()
	if !p.aliveLocked() {
		p.host.moduleMu.Unlock()
		return nil, ErrNotRunning
	}
	p.calls.sources.Add(1)
	p.host.moduleMu.Unlock()
	defer p.calls.sources.Done()

	// HTTP may detach its dial from request cancellation. Reserve the path
	// only through connect. A connected socket cannot follow a later bind.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	conn, err := connect(ctx, "unix", p.host.SocketPath("stores"))
	if err != nil {
		return nil, err
	}
	if !p.Alive() || ctx.Err() != nil {
		conn.Close()
		return nil, ErrNotRunning
	}
	return conn, nil
}
