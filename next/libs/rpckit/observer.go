package rpckit

import "context"

type observerKey struct{}
type requestObserver func(context.Context, string) (context.Context, func(error))

// WithRequestObserver scopes an observer to the connection context passed to
// Dial or Accept. The registry's own request hooks still run on every call.
func WithRequestObserver(ctx context.Context, fn func(context.Context, string) (context.Context, func(error))) context.Context {
	return context.WithValue(ctx, observerKey{}, requestObserver(fn))
}

// TryNotify drops a best-effort notification under pressure without disconnecting the caller.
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
	return p.tryEnqueue(q)
}
