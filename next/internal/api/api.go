// Package api binds the trusted operator's RPC methods and CLI metadata.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type Identity struct {
	PID      int    `json:"pid"`
	Instance string `json:"instance"`
	Version  string `json:"version"`
}

type OperatorIdentity struct {
	InstallationID string `json:"installation_id"`
	PrincipalID    string `json:"principal_id"`
}

type identityKey struct{}

func WithIdentity(ctx context.Context, installation, principal string) context.Context {
	return context.WithValue(ctx, identityKey{}, OperatorIdentity{installation, principal})
}

func RegisterIdentity(reg *rpckit.Registry) error {
	return RegisterOperator(reg, "daemon.identity", nil, func(ctx context.Context, _ struct{}) (OperatorIdentity, error) {
		id, _ := ctx.Value(identityKey{}).(OperatorIdentity)
		if id.InstallationID == "" || id.PrincipalID == "" {
			return OperatorIdentity{}, &rpckit.Error{Code: -32003, Message: "access denied"}
		}
		return id, nil
	})
}

type OperatorCommand struct {
	Definition *commandkit.Command `json:"definition,omitempty"`
	Method     string              `json:"method"`
	Path       []string            `json:"path"`
	Summary    string              `json:"summary"`
	Args       []string            `json:"args,omitempty"`
	Watch      []string            `json:"watch,omitempty"`
}

// RPCDefinition includes fields that have no CLI or terminal form control.
func (cmd OperatorCommand) RPCDefinition() *commandkit.Command {
	if cmd.Method == "core.registry.login" && cmd.Definition != nil {
		c := *cmd.Definition
		c.Fields = slices.Clone(c.Fields)
		for i := range c.Fields {
			if c.Fields[i].Key == "username" {
				c.Fields[i].Required = true
			}
		}
		c.Fields = append(c.Fields, commandkit.Field{Key: "password", Name: "password", Type: "string", Required: true})
		return &c
	}
	if cmd.Method != "core.thread.send" || cmd.Definition == nil {
		return cmd.Definition
	}
	c := *cmd.Definition
	c.Fields = append(slices.Clip(c.Fields), commandkit.Field{
		Key: "attachment_batch_id", Name: "attachment-batch-id", Type: "string",
	})
	return &c
}

type Catalog struct {
	Commands []OperatorCommand `json:"commands"`
	Methods  []rpckit.Method   `json:"methods"`
}

type API struct {
	logger   *slog.Logger
	Registry *rpckit.Registry
	Commands []OperatorCommand
}

// New also accepts a nil runtime for offline schema and command generation.
func New(r *core.Runtime, identity Identity, proxy *aiproxy.Proxy) (*API, error) {
	return NewWithLogger(r, identity, proxy, slog.Default(), nil)
}
func NewWithLogger(r *core.Runtime, identity Identity, proxy *aiproxy.Proxy, logger *slog.Logger, manager *op.Manager) (*API, error) {
	a := &API{Registry: new(rpckit.Registry), logger: logger}
	if r != nil && r.Services != nil {
		a.Registry.SetFallback(func(ctx context.Context, name string, in json.RawMessage) (any, error) {
			if strings.Count(name, ".") != 2 || strings.HasPrefix(name, "core.") || strings.HasPrefix(name, "daemon.") {
				return nil, &rpckit.Error{Code: -32601, Message: "method not found"}
			}
			if err := providerActivity(ctx, r, name); err != nil {
				return nil, err
			}
			return r.Services.Call(ctx, name, in)
		})
	}
	err := errors.Join(
		threads(a, r, proxy != nil), threadEnvironment(a, r), library(a, r), agents(a, r), iterations(a, r), images(a, r), registries(a, r), mail(a, r), modules(a, r), operations(a, r, manager),
		RegisterOperator(a.Registry, "daemon.status", nil, func(context.Context, struct{}) (Identity, error) { return identity, nil }),
		RegisterOperator(a.Registry, "daemon.discover", nil, func(ctx context.Context, _ struct{}) (Catalog, error) { return a.discover(ctx, r) }),
		proxyCommands(a, proxy, r),
	)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func bind[P, R any](a *API, method, summary, args, watch string, fn func(context.Context, P) (R, error)) error {
	cmd := OperatorCommand{Method: method, Path: strings.Split(strings.TrimPrefix(strings.Replace(method, "daemon.operation.", "operation.", 1), "core."), "."), Summary: summary, Args: strings.Fields(args), Watch: strings.Fields(watch)}
	if method == "core.library.image.fromThread" {
		cmd.Path[len(cmd.Path)-1] = "from-thread"
	}
	c, err := define[P](strings.Join(cmd.Path, "."), summary, args, watch)
	if err != nil {
		return err
	}
	cmd.Definition = &c
	a.Commands = append(a.Commands, cmd)
	rpc := cmd.RPCDefinition()
	validate := func(data json.RawMessage) error {
		params, err := rpc.ValidateParams(data)
		if err != nil {
			return &rpckit.Error{Code: -32602, Message: err.Error()}
		}
		if method == "core.iteration.send-keys" || method == "core.thread.send-keys" {
			// Reject ambiguous items before decoding empty strings into KeyItem zero values.
			for _, item := range params["items"].([]map[string]json.RawMessage) {
				if len(item) != 1 || item["text"] == nil && item["key"] == nil {
					return &rpckit.Error{Code: -32602, Message: "items require exactly one text or key"}
				}
			}
		}
		return nil
	}
	return RegisterOperator(a.Registry, method, validate, func(ctx context.Context, p P) (R, error) {
		result, err := fn(ctx, p)
		return result, a.publicError(ctx, method, err)
	})
}

func (a *API) publicError(ctx context.Context, method string, err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*rpckit.Error](err); ok {
		return e
	}
	findings := publicFindings(method, err)
	a.logger.ErrorContext(ctx, method+": "+findings[0].Message, "component", "rpc", "code", findings[0].Code)
	id, _ := logkit.IDs(ctx)
	return &rpckit.Error{Code: -32000, Message: findings[0].Message, Data: diagnosticData(findings, id)}
}

func publicFindings(method string, err error) []diagnostickit.Diagnostic {
	findings := diagnostickit.Public(err)
	if len(findings) == 0 {
		findings = []diagnostickit.Diagnostic{fallback(method, err)}
	}
	return findings
}

func diagnosticData(findings []diagnostickit.Diagnostic, id string) json.RawMessage {
	for {
		data, _ := json.Marshal(map[string]any{"error": findings[0], "diagnostics": findings[1:], "request_id": id})
		if len(data) <= 64<<10 || len(findings) == 1 {
			return data
		}
		findings = findings[:len(findings)-1]
	}
}

func iterationDiagnostic(method string, err error) *diagnostickit.Diagnostic {
	switch {
	case method == "core.iteration.send" && errors.Is(err, harnesskit.ErrBusy):
		return diagnostickit.New("iteration.busy", "Input not sent. The iteration is not ready for input.")
	case method == "core.iteration.send" && errors.Is(err, harnesskit.ErrUnsupported):
		return diagnostickit.New("iteration.no_steering", "Input not sent. This harness or execution mode does not support steering.")
	case method == "core.iteration.send-keys" && err.Error() == harnesskit.ErrInvalid.Error():
		return diagnostickit.New("iteration.invalid_keys", "Invalid terminal text or key name").WithHint("Use one text or key per item and a supported key such as Enter.")
	case (method == "core.iteration.screen" || method == "core.iteration.send-keys" || method == "core.iteration.resize") && errors.Is(err, harnesskit.ErrUnsupported):
		return diagnostickit.New("iteration.no_terminal", "This command requires a running tmux iteration")
	case errors.Is(err, harnesskit.ErrSessionLost), errors.Is(err, harnesskit.ErrBusy), errors.Is(err, harnesskit.ErrClosed):
		return diagnostickit.New("iteration.unavailable", "Iteration session unavailable or busy").WithHint("Check iteration get and iteration history before retrying.")
	case method == "core.iteration.resize" && err.Error() == harnesskit.ErrClosed.Error():
		return diagnostickit.New("iteration.detached", "Resize requires an attached terminal")
	case method == "core.iteration.resize" && err.Error() == harnesskit.ErrInvalid.Error():
		return diagnostickit.New("iteration.dimensions", "Terminal rows and columns must be between 1 and 65535")
	}
	return nil
}

func fallback(method string, err error) diagnostickit.Diagnostic {
	if policy, ok := errors.AsType[*harnesskit.PermissionError](err); ok {
		return *diagnostickit.New("harness.permission_mode", policy.Error())
	}
	if strings.HasPrefix(method, "core.iteration.") {
		if d := iterationDiagnostic(method, err); d != nil {
			return *d
		}
	}
	message := ""
	switch {
	case method == "core.thread.send" && err.Error() == "agent thread is idle":
		return *diagnostickit.New("thread.idle", "Agent thread is idle").WithHint("Use thread fork ID --prompt TEXT to continue a past session, or iteration start NAME --prompt TEXT for the current agent.")
	case errors.Is(err, harnesskit.ErrSessionLost):
		return *diagnostickit.New("thread.lost", "Native session unavailable").WithHint("Create a new thread explicitly.")
	case errors.Is(err, harnesskit.ErrBusy):
		return *diagnostickit.New("thread.busy", "Session busy").WithHint("Check thread get for the current state and pending permissions.")
	case errors.Is(err, harnesskit.ErrClosed):
		return *diagnostickit.New("thread.uncertain", "Delivery uncertain").WithHint("Check thread get and thread history before resending.")
	case errors.Is(err, harnesskit.ErrRejected):
		message = harnesskit.ErrRejected.Error()
	case errors.Is(err, harnesskit.ErrInvalid):
		message = harnesskit.ErrInvalid.Error()
	case errors.Is(err, harnesskit.ErrUnsupported):
		message = harnesskit.ErrUnsupported.Error()
	case errors.Is(err, imgstore.ErrNotFound):
		return *diagnostickit.New("image.not_found", "Image not found").WithHint("Build or pull the image, then check tariboy image list.")
	case errors.Is(err, sql.ErrNoRows):
		message = method + ": not found"
	case errors.Is(err, mailkit.ErrClosed):
		message = mailkit.ErrClosed.Error()
	case errors.Is(err, mailkit.ErrQueueFull):
		message = mailkit.ErrQueueFull.Error()
	case errors.Is(err, mailkit.ErrMessageTooLarge):
		message = mailkit.ErrMessageTooLarge.Error()
	case errors.Is(err, mailkit.ErrTooLarge):
		message = mailkit.ErrTooLarge.Error()
	case errors.Is(err, context.Canceled):
		message = "request canceled"
	case errors.Is(err, context.DeadlineExceeded):
		message = "request timed out"
	default:
		return fixedDiagnostic(method, err.Error())
	}
	return *diagnostickit.New("request_failed", message)
}

func fixedDiagnostic(method, message string) diagnostickit.Diagnostic {
	// Only pass through fixed domain messages. File and provider errors can contain private details.
	switch message {
	case "approve this MCP revision before connecting", "selected resource is no longer connected",
		"resource unavailable or revision changed", "thread environment revision changed", "resource is not in this thread",
		"resource is not pinned to this thread", "pinned resource changed or unavailable", "only pinned additions may be removed",
		"apply the environment on the next manual launch", "duplicate or excessive skills", "duplicate or excessive MCP servers",
		"thread resources exceed size limit", "MCP configuration exceeds 16 KiB", "cannot verify combined MCP servers", "cannot verify combined skills",
		"image skill conflicts with a native skill", "resource conflicts with a native skill", "duplicate resource name":
		return *diagnostickit.New("library.rejected", message).WithHint("Review the current thread resources and selection before retrying.")
	case "store registry unavailable", "unknown Store", "unsupported source options", "invalid registry reference", "invalid Git address or branch", "invalid archive URL",
		"choose an existing directory under TARIBOY_BASE_DIR/sources with the requested access", "unknown source type", "cannot register Store", "directory unavailable", "confirm source removal",
		"cannot access My Library", "absolute working directory required", "resource contains unsafe paths", "resource details exceed response limit", "draft needs files",
		"editing requires an expected revision", "new skills directory would hide existing resources", "edit only SKILL.md at a checkout root", "cannot record copy origin",
		"invalid file", "invalid draft path", "invalid binary file", "select files and enter a public commit message", "cannot compare checkout",
		"read-only source", "directory is not writable", "store is not writable", "store unavailable", "checkout changed or unavailable",
		"invalid or private source details", "source name already registered", "cannot download Store", "cannot verify Git branch and push access",
		"cannot refresh Store, check access, local edits and unpublished commits", "cannot remove Store, check local edits and unpublished commits",
		"checkout revision changed", "writable Git Store and current HEAD required", "confirm the pending commit and current remote branch",
		"select only reviewed changed files", "cannot commit, check HEAD, staged files and Git identity", "push refused, check access and remote history, local commit retained",
		"pushed but could not save remote revision", "invalid or private role details", "invalid resource kind or name", "invalid, private or unwritable resource files",
		"invalid resource metadata or missing MCP executable", "copy destination already exists", "destination changed or already exists",
		"missing provider key", "reset the agent session before continuing", "agent has no persistent session", "unknown execution mode", "invalid session policy or unsupported harness", "session options require session mode", "interactive requires tmux",
		"incompatible thread, restore settings or reset the agent session", "changing execution mode requires a new thread", "unload the thread to apply proxy changes", "changing harness or cwd requires a new thread", "unload the thread before changing harness settings",
		"proxy transcript unavailable or unsafe", "incomplete or damaged proxy transcript",
		"agent configuration too large", "agent already exists", "agent name already used", "agent has an active iteration",
		"invalid agent name, image or harness", "unknown harness", "invalid interval or timeout",
		"expected an absolute working directory", "iteration already finished", "unknown log stream",
		"module already installed", "module permissions require exact approval", "module conflicts with CLI command",
		"module operation in progress", "invalid request deadline", "reply text required",
		"sender, recipients and text required", "invalid or duplicate recipient":
		return *diagnostickit.New("request_failed", message)
	}
	return unavailable(method)
}

func unavailable(method string) diagnostickit.Diagnostic {
	if method == "core.image.push" || method == "core.image.pull" {
		return *diagnostickit.New("image.registry_failed", "Cannot transfer the image").WithHint("Check the image reference, registry endpoint and credentials on the daemon host.")
	}
	if method == "core.iteration.screen" || method == "core.iteration.resize" {
		return *diagnostickit.New("iteration.terminal_unavailable", "Terminal unavailable").WithHint("Check iteration status and wait for the tmux pane to start.")
	}
	if method == "core.iteration.send-keys" || method == "core.iteration.send" {
		return *diagnostickit.New("iteration.uncertain", "Input delivery uncertain").WithHint("Check iteration status and screen or history before resending.")
	}
	return *diagnostickit.New("internal_error", "Unable to complete "+method).WithHint("Check tariboy daemon logs for the request ID.")
}

func (a *API) discover(ctx context.Context, r *core.Runtime) (Catalog, error) {
	public := map[string]bool{"daemon.operation.start": true, "daemon.operation.preview": true, "daemon.status": true, "daemon.identity": true, "daemon.discover": true, "core.thread.watch": true, "daemon.stream": true, "daemon.watch": true, "daemon.unwatch": true}
	for _, name := range []string{"daemon.settings", "daemon.configure", "daemon.reload", "daemon.restart", "daemon.logs"} {
		public[name] = true
	}
	for _, cmd := range a.Commands {
		public[cmd.Method] = true
	}
	methods := slices.DeleteFunc(a.Registry.Methods(), func(m rpckit.Method) bool { return !public[m.Name] })
	c := Catalog{Commands: slices.Clone(a.Commands), Methods: methods}
	if r == nil {
		return c, nil
	}
	modules, err := r.Modules.List(ctx)
	if err != nil {
		return Catalog{}, a.publicError(ctx, "core.module.list", err)
	}
	metadata := map[string]rpckit.Method{}
	if r.Services != nil {
		for _, contract := range r.Services.Contracts() {
			for _, method := range contract.Methods {
				metadata[method.Name] = method
			}
		}
	}
	for _, info := range modules {
		if !info.Running {
			continue
		}
		m := info.Manifest
		for _, s := range m.Services {
			for _, op := range s.Methods {
				// The manifest declares names but does not constrain the JSON payloads.
				name := m.Name + "." + s.Name + "." + op
				c.Methods = append(c.Methods, rpckit.Method{Name: name, Watch: metadata[name].Watch, Stream: metadata[name].Stream, Params: json.RawMessage("{}"), Result: json.RawMessage("{}")})
			}
		}
		for _, b := range m.Commands {
			name := m.Name + "." + b.Method
			c.Commands = append(c.Commands, OperatorCommand{Method: name, Path: strings.Split(m.Name+"."+b.Name, "."), Definition: b.Command, Summary: "Call " + name})
		}
	}
	return c, nil
}
