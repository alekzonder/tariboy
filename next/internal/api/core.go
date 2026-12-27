package api

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type named struct {
	Name string `json:"name"`
}
type assignment struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
}

func agents(a *API, r *core.Runtime) error {
	const events = "core.agent. core.iteration.finished"
	return errors.Join(
		bind(a, "core.agent.create", "Create an agent", "name", "", func(ctx context.Context, p core.AgentConfig) (core.Agent, error) { return r.Agents.Create(ctx, p) }),
		bind(a, "core.agent.update", "Update selected agent settings", "name", "", func(ctx context.Context, p core.AgentPatch) (core.Agent, error) { return r.Agents.Patch(ctx, p) }),
		bind(a, "core.agent.assign", "Pin an agent to an image", "name ref", "", func(ctx context.Context, p assignment) (core.Agent, error) {
			return r.Agents.Assign(ctx, p.Name, p.Ref)
		}),
		bind(a, "core.agent.list", "List agents", "", events, func(ctx context.Context, p core.AgentListParams) ([]core.Agent, error) {
			return r.Agents.ListPage(ctx, p.After)
		}),
		bind(a, "core.agent.activity", "List agents with their latest iteration", "", "core.agent. core.iteration. thread.changed", func(ctx context.Context, p core.AgentListParams) (core.AgentActivityPage, error) {
			return r.Agents.Activity(ctx, p.After)
		}),
		bind(a, "core.agent.get", "Show agent settings", "name", events, func(ctx context.Context, p named) (core.Agent, error) { return r.Agents.Get(ctx, p.Name) }),
		bind(a, "core.agent.start", "Enable automatic iterations", "name", "", func(ctx context.Context, p named) (struct{}, error) { return struct{}{}, r.Agents.Start(ctx, p.Name) }),
		bind(a, "core.agent.session.reset", "Forget the persistent session and disable automatic runs", "name", "", func(ctx context.Context, p named) (struct{}, error) {
			return struct{}{}, r.Agents.ResetSession(ctx, p.Name)
		}),
		bind(a, "core.agent.stop", "Stop automatic and active iterations", "name", "", func(ctx context.Context, p named) (struct{}, error) { return struct{}{}, r.Agents.Stop(ctx, p.Name) }),
		bind(a, "core.agent.remove", "Remove an agent and its data", "name", "", func(ctx context.Context, p named) (struct{}, error) { return struct{}{}, r.Agents.Remove(ctx, p.Name) }),
	)
}

type iterationSend struct {
	ID              string `json:"id"`
	Text            string `json:"text"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}
type iterationStart struct {
	Environment      *core.EnvironmentChange `json:"environment,omitempty"`
	ExpectedThreadID string                  `json:"expected_thread_id,omitempty"`
	Name             string                  `json:"name"`
	Prompt           string                  `json:"prompt,omitempty"`
}
type history struct {
	Name  string `json:"name"`
	After string `json:"after,omitempty"`
}
type iterationID struct {
	ID string `json:"id"`
}
type logs struct {
	ID     string `json:"id"`
	Stream string `json:"stream,omitempty"`
}
type terminalInput struct {
	ID    string               `json:"id"`
	Items []harnesskit.KeyItem `json:"items"`
}

func (p terminalInput) validate() error {
	size := 0
	for _, item := range p.Items {
		if (item.Text == "") == (item.Key == "") {
			return &rpckit.Error{Code: -32602, Message: "items require exactly one nonempty text or key"}
		}
		size += len(item.Text) + len(item.Key)
	}
	if len(p.Items) == 0 || len(p.Items) > 256 || size > 64<<10 {
		return &rpckit.Error{Code: -32602, Message: "expected 1 to 256 items totaling at most 64 KiB"}
	}
	return nil
}

type dimensions struct {
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func iterations(a *API, r *core.Runtime) error {
	const events = "core.iteration."
	return errors.Join(
		bind(a, "core.iteration.start", "Run one iteration", "name", "", func(ctx context.Context, p iterationStart) (core.Iteration, error) {
			return r.Iterations.StartWithEnvironment(ctx, p.Name, p.Prompt, p.ExpectedThreadID, p.Environment)
		}),
		bind(a, "core.iteration.list", "List iterations for an agent", "name", events, func(ctx context.Context, p history) ([]core.Iteration, error) {
			return r.Iterations.ListPage(ctx, p.Name, p.After)
		}),
		bind(a, "core.iteration.get", "Show an iteration", "id", events, func(ctx context.Context, p iterationID) (core.Iteration, error) { return r.Iterations.Get(ctx, p.ID) }),
		bind(a, "core.iteration.cancel", "Cancel a running iteration", "id", "", func(ctx context.Context, p iterationID) (struct{}, error) {
			return struct{}{}, r.Iterations.Cancel(ctx, p.ID)
		}),
		bind(a, "core.iteration.screen", "Capture a running tmux pane", "id", "", func(ctx context.Context, p iterationID) (string, error) {
			data, err := r.Iterations.Screen(ctx, p.ID)
			return logTail(data), err
		}),
		bind(a, "core.iteration.send-keys", "Write ordered text and keys to a running tmux pane", "id", "", func(ctx context.Context, p terminalInput) (struct{}, error) {
			if err := p.validate(); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, r.Iterations.SendKeys(ctx, p.ID, p.Items)
		}),
		bind(a, "core.iteration.send", "Steer a session turn or send text and Enter to tmux", "id text", "", func(ctx context.Context, p iterationSend) (struct{}, error) {
			return struct{}{}, r.Iterations.Send(ctx, p.ID, p.Text)
		}),
		bind(a, "core.iteration.respond", "Answer a pending session permission request", "id permission choice", "", func(ctx context.Context, p decision) (struct{}, error) {
			return struct{}{}, r.Iterations.Respond(ctx, p.ID, p.Permission, p.Choice)
		}),
		bind(a, "core.iteration.history", "Read native history and its scope", "id", "", func(ctx context.Context, p iterationID) (core.IterationHistory, error) {
			return r.Iterations.History(ctx, p.ID)
		}),
		bind(a, "core.iteration.output", "Read the current iteration output", "id", "iteration.output core.iteration.finished", func(ctx context.Context, p iterationID) (core.IterationOutput, error) {
			return iterationOutput(ctx, r.Iterations, p.ID)
		}),
		bind(a, "core.iteration.status", "Show live process status", "id", "", func(ctx context.Context, p iterationID) (shim.StatusResult, error) {
			return r.Iterations.Status(ctx, p.ID)
		}),
		bind(a, "core.iteration.resize", "Resize the live terminal", "id cols rows", "", func(ctx context.Context, p dimensions) (struct{}, error) {
			return struct{}{}, r.Iterations.Resize(ctx, p.ID, p.Cols, p.Rows)
		}),
		bind(a, "core.iteration.logs", "Read the combined iteration journal or a single log stream", "id stream", "", func(ctx context.Context, p logs) (string, error) {
			return logStream(ctx, r.Iterations, p.ID, p.Stream)
		}),
	)
}

func logStream(ctx context.Context, s interface {
	Logs(context.Context, string, string) ([]byte, error)
}, id, stream string) (string, error) {
	data, err := s.Logs(ctx, id, stream)
	tail := logTail(string(data))
	if stream == "" && len(tail) < len(data) {
		tail = string(core.TrimJournal(data, len(tail)))
	}
	return tail, err
}

func logTail(data string) string {
	// Reserve room for the RPC envelope. JSON escapes can use six bytes per byte.
	const budget = rpckit.MaxMessageSize - 4096
	const safe = (budget - 2) / 6
	if len(data) > safe {
		encoded, _ := json.Marshal(data)
		if len(encoded) > budget {
			return data[len(data)-safe:]
		}
	}
	return data
}

type build struct {
	LibraryRef    *core.ResourceRef `json:"library_ref,omitempty"`
	ReplaceDigest string            `json:"replace_digest,omitempty"`
	Source        string            `json:"source"`
	Name          string            `json:"name"`
	Tags          []string          `json:"tags,omitempty"`
	NoCache       bool              `json:"no_cache,omitempty"`
}
type push struct {
	Ref    string `json:"ref"`
	Target string `json:"target"`
}
type pull struct {
	Ref           string  `json:"ref"`
	ReplaceDigest *string `json:"replace_digest,omitempty"`
}

func (p pull) run(ctx context.Context, r *core.Runtime) (core.Image, error) {
	if p.ReplaceDigest != nil {
		return r.Library.Pull(ctx, p.Ref, *p.ReplaceDigest)
	}
	return r.Images.Pull(ctx, p.Ref)
}

type reference struct {
	Ref string `json:"ref"`
}

func absolutePath() error {
	return &rpckit.Error{Code: -32602, Message: "expected an absolute directory path"}
}

func (p build) validate() error {
	if p.LibraryRef != nil {
		if p.Source != "library" || len(p.Tags) != 1 {
			return invalid("expected library source and one explicit tag")
		}
	} else if !filepath.IsAbs(p.Source) || p.ReplaceDigest != "" {
		return absolutePath()
	}
	return nil
}

func (p build) run(ctx context.Context, r *core.Runtime, progress func(core.ImageProgress)) (core.Image, error) {
	if p.LibraryRef != nil {
		return r.Library.Build(ctx, *p.LibraryRef, p.Name, p.Tags[0], p.ReplaceDigest, p.NoCache, progress)
	}
	return r.Images.BuildContext(ctx, p.Source, p.Name, p.Tags, p.NoCache, progress)
}

func images(a *API, r *core.Runtime) error {
	return errors.Join(
		bind(a, "core.image.list", "List images", "", "", func(context.Context, struct{}) ([]core.Image, error) { return r.Images.List() }),
		bind(a, "core.image.inspect", "Show an image by reference", "ref", "", func(_ context.Context, p reference) (core.Image, error) { return r.Images.Inspect(p.Ref) }),
		bind(a, "core.image.push", "Push a local image to an OCI registry", "ref target", "", func(ctx context.Context, p push) (core.Image, error) { return r.Images.Push(ctx, p.Ref, p.Target) }),
		bind(a, "core.image.pull", "Pull an image from an OCI registry", "ref", "", func(ctx context.Context, p pull) (core.Image, error) { return p.run(ctx, r) }),
		bind(a, "core.image.build", "Build an image from a local directory or Library reference", "source", "", func(ctx context.Context, p build) (core.Image, error) {
			if err := p.validate(); err != nil {
				return core.Image{}, err
			}
			return p.run(ctx, r, nil)
		}),
	)
}

func mail(a *API, r *core.Runtime) error {
	return errors.Join(
		bind(a, "core.mail.send", "Send a request or notice", "to text", "", func(ctx context.Context, p mailkit.SendParams) ([]mailkit.Letter, error) {
			return r.Mail.Send(ctx, core.Operator, p)
		}),
		bind(a, "core.mail.reply", "Answer a pending request", "id text", "", func(ctx context.Context, p mailkit.ReplyParams) (mailkit.Letter, error) {
			return r.Mail.Reply(ctx, core.Operator, p)
		}),
		bind(a, "core.mail.list", "List incoming, sent or threaded letters", "", "core.mail. core.module.purged", func(ctx context.Context, p mailkit.ListParams) ([]mailkit.Letter, error) {
			return r.Mail.List(ctx, core.Operator, p)
		}),
		bind(a, "core.mail.read", "Read a letter and mark it read", "id", "", func(ctx context.Context, p mailkit.ReadParams) (mailkit.Letter, error) {
			return r.Mail.Read(ctx, core.Operator, p.ID)
		}),
	)
}

type preview struct {
	Path string `json:"path"`
}
type install struct {
	Path     string                   `json:"path"`
	Approved *moduleproto.Permissions `json:"approved"`
}
type uninstall struct {
	Name  string `json:"name"`
	Purge bool   `json:"purge,omitempty"`
}

func modules(a *API, r *core.Runtime) error {
	return errors.Join(
		bind(a, "core.module.preview", "Inspect requested permissions before installation", "path", "", func(ctx context.Context, p preview) (moduleproto.Manifest, error) {
			if !filepath.IsAbs(p.Path) {
				return moduleproto.Manifest{}, absolutePath()
			}
			return r.Modules.Preview(ctx, p.Path)
		}),
		bind(a, "core.module.install", "Install a module with approved permissions", "path", "", func(ctx context.Context, p install) (core.ModuleInfo, error) {
			if !filepath.IsAbs(p.Path) {
				return core.ModuleInfo{}, absolutePath()
			}
			if p.Approved == nil {
				return core.ModuleInfo{}, &rpckit.Error{Code: -32602, Message: "approved permissions required"}
			}
			return r.Modules.Install(ctx, p.Path, *p.Approved)
		}),
		bind(a, "core.module.list", "List installed modules", "", "core.module.", func(ctx context.Context, _ struct{}) ([]core.ModuleInfo, error) { return r.Modules.List(ctx) }),
		bind(a, "core.module.inspect", "Show an installed module", "name", "core.module.", func(ctx context.Context, p named) (core.ModuleInfo, error) { return r.Modules.Inspect(ctx, p.Name) }),
		bind(a, "core.module.logs", "Read module logs", "name", "", func(ctx context.Context, p named) (string, error) { return r.Modules.Logs(ctx, p.Name) }),
		bind(a, "core.module.enable", "Enable a module", "name", "", func(ctx context.Context, p named) (struct{}, error) { return struct{}{}, r.Modules.Enable(ctx, p.Name) }),
		bind(a, "core.module.disable", "Disable a module", "name", "", func(ctx context.Context, p named) (struct{}, error) {
			return struct{}{}, r.Modules.Disable(ctx, p.Name)
		}),
		bind(a, "core.module.restart", "Restart a module", "name", "", func(ctx context.Context, p named) (struct{}, error) {
			return struct{}{}, r.Modules.Restart(ctx, p.Name)
		}),
		bind(a, "core.module.uninstall", "Uninstall a module and keep its data unless purged", "name", "", func(ctx context.Context, p uninstall) (struct{}, error) {
			return struct{}{}, r.Modules.Uninstall(ctx, p.Name, p.Purge)
		}),
	)
}

func iterationOutput(ctx context.Context, s *core.Iterations, id string) (core.IterationOutput, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return core.IterationOutput{}, err
	}
	out := core.IterationOutput{ID: id, Status: it.Status}
	if it.Status == "running" {
		switch it.ExecutionMode {
		case "session":
			if snapshot, err := s.SessionOutput(ctx, id); err == nil && (len(snapshot.Events) > 0 || len(snapshot.Permissions) > 0) {
				return snapshot, nil
			}
		case "tmux":
			if text, err := s.Screen(ctx, id); err == nil {
				out.Text = logTail(text)
				return out, nil
			}
		}
	}
	out.Text, err = logStream(ctx, s, id, "")
	return out, err
}
