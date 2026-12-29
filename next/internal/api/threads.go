package api

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type threadCreate struct {
	core.ThreadConfig
	Environment *core.EnvironmentChange `json:"environment,omitempty"`
}

type threadSend struct {
	core.ThreadSend
	AttachmentBatchID string `json:"attachment_batch_id,omitempty"`
}

type threadStart struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt,omitempty"`
}

type threadFork struct {
	ID                string `json:"id"`
	Prompt            string `json:"prompt,omitempty"`
	AttachmentBatchID string `json:"attachment_batch_id,omitempty"`
}

func operatorAttachment(ctx context.Context, batch string) (core.AgentAttachment, error) {
	if batch == "" {
		return core.AgentAttachment{}, nil
	}
	id, _ := ctx.Value(identityKey{}).(OperatorIdentity)
	if id.PrincipalID == "" || id.InstallationID == "" {
		return core.AgentAttachment{}, &rpckit.Error{Code: -32003, Message: "access denied"}
	}
	return core.AgentAttachment{PrincipalID: id.PrincipalID, BatchID: batch}, nil
}

func attachmentError(err error) error {
	switch {
	case errors.Is(err, core.ErrAttachmentDenied):
		return &rpckit.Error{Code: -32003, Message: "access denied"}
	case errors.Is(err, core.ErrAttachmentInvalid), errors.Is(err, core.ErrAttachmentLimit), errors.Is(err, core.ErrAttachmentConflict), errors.Is(err, core.ErrAttachmentNotFound):
		return invalid("Attachment unavailable or expired. Upload the files again.")
	}
	return err
}

type threadTerminalInput struct {
	ID    string               `json:"id"`
	RunID string               `json:"run_id"`
	Items []harnesskit.KeyItem `json:"items"`
}

type threadDimensions struct {
	ID    string `json:"id"`
	RunID string `json:"run_id"`
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
}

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
		bind(a, "core.thread.create", "Register a conversation", "", "", func(ctx context.Context, p threadCreate) (core.Thread, error) {
			return r.Threads.CreateWithEnvironment(ctx, p.ThreadConfig, p.Environment)
		}),
		bind(a, "core.thread.update", "Change selected settings", "id", "", func(ctx context.Context, p core.ThreadPatch) (core.Thread, error) { return r.Threads.Patch(ctx, p) }),
		bind(a, "core.thread.list", "List conversations", "", "thread.changed iteration.output core.agent.removed", func(ctx context.Context, p core.ThreadFilter) ([]core.Thread, error) {
			return r.Threads.Page(ctx, p)
		}),
		bind(a, "core.thread.fork", "Fork a native session into a new thread", "id", "", func(ctx context.Context, p threadFork) (core.Thread, error) {
			file, err := operatorAttachment(ctx, p.AttachmentBatchID)
			if err != nil {
				return core.Thread{}, err
			}
			t, err := r.Threads.ForkWithAttachments(ctx, p.ID, p.Prompt, file)
			return t, attachmentError(err)
		}),
		bind(a, "core.thread.start", "Start a standalone process", "id", "", func(ctx context.Context, p threadStart) (core.Thread, error) {
			return r.Threads.Start(ctx, p.ID, p.Prompt)
		}),
		bind(a, "core.thread.logs", "Read the latest thread journal or a single log stream", "id stream", "", func(ctx context.Context, p logs) (string, error) {
			return logStream(ctx, r.Threads, p.ID, p.Stream)
		}),
		bind(a, "core.thread.output", "Read the current thread output", "id", "thread.changed thread.output iteration.output core.iteration.finished", func(ctx context.Context, p core.ThreadID) (core.IterationOutput, error) {
			out, err := r.Threads.Output(ctx, p.ID)
			out.Text = logTail(out.Text)
			return out, err
		}),
		bind(a, "core.thread.screen", "Capture a running tmux pane", "id", "", func(ctx context.Context, p historyRequest) (string, error) {
			data, err := r.Threads.Screen(ctx, p.ID, p.RunID)
			return logTail(data), err
		}),
		bind(a, "core.thread.send-keys", "Write ordered text and keys to a running tmux pane", "id", "", func(ctx context.Context, p threadTerminalInput) (struct{}, error) {
			if err := (terminalInput{ID: p.ID, Items: p.Items}).validate(); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, r.Threads.SendKeys(ctx, p.ID, p.RunID, p.Items)
		}),
		bind(a, "core.thread.resize", "Resize the live terminal", "id cols rows", "", func(ctx context.Context, p threadDimensions) (struct{}, error) {
			return struct{}{}, r.Threads.Resize(ctx, p.ID, p.RunID, p.Cols, p.Rows)
		}),
		bind(a, "core.thread.page", "Page standalone sessions by recent activity", "", "thread.changed", func(ctx context.Context, p core.ThreadPageParams) (core.ThreadPage, error) {
			return r.Threads.SessionPage(ctx, p)
		}),
		bind(a, "core.thread.pending", "List standalone sessions awaiting approval", "", "thread.changed", func(ctx context.Context, _ struct{}) ([]core.Thread, error) { return r.Threads.Pending(ctx) }),
		bind(a, "core.thread.get", "Read conversation status and pending permissions", "id", "thread.changed", func(ctx context.Context, p core.ThreadID) (core.Thread, error) { return r.Threads.Get(ctx, p.ID) }),
		bind(a, "core.thread.send", "Send a message or steer active generation", "id text", "", func(ctx context.Context, p threadSend) (core.ThreadSendAck, error) {
			if p.AttachmentBatchID != "" {
				file, err := operatorAttachment(ctx, p.AttachmentBatchID)
				if err != nil {
					return core.ThreadSendAck{}, err
				}
				ack, err := r.Threads.SendAttachments(ctx, p.ThreadSend, file.PrincipalID, file.BatchID)
				return ack, attachmentError(err)
			}
			return r.Threads.SendRequest(ctx, p.ThreadSend)
		}),
		bind(a, "core.thread.history-page", "Read a page of native conversation history", "id", "", historyPages(func(ctx context.Context, id, run, cursor string) (harnesskit.HistoryPage, error) {
			return r.Threads.HistoryPage(ctx, id, run, cursor)
		})),
		bind(a, "core.thread.history", "Read native conversation history", "id", "", func(ctx context.Context, p historyRequest) ([]harnesskit.Event, error) {
			return r.Threads.HistoryForRun(ctx, p.ID, p.RunID)
		}),
		bind(a, "core.thread.respond", "Answer a pending permission request", "id permission choice", "", func(ctx context.Context, p decision) (struct{}, error) {
			return struct{}{}, r.Threads.Respond(ctx, p.ID, p.Permission, p.Choice)
		}),
		bind(a, "core.thread.cancel", "Cancel active generation", "id", "", func(ctx context.Context, p cancelRequest) (struct{}, error) {
			return struct{}{}, r.Threads.CancelTurn(ctx, p.ID, p.RunID, p.RequestID)
		}),
		bind(a, "core.thread.archive", "Archive an idle thread", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.SetArchived(ctx, p.ID, true)
		}),
		bind(a, "core.thread.restore", "Restore an archived thread", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.SetArchived(ctx, p.ID, false)
		}),
		bind(a, "core.thread.unload", "Release a resumable session", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.Unload(ctx, p.ID)
		}),
		bind(a, "core.thread.remove", "Remove a conversation registration", "id", "", func(ctx context.Context, p core.ThreadID) (struct{}, error) {
			return struct{}{}, r.Threads.Remove(ctx, p.ID)
		}),
	)
}
