package transport

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Older clients use the thread ID as the subscription ID.
func (s *Server) threadWatch(ctx context.Context, in core.ThreadCursor) (bool, error) {
	return s.watchThread(ctx, in.ID, in, true)
}

func (s *Server) watchThread(ctx context.Context, subscription string, in core.ThreadCursor, legacy bool) (bool, error) {
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil || in.ID == "" || len(in.ID) > 128 {
		return false, &rpckit.Error{Code: -32602, Message: "thread watch requires WebSocket and thread id"}
	}
	live, release, err := reserve(ctx, subscription)
	if err != nil {
		return false, err
	}
	batch, err := s.threads.Watch(ctx, in.ID, in.RunID, in.After)
	if legacy && errors.Is(err, sql.ErrNoRows) {
		release(err)
		return false, &rpckit.Error{Code: -32000, Message: "thread not found"}
	}
	go func() {
		defer func() { release(err) }()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		first := true
		failures := 0
		for live.Err() == nil {
			// The run is published before its socket is ready. Keep the last delivered cursor.
			if err != nil {
				failures++
				if failures >= 10 || errors.Is(err, sql.ErrNoRows) {
					break
				}
			} else {
				failures = 0
				if first || batch.Gap || batch.RunID != in.RunID || batch.Seq != in.After {
					if legacy {
						err = peer.Notify(live, "core.thread.events", threadEvents{in.ID, batch})
					} else {
						page := rpckit.Page[harnesskit.Event]{Generation: batch.RunID, Seq: batch.Seq, Gap: batch.Gap, Events: batch.Events}
						err = peer.Notify(live, "daemon.streamed", rpckit.Batch[harnesskit.Event]{SubscriptionID: subscription, Page: page})
					}
					if err != nil {
						break
					}
					delivered(live, batch.Gap)
					first = false
					in.RunID, in.After = batch.RunID, batch.Seq
				}
			}
			select {
			case <-live.Done():
				return
			case <-ticker.C:
			}
			batch, err = s.threads.Watch(live, in.ID, in.RunID, in.After)
		}
		if live.Err() == nil {
			if legacy {
				peer.Close()
			} else {
				streamError(live, peer, subscription, err)
			}
		}
	}()
	return true, nil
}
