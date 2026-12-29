package core

import (
	"context"
	"time"

	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func (r *Runtime) shimContext(ctx context.Context) context.Context {
	policy := r.opts.ProcessPolicy
	if r.opts.Collect == nil {
		policy = observe.Policy{}
	}
	return shim.WithPolicy(ctx, policy)
}

type shimPoll struct {
	target  shim.SessionTarget
	session bool
}

// Socket reads run outside scheduler locks. A full queue skips one poll.
func (r *Runtime) collectShims(ctx context.Context, done chan struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case poll := <-r.shimPolls:
			if batch := poll.drain(ctx); len(batch) > 0 {
				_ = r.opts.Collect(batch, "shim")
			}
		}
	}
}

func (p shimPoll) drain(ctx context.Context) []byte {
	const timeout = 100 * time.Millisecond
	if p.session {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return p.target.Drain(ctx)
	}
	c := shim.Dial(p.target.Socket)
	c.IterationID, c.Timeout = p.target.Run, timeout
	return c.Drain()
}
