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
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type failure struct {
	cause error
	code  int
	text  string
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
			data = envelope{Error: dk.New("command_failed", err.Error()).WithHint("Check settings with tariboy doctor.")}
		}
	}
	return data.render(o.machine, code, err)
}

func (e envelope) render(machine bool, code int, err error) error {
	if machine {
		b, _ := json.Marshal(e)
		return &failure{err, code, string(b)}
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
	return &failure{err, code, strings.TrimSpace(out.String())}
}
