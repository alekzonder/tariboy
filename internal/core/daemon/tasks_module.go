package daemon

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// observedPrepare is prepare, with before called before each call and
// observe after it when they are set (Options.beforePrepare,
// Options.onPrepare).
func observedPrepare(prepare func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error),
	before func(modproto.IterationPrepareRequest),
	observe func(modproto.IterationPrepareRequest, modproto.IterationPrepareResponse, bool, error),
) func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
	if before == nil && observe == nil {
		return prepare
	}
	return func(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
		if before != nil {
			before(req)
		}
		resp, handled, err := prepare(ctx, req)
		if observe != nil {
			observe(req, resp, handled, err)
		}
		return resp, handled, err
	}
}
