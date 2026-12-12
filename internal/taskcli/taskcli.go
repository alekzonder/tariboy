// Package taskcli provides the shared agent and operator Tasks command client.
package taskcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/version"
)

type Caller = modkit.CLICaller

// Host supplies the shared CLI facilities used by both entry points.
type Host interface {
	Socket(getenv func(string) string) (string, error)
	NewCaller(socket string) modkit.CLICaller
	IsDaemonDown(err error) bool
	Commands(module string, commands []modproto.Command, roots map[string]bool, help map[string]string) (modkit.CLICommands, error)
}

type Runner struct{ Host }

type apiError interface {
	APIErrorDetails() (code, message string, details map[string]any)
}

// stdin is where "artifacts set", "comment" and "ask" read text that is not
// given as an argument.
var stdin io.Reader = os.Stdin

// mode is how an entry point reaches the daemon: prog names the command in
// help, a non-empty toolsSocket selects agent mode, and socket resolves the
// operator daemon socket.
type mode struct {
	prog        string
	toolsSocket string
	socket      func() (string, error)
}

// Run dispatches task commands to the identity-bound agent socket when one is
// present, otherwise to the operator daemon socket.
func (r Runner) Run(ctx context.Context, argv []string, getenv func(string) string, stdout, stderr io.Writer) int {
	return r.run(ctx, argv, mode{prog: "ttasks", toolsSocket: getenv("TARIBOY_TOOLS_SOCKET"), socket: func() (string, error) {
		return r.Socket(getenv)
	}}, stdout, stderr)
}

// RunOperator runs the commands of Run in operator mode on socket whatever
// TARIBOY_TOOLS_SOCKET holds, so tariboy tasks sees every task even for an agent.
func (r Runner) RunOperator(ctx context.Context, argv []string, socket string, stdout, stderr io.Writer) int {
	return r.run(ctx, argv, mode{prog: "tariboy tasks", socket: func() (string, error) { return socket, nil }}, stdout, stderr)
}

func (r Runner) run(ctx context.Context, argv []string, m mode, stdout, stderr io.Writer) int {
	jsonOut := false
	args := make([]string, 0, len(argv))
	for _, arg := range argv {
		if arg == "--json" {
			jsonOut = true
		} else {
			args = append(args, arg)
		}
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(stdout, version.Version)
		return 0
	}
	if len(args) == 1 && args[0] == "--help-json" {
		return r.runHelpJSON(stdout, stderr)
	}
	if code, handled := r.runTextHelp(args, m.prog, stdout, stderr); handled {
		return code
	}
	parsed, err := parse(args)
	if err != nil {
		if isOperatorCommand(args) && m.toolsSocket == "" {
			if jsonOut {
				args = append(args, "--json")
			}
			resolvedArgs, code := resolveQueueSecretValue(args, stderr)
			if code != 0 {
				return code
			}
			args = resolvedArgs
			return r.runOperatorCommand(ctx, args, m, stdout, stderr)
		}
		fmt.Fprintln(stderr, err)
		return 2
	}
	if toolsSocket := m.toolsSocket; toolsSocket != "" {
		if parsed.spec.OperatorOnly {
			fmt.Fprintf(stderr, "tasks: unknown command %q\n", strings.ReplaceAll(parsed.action, "_", " "))
			return 2
		}
		if code := resolveTextInput(&parsed, stderr); code != 0 {
			return code
		}
		return runAgent(ctx, parsed, r.NewCaller(toolsSocket), jsonOut, stdout, stderr)
	}
	socket, err := m.socket()
	if err != nil {
		fmt.Fprintf(stderr, "tariboy-tasks: %v\n", err)
		return 2
	}
	if code := resolveTextInput(&parsed, stderr); code != 0 {
		return code
	}
	return r.runOperator(ctx, parsed, r.NewCaller(socket), jsonOut, stdout, stderr)
}

func runAgent(ctx context.Context, parsed request, caller Caller, jsonOut bool, stdout, stderr io.Writer) int {
	key, _ := parsed.payload["key"].(string)
	if parsed.action == "list" || parsed.action == "mine" {
		// The tools socket scrubs author and customer from every body.
		for _, name := range []string{"author", "customer"} {
			if value, ok := parsed.payload[name]; ok {
				delete(parsed.payload, name)
				parsed.payload["by_"+name] = value
			}
		}
	}
	raw, err := caller.Call("POST", "/tools/tasks/"+parsed.action, parsed.payload)
	if err != nil {
		return agentFailure(err, key, stderr)
	}
	if parsed.action == "advance" && !parsed.noWait {
		return waitForAdvance(ctx, parsed, raw, func(id int64) (json.RawMessage, error) {
			return caller.Call("POST", "/tools/tasks/request_get", map[string]any{"key": key, "id": id})
		}, func(err error) int { return agentFailure(err, key, stderr) }, jsonOut, stdout, stderr)
	}
	return printResult(parsed, raw, jsonOut, stdout, stderr)
}

// agentFailure reports a failed agent socket call: a refusal by the daemon
// exits 1, an unreachable socket 2.
func agentFailure(err error, key string, stderr io.Writer) int {
	var apiErr apiError
	if errors.As(err, &apiErr) {
		code, message, details := apiErr.APIErrorDetails()
		fmt.Fprintf(stderr, "error (%s): %s\n", code, message)
		printWorkflowManagedHint(code, details, key, stderr)
		return 1
	}
	fmt.Fprintln(stderr, "tools: agent socket is not reachable")
	return 2
}

func printResult(parsed request, raw json.RawMessage, jsonOut bool, stdout, stderr io.Writer) int {
	if jsonOut {
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	switch parsed.action {
	case "list", "mine":
		if printTasks(parsed, raw, stdout) {
			return 0
		}
	case "workflow_get":
		key, _ := parsed.payload["key"].(string)
		if printWorkflow(raw, key, stdout) {
			return 0
		}
	case "workflow_runs":
		if printRuns(raw, stdout) {
			return 0
		}
	case "workflow_run_log":
		if printRunLog(raw, stdout, stderr) {
			return 0
		}
	case "show":
		printShowHeader(raw, stdout)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if object, ok := value.(map[string]any); ok {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(stdout, "%s: %s\n", key, formatValue(object[key]))
		}
		if parsed.action == "create" && object["filed"] == true {
			fmt.Fprintf(stdout, "\n%v is filed into queue %v: no assignee, and no longer visible to you.\nWhoever runs that queue triages it. It is recorded — do not file it again.\n", object["key"], object["queue"])
		}
		return 0
	}
	if text, ok := value.(string); ok {
		fmt.Fprintln(stdout, text)
		return 0
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func formatValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "<nil>"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case []any:
		values := make([]string, len(typed))
		for i, v := range typed {
			values[i] = formatValue(v)
		}
		return "[" + strings.Join(values, " ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, key := range keys {
			parts[i] = key + ":" + formatValue(typed[key])
		}
		return "map[" + strings.Join(parts, " ") + "]"
	default:
		return fmt.Sprint(typed)
	}
}
