package modkit

import (
	"context"
	"fmt"
	"time"
)

const (
	// waitCoreBound is how long WaitForCore waits for an unreachable core.
	waitCoreBound = 60 * time.Second
	// waitCoreMinBackoff and waitCoreMaxBackoff bound the delay between two
	// calls; it doubles after each unreachable answer.
	waitCoreMinBackoff = 50 * time.Millisecond
	waitCoreMaxBackoff = time.Second
)

// WaitForCore runs call until the core can be reached: while call fails with
// an unreachable-core error (IsUnreachable), it is repeated after a short,
// doubling delay, for at most 60 s. A daemon starts its modules before its
// socket listens, so the first calls of a module's start may find no socket.
// Any other result, an answer of the core with an error status included, is
// returned at once. After the bound the last unreachable error is returned;
// when ctx ends the wait ends with ctx's error. call must be safe to repeat.
func WaitForCore(ctx context.Context, call func(ctx context.Context) error) error {
	return waitForCore(ctx, call, waitCoreBound, waitCoreMinBackoff, waitCoreMaxBackoff)
}

func waitForCore(ctx context.Context, call func(ctx context.Context) error, bound, minBackoff, maxBackoff time.Duration) error {
	deadline := time.Now().Add(bound)
	backoff := minBackoff
	for {
		err := call(ctx)
		if err == nil || !IsUnreachable(err) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rest := time.Until(deadline)
		if rest <= 0 {
			return fmt.Errorf("core not reachable within %s: %w", bound, err)
		}
		sleep(ctx, min(backoff, rest))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		backoff = min(backoff*2, maxBackoff)
	}
}
