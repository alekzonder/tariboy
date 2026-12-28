package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type failure struct {
	cause      error
	code       int
	text       string
	diagnostic string
}

func (f *failure) Error() string { return f.text }
func (f *failure) Unwrap() error { return f.cause }

func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if f, ok := errors.AsType[*failure](err); ok {
		return f.code
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	if e, ok := errors.AsType[*net.OpError](err); ok && e.Op == "dial" {
		return 3
	}
	return 1
}

type envelope struct {
	Error       *dk.Diagnostic  `json:"error"`
	Diagnostics []dk.Diagnostic `json:"diagnostics,omitempty"`
	RequestID   string          `json:"request_id,omitempty"`
	OperationID int64           `json:"operation_id,omitempty"`
	Usage       string          `json:"usage,omitempty"`
}

func unknown(o options, c remote.Catalog, group, name string) error {
	msg := "unknown command"
	if candidate := suggestion(c, group, name); candidate != "" {
		msg += ". Did you mean tariboy " + candidate + "?"
	}
	return usage(o, errors.New(msg), c, group)
}

func usage(o options, err error, c remote.Catalog, path string) error {
	var help strings.Builder
	helpFor(c, path, &help)
	d := dk.New("usage_error", err.Error()).WithHint(strings.TrimSpace("Run tariboy help "+path) + " for usage.")
	return envelope{Error: d, Usage: help.String()}.render(o.machine, 2, err)
}

func execution(o options, err error) error {
	code := ExitCode(err)
	if d, ok := errors.AsType[*dk.Diagnostic](err); ok && d.Code == "logout_unconfirmed" {
		return envelope{Error: d}.render(o.machine, code, err)
	}
	var data envelope
	switch code {
	case 130:
		data.Error = dk.New("interrupted", "Interrupted")
	case 3:
		data.Error = dk.New("daemon_unavailable", "Daemon unavailable").WithHint("Check the endpoint or run tariboy daemon start. Module discovery requires a running daemon.")
	default:
		if rpc, ok := errors.AsType[*rpckit.Error](err); ok && json.Unmarshal(rpc.Data, &data) == nil && data.Error != nil {
			data.Usage = ""
			data.RequestID = dk.New("request", data.RequestID).Message
		} else if public := dk.Public(err); len(public) > 0 {
			data = envelope{Error: &public[0], Diagnostics: public[1:]}
		} else {
			data = envelope{Error: fallback(err)}
		}
	}
	if failure, ok := errors.AsType[*remote.OperationError](err); ok {
		op := failure.Operation
		if failure.Cause == nil {
			data = envelope{}
			if json.Unmarshal(op.Diagnostic, &data) != nil || data.Error == nil {
				d := dk.New("operation."+op.Status, "Operation "+op.Status)
				if len(op.Diagnostic) > 0 {
					_ = json.Unmarshal(op.Diagnostic, d)
				}
				data = envelope{Error: d}
			}
			data.Usage = ""
			if op.RequestID != "" {
				data.RequestID = op.RequestID
			}
			data.RequestID = dk.New("request", data.RequestID).Message
		}
		data.OperationID = op.ID
	}
	return data.render(o.machine, code, err)
}

func (e envelope) render(machine bool, code int, err error) error {
	if machine {
		b, _ := json.Marshal(e)
		return &failure{cause: err, code: code, text: string(b)}
	}
	var out strings.Builder
	for _, d := range append([]dk.Diagnostic{*e.Error}, e.Diagnostics...) {
		safe := dk.Public(&d)[0]
		fmt.Fprintln(&out, "Error:", safe.Message)
		field := func(label, value string) {
			if value != "" {
				fmt.Fprintf(&out, "%s: %s\n", label, value)
			}
		}
		field("File", safe.File)
		if safe.Line > 0 {
			fmt.Fprintln(&out, "Line:", safe.Line)
		}
		field("Field", safe.Field)
		for _, key := range slices.Sorted(maps.Keys(safe.Details)) {
			field(key, safe.Details[key])
		}
		field("Hint", safe.Hint)
		field("Code", safe.Code)
	}
	if e.RequestID != "" {
		fmt.Fprintln(&out, "Request ID:", e.RequestID)
	}
	if e.OperationID > 0 {
		fmt.Fprintln(&out, "View logs: tariboy operation logs", e.OperationID)
	}
	if e.Usage != "" {
		fmt.Fprintln(&out)
		out.WriteString(e.Usage)
	}
	return &failure{cause: err, code: code, text: strings.TrimSpace(out.String()), diagnostic: e.Error.Code}
}

func (o options) loadConfig(local bool) (config.Config, error) {
	name, err := remote.Target(o.target, local)
	if err != nil {
		return config.Config{}, err
	}
	if name != "" && name != "root" && name != "local" {
		return config.Config{Context: name}, nil
	}
	c, err := config.Load(o.config)
	if err != nil {
		return c, dk.New("config_invalid", "Unable to load configuration").WithHint("Check --config, file permissions and YAML settings.").WithCause(err)
	}
	c.Context = name
	return c, nil
}

func fallback(err error) *dk.Diagnostic {
	// Only fixed messages may cross the CLI boundary. Paths and provider text stay private.
	msg := err.Error()
	switch msg {
	case "invalid root token", "set TARIBOY_ROOT_TOKEN_FILE to a private root token file", "root token required", "local daemon proof failed",
		"running daemon settings differ, check recovery mode and stop it explicitly", "check secure authentication storage and initialization",
		"check server certificate, private key and client CA or use --auth-recovery", "release does not support secure authentication schema 1":
		return dk.New("secure_access_failed", msg).WithHint("Check secure mode, local root credentials and daemon configuration.")
	case "release installation requires Linux", "no installation, run install.sh first", "already installed, use tariboy update",
		"no previous release", "use tariboy rollback to downgrade", "restore the original daemon configuration before retrying",
		"stop the unexpected daemon manually", "daemon configuration differs, use its original launch settings or stop it explicitly", "launch settings changed during update":
		return dk.New("release_failed", msg).WithHint("Check tariboy version and tariboy daemon status before retrying.")
	case "installation declined", "invalid approval", "missing module permissions", "pass --approved with the exact permissions JSON":
		return dk.New("approval_failed", msg).WithHint("Review permissions with tariboy module preview.")
	case "watch disconnected, run again to refresh", "watch rejected", "daemon refused shutdown", "unknown method, see tariboy rpc methods",
		"invalid module command", "invalid or conflicting module binding":
		return dk.New("command_failed", msg).WithHint("Check tariboy daemon status and tariboy rpc methods.")
	}
	switch {
	case msg == "TARIBOY_RPC_URL must be http://LOOPBACK-IP:PORT/rpc":
		return dk.New("invalid_endpoint", "Invalid TARIBOY_RPC_URL").WithHint("Use a loopback HTTP address with a port and the /rpc path.")
	case strings.HasPrefix(msg, "storage "):
		cause := errors.Unwrap(err)
		if cause != nil && strings.HasPrefix(cause.Error(), "found format 1,") {
			return dk.New("storage_invalid", "This release requires storage VERSION 2").WithHint("Keep the VERSION 1 data intact and select an empty base directory with TARIBOY_BASE_DIR.")
		}
		if cause != nil && strings.HasPrefix(cause.Error(), "missing VERSION in nonempty directory") {
			return dk.New("storage_invalid", "Invalid storage: missing VERSION in nonempty directory").WithHint("Use a fresh base directory. To reuse this location, stop all storage users, back up important data and manually remove the old directory before initializing. Removal destroys local images, mail, agents and modules.")
		}
		return dk.New("storage_invalid", "Invalid storage format or permissions").WithHint("Use a fresh base directory or a compatible store without symlinks.")
	case strings.HasPrefix(msg, "requested permissions differ from --approved:"):
		return dk.New("approval_failed", "Requested permissions differ from --approved").WithHint("Review tariboy module preview before approving.")
	case strings.HasPrefix(msg, "tariboyd exited"), strings.HasPrefix(msg, "waiting for daemon"):
		return dk.New("daemon_start_failed", "Daemon did not reach the requested state").WithHint("Check tariboy daemon status and tariboy daemon logs.")
	case errors.Is(err, context.DeadlineExceeded):
		return dk.New("timeout", "Request timed out").WithHint("Check state before retrying.")
	}
	return dk.New("internal_error", "Unable to complete command").WithHint("Check tariboy doctor and tariboy daemon logs before retrying.")
}
