package api

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type historyRequest struct {
	ID    string `json:"id"`
	RunID string `json:"run_id,omitempty"`
}

type cancelRequest struct {
	ID        string `json:"id"`
	RunID     string `json:"run_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type decision struct {
	ID         string `json:"id"`
	Permission string `json:"permission"`
	Choice     string `json:"choice"`
}

func threads(a *API, r *core.Runtime, managed bool) error {
	discovery := discoveryCache{managed: managed}
	if r != nil {
		discovery.path = "PATH=" + r.HarnessPath()
	}
	return errors.Join(
		bind(a, "core.harness.list", "List built-in session harnesses", "", "", func(ctx context.Context, _ struct{}) ([]harnesskit.Capabilities, error) {
			var result []harnesskit.Capabilities
			for _, name := range []string{"claude", "codex", "opencode"} {
				c, err := (harnesskit.Config{Harness: name, Env: discovery.environment()}).PermissionCatalog(ctx)
				if err != nil {
					return nil, err
				}
				result = append(result, c)
			}
			return result, nil
		}),
		bind(a, "core.harness.inspect", "Show harness installation, settings and capabilities", "name", "", discovery.inspect),
		bind(a, "core.thread.create", "Register a conversation", "", "", func(ctx context.Context, p core.ThreadConfig) (core.Thread, error) { return r.Threads.Create(ctx, p) }),
		bind(a, "core.thread.update", "Change selected settings", "id", "", func(ctx context.Context, p core.ThreadPatch) (core.Thread, error) { return r.Threads.Patch(ctx, p) }),
		bind(a, "core.thread.list", "List conversations", "", "thread.changed", func(ctx context.Context, p core.ThreadFilter) ([]core.Thread, error) {
			return r.Threads.List(ctx, p.CWD)
		}),
		bind(a, "core.thread.get", "Read conversation status and pending permissions", "id", "", func(ctx context.Context, p core.ThreadID) (core.Thread, error) { return r.Threads.Get(ctx, p.ID) }),
		bind(a, "core.thread.send", "Send a message or steer active generation", "id text", "", func(ctx context.Context, p core.ThreadSend) (struct{}, error) {
			return struct{}{}, r.Threads.Send(ctx, p.ID, p.Text)
		}),
		bind(a, "core.thread.history", "Read native conversation history", "id", "", func(ctx context.Context, p historyRequest) ([]harnesskit.Event, error) {
			return r.Threads.HistoryForRun(ctx, p.ID, p.RunID)
		}),
		bind(a, "core.thread.respond", "Answer a pending permission request", "id permission choice", "", func(ctx context.Context, p decision) (struct{}, error) {
			return struct{}{}, r.Threads.Respond(ctx, p.ID, p.Permission, p.Choice)
		}),
		bind(a, "core.thread.cancel", "Cancel active generation", "id", "", func(ctx context.Context, p cancelRequest) (struct{}, error) {
			return struct{}{}, r.Threads.CancelTurn(ctx, p.ID, p.RunID, p.RequestID)
		}),
		bind(a, "core.thread.unload", "Release a resumable session", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.Unload(ctx, p.ID)
		}),
		bind(a, "core.thread.remove", "Remove a conversation registration", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.Remove(ctx, p.ID)
		}),
	)
}
