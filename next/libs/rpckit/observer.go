package rpckit

import "context"

type observerKey struct{}
type requestObserver func(context.Context, string) (context.Context, func(error))

// WithRequestObserver scopes an observer to the connection context passed to
// Dial or Accept. The registry's own request hooks still run on every call.
func WithRequestObserver(ctx context.Context, fn func(context.Context, string) (context.Context, func(error))) context.Context {
	return context.WithValue(ctx, observerKey{}, requestObserver(fn))
}

type bestEffortKey struct{}

// WithBestEffort allows one pending notification for this method outside
// the ordinary RPC slots. The authenticated receiver selects the method.
func WithBestEffort(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, bestEffortKey{}, method)
}

// TryNotify requires WithBestEffort on the sending peer. Backpressure drops the notification.
func (p *Peer) TryNotify(ctx context.Context, method string, params any) error {
	if len(p.send) > 0 {
		return ErrBusy
	}
	q, err := newRequest(ctx, method, params, nil)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	b, err := encode(q)
	if err != nil {
		return err
	}
	select {
	case <-p.Done():
		return p.ctx.Err()
	case p.bestEffort <- b:
		return nil
	default:
		return ErrBusy
	}
}
