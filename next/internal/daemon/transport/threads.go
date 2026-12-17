package transport

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (s *Server) threadWatch(ctx context.Context, in core.ThreadCursor) (bool, error) {
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil || in.ID == "" || len(in.ID) > 128 {
		return false, &rpckit.Error{Code: -32602, Message: "thread watch requires WebSocket and thread id"}
	}
	live, release, err := reserve(ctx, in.ID)
	if err != nil {
		return false, err
	}
	batch, err := s.threads.Watch(ctx, in.ID, in.RunID, in.After)
	if errors.Is(err, sql.ErrNoRows) {
		release()
		return false, &rpckit.Error{Code: -32000, Message: "thread not found"}
	}
	go func() {
		defer release()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		first := true
		failures := 0
		for live.Err() == nil {
			// The run is published before its socket is ready. Keep the last delivered cursor.
			if err != nil {
				failures++
				if failures >= 10 || errors.Is(err, sql.ErrNoRows) {
					peer.Close()
					return
				}
			} else {
				failures = 0
			}
			if err == nil && (first || batch.Gap || batch.RunID != in.RunID || batch.Seq != in.After) {
				msg := struct {
					ID string `json:"id"`
					core.ThreadBatch
				}{in.ID, batch}
				if peer.Notify(live, "core.thread.events", msg) != nil {
					if live.Err() == nil {
						peer.Close()
					}
					return
				}
				first = false
				in.RunID, in.After = batch.RunID, batch.Seq
			}
			select {
			case <-live.Done():
				return
			case <-ticker.C:
			}
			batch, err = s.threads.Watch(live, in.ID, in.RunID, in.After)
		}
	}()
	return true, nil
}
