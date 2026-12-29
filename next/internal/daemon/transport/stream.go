package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/next/core"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type streamRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	rpckit.Cursor
}

type streamMessage struct {
	rpckit.Batch[json.RawMessage]
	Error *rpckit.Error `json:"error,omitempty"`
}

func (s *Server) subscribeStream(ctx context.Context, in streamRequest) (bool, error) {
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil || in.ID == "" || len(in.ID) > 128 || len(in.Params) == 0 || in.Params[0] != '{' {
		return false, &rpckit.Error{Code: -32602, Message: "stream requires WebSocket, id and named parameters"}
	}
	if in.Method == "core.thread.watch" {
		var params core.ThreadCursor
		dec := json.NewDecoder(bytes.NewReader(in.Params))
		dec.DisallowUnknownFields()
		if dec.Decode(&params) != nil {
			return false, &rpckit.Error{Code: -32602, Message: "invalid thread parameters"}
		}
		if in.Cursor != (rpckit.Cursor{}) {
			params.RunID, params.After = in.Generation, in.After
		}
		return s.watchThread(ctx, in.ID, params, false)
	}
	var source rpckit.Source[json.RawMessage]
	var mode string
	if s.services != nil {
		mode, source = s.services.StreamSource(in.Method, in.Params)
	}
	if source == nil {
		return false, &rpckit.Error{Code: -32602, Message: "stream unavailable"}
	}
	live, release, err := reserve(ctx, in.ID)
	if err != nil {
		return false, err
	}
	live = rpckit.WithAPIVersion(live, rpckit.APIVersion(ctx))
	if mode == "live" {
		// Establish the live head before ACK so no post-ACK event is discarded.
		head, err := source(ctx, rpckit.Cursor{})
		if err != nil {
			release(err)
			return false, publicStreamError(err)
		}
		head.Events, head.Gap = nil, false
		if err = peer.Notify(live, "daemon.streamed", rpckit.Batch[json.RawMessage]{SubscriptionID: in.ID, Page: head}); err == nil {
			delivered(live, false)
		}
		if err != nil || head.Complete {
			release(err)
			return err == nil, err
		}
		in.Cursor = rpckit.Cursor{Generation: head.Generation, After: head.Seq}
	}
	go func() {
		var err error
		defer func() { release(err) }()
		err = sendStream(live, peer, in, mode != "live", source)
		if err != nil && live.Err() == nil {
			streamError(live, peer, in.ID, err)
		}
	}()
	return true, nil
}

func publicStreamError(err error) *rpckit.Error {
	if failure, ok := errors.AsType[*rpckit.Error](err); ok {
		return failure
	}
	return &rpckit.Error{Code: -32000, Message: "stream failed"}
}

func streamError(ctx context.Context, peer *rpckit.Peer, id string, err error) {
	_ = peer.Notify(ctx, "daemon.streamed", streamMessage{Batch: rpckit.Batch[json.RawMessage]{SubscriptionID: id}, Error: publicStreamError(err)})
}

func sendStream(ctx context.Context, peer *rpckit.Peer, in streamRequest, first bool, source rpckit.Source[json.RawMessage]) error {
	for ctx.Err() == nil {
		page, err := source(ctx, in.Cursor)
		if err != nil {
			return err
		}
		changed := page.Generation != in.Generation || page.Seq != in.After
		if first || changed || page.Gap || page.Complete {
			msg := streamMessage{Batch: rpckit.Batch[json.RawMessage]{SubscriptionID: in.ID, Page: page}}
			if err := peer.Notify(ctx, "daemon.streamed", msg); err != nil {
				return err
			}
			delivered(ctx, page.Gap)
			if page.Complete {
				return nil
			}
			first = false
			in.Cursor = rpckit.Cursor{Generation: page.Generation, After: page.Seq}
		}
		// Throttle providers that return immediately without progress.
		if !changed {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return ctx.Err()
}
