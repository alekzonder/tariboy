package moduleproto

import (
	"context"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// StreamRead is a private operator request to the same launch that declared
// the stream. Its handler is separate from the public service call.
type StreamRead[P any] struct {
	Caller Caller `json:"caller"`
	Params P      `json:"params"`
	rpckit.Cursor
}

func RegisterStream[P, E any](r *rpckit.Registry, method string, read func(context.Context, StreamRead[P]) (rpckit.Page[E], error)) error {
	return rpckit.Register(r, "stream."+method, read)
}
