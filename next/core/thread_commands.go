package core

import (
	"context"
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type ThreadID struct {
	ID string `json:"id"`
}
type ThreadFilter struct {
	Scope  string `json:"scope,omitempty"`
	Query  string `json:"query,omitempty"`
	Before string `json:"before,omitempty"`
	Agent  string `json:"agent,omitempty"`
	CWD    string `json:"cwd,omitempty"`
}
type moduleThreadFilter struct {
	Before string `json:"before,omitempty"`
	Agent  string `json:"agent,omitempty"`
	CWD    string `json:"cwd,omitempty"`
}
type ThreadSend struct {
	Environment     *EnvironmentChange `json:"environment,omitempty"`
	RunID           string             `json:"run_id,omitempty"`
	RequestID       string             `json:"request_id,omitempty"`
	ID              string             `json:"id"`
	Text            string             `json:"text"`
	ClientRequestID string             `json:"client_request_id,omitempty"`
}

// Private module RPCs reject operator-only environment changes during decoding.
type moduleThreadSend struct {
	RunID           string `json:"run_id,omitempty"`
	RequestID       string `json:"request_id,omitempty"`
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
		rpckit.Register(reg, "core.thread.list", func(ctx context.Context, p moduleThreadFilter) ([]publicThread, error) {
			ts, err := s.list(ctx, thread.Query{CWD: p.CWD, Before: p.Before, Standalone: true, Page: true})
			out := make([]publicThread, 0, len(ts))
			for _, t := range ts {
				if t.Agent == "" && !t.process() {
					out = append(out, metadata(t))
				}
			}
			return out, err
		}),
		registerStandalone(reg, s, "core.thread.get", func(ctx context.Context, p ThreadID) (publicThread, error) {
			t, err := s.Get(ctx, p.ID)
			return metadata(t), err
		}),
		registerStandalone(reg, s, "core.thread.history", func(ctx context.Context, p ThreadID) ([]harnesskit.Event, error) { return s.History(ctx, p.ID) }),
		registerStandalone(reg, s, "core.thread.watch", func(ctx context.Context, p ThreadCursor) (ThreadBatch, error) {
			return s.Watch(ctx, p.ID, p.RunID, p.After)
		}),
		registerStandalone(reg, s, "core.thread.send", func(ctx context.Context, p moduleThreadSend) (ThreadSendAck, error) {
			return s.SendRequest(ctx, ThreadSend{ID: p.ID, Text: p.Text, ClientRequestID: p.ClientRequestID, RunID: p.RunID, RequestID: p.RequestID})
		}),
		registerStandalone(reg, s, "core.thread.cancel", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Cancel(ctx, p.ID) }),
		registerStandalone(reg, s, "core.thread.unload", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Unload(ctx, p.ID) }),
		registerStandalone(reg, s, "core.thread.remove", func(ctx context.Context, p ThreadID) (struct{}, error) { return struct{}{}, s.Remove(ctx, p.ID) }),
		rpckit.Register(reg, "core.thread.create", func(ctx context.Context, p ThreadConfig) (ThreadID, error) {
			if !harnesskit.DescribeMode(p.ExecutionMode).Session {
				return ThreadID{}, harnesskit.ErrUnsupported
			}
			t, err := s.Create(ctx, p)
			return ThreadID{t.ID}, err
		}),
		registerStandalone(reg, s, "core.thread.update", func(ctx context.Context, p ThreadPatch) (struct{}, error) {
			_, err := s.Patch(ctx, p)
			return struct{}{}, err
		}),
	)
}

func (p ThreadID) threadID() string         { return p.ID }
func (p moduleThreadSend) threadID() string { return p.ID }
func (p ThreadCursor) threadID() string     { return p.ID }
func (p ThreadPatch) threadID() string      { return p.ID }

// Existing module grants cover standalone conversations only.
func registerStandalone[P interface{ threadID() string }, R any](reg *rpckit.Registry, s *Threads, name string, call func(context.Context, P) (R, error)) error {
	return rpckit.Register(reg, name, func(ctx context.Context, p P) (R, error) {
		var zero R
		m, err := s.store.Get(ctx, p.threadID())
		if err != nil {
			return zero, err
		}
		if m.Agent != "" || (Thread{Metadata: m}).process() {
			return zero, sql.ErrNoRows
		}
		return call(ctx, p)
	})
}
