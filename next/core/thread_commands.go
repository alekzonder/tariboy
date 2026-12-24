package core

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type ThreadID struct {
	ID string `json:"id"`
}
type ThreadFilter struct {
	CWD string `json:"cwd,omitempty"`
}
type ThreadSend struct {
	ID              string `json:"id"`
	Text            string `json:"text"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}
type ThreadSendAck struct {
	ClientRequestID string `json:"client_request_id,omitempty"`
}
type ThreadCursor struct {
	ID    string `json:"id"`
	RunID string `json:"run_id,omitempty"`
	After uint64 `json:"after,omitempty"`
}

type ThreadPatch struct {
	ID             string         `json:"id"`
	Title          *string        `json:"title,omitempty"`
	Harness        *string        `json:"harness,omitempty"`
	CWD            *string        `json:"cwd,omitempty"`
	Model          *string        `json:"model,omitempty"`
	Effort         *string        `json:"effort,omitempty"`
	PermissionMode *string        `json:"permission_mode,omitempty"`
	HarnessOptions map[string]any `json:"harness_options,omitzero"`
}

// Patch merges changes inside the same mutation lock as Update.
func (s *Threads) Patch(ctx context.Context, p ThreadPatch) (Thread, error) {
	return s.update(ctx, p.ID, func(c ThreadConfig) ThreadConfig {
		if p.Title != nil {
			c.Title = *p.Title
		}
		if p.Harness != nil {
			c.Harness = *p.Harness
		}
		if p.CWD != nil {
			c.CWD = *p.CWD
		}
		if p.Model != nil {
			c.Model = *p.Model
		}
		if p.Effort != nil {
			c.Effort = *p.Effort
		}
		if p.PermissionMode != nil {
			c.PermissionMode = *p.PermissionMode
		}
		if p.HarnessOptions != nil {
			c.HarnessOptions = p.HarnessOptions
		}
		return c
	})
}

// Each method is a separate grant. Metadata excludes native bindings and permission bodies.
type publicThread struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	CWD     string `json:"cwd"`
	Harness string `json:"harness"`
	Status  string `json:"status"`
}

func metadata(t Thread) publicThread { return publicThread{t.ID, t.Title, t.CWD, t.Harness, t.Status} }
func (r *Runtime) moduleThreads(reg *rpckit.Registry) error {
	s := r.Threads
	return errors.Join(
		rpckit.Register(reg, "core.thread.list", func(ctx context.Context, p ThreadFilter) ([]publicThread, error) {
			ts, err := s.List(ctx, p.CWD)
			out := make([]publicThread, len(ts))
			for i, t := range ts {
				out[i] = metadata(t)
			}
			return out, err
		}),
		rpckit.Register(reg, "core.thread.get", func(ctx context.Context, p ThreadID) (publicThread, error) {
			t, err := s.Get(ctx, p.ID)
			return metadata(t), err
		}),
		rpckit.Register(reg, "core.thread.history", func(ctx context.Context, p ThreadID) ([]harnesskit.Event, error) { return s.History(ctx, p.ID) }),
		rpckit.Register(reg, "core.thread.watch", func(ctx context.Context, p ThreadCursor) (ThreadBatch, error) {
			return s.Watch(ctx, p.ID, p.RunID, p.After)
		}),
		rpckit.Register(reg, "core.thread.send", s.SendRequest),
		rpckit.Register(reg, "core.thread.cancel", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Cancel(ctx, p.ID) }),
		rpckit.Register(reg, "core.thread.unload", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Unload(ctx, p.ID) }),
		rpckit.Register(reg, "core.thread.remove", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Remove(ctx, p.ID) }),
		rpckit.Register(reg, "core.thread.create", func(ctx context.Context, p ThreadConfig) (ThreadID, error) {
			t, err := s.Create(ctx, p)
			return ThreadID{t.ID}, err
		}),
		rpckit.Register(reg, "core.thread.update", func(ctx context.Context, p ThreadPatch) (struct{}, error) {
			_, err := s.Patch(ctx, p)
			return struct{}{}, err
		}),
	)
}
