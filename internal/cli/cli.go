// Package cli turns registry commands into a docker-style CLI.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

type Caller interface {
	Call(method, route string, body any) (json.RawMessage, error)
}

func Run(ctx context.Context, reg *dispatch.Registry, argv []string, call Caller, local *dispatch.Ctx, out, errOut io.Writer) int {
	// Every --json is dropped to find the command; once it is known,
	// commandArgs decides which --json tokens are the global flag.
	rest := make([]string, 0, len(argv))
	for _, a := range argv {
		if a != "--json" {
			rest = append(rest, a)
		}
	}
	if len(rest) > 0 && rest[0] == "--help-json" {
		b, _ := json.MarshalIndent(reg.Tree(), "", "  ")
		fmt.Fprintln(out, string(b))
		return 0
	}
	if len(rest) == 0 || rest[0] == "--help" || rest[0] == "-h" || rest[0] == "help" {
		printRootHelp(reg, out)
		return 0
	}

	path, args, kind := resolveNode(reg, rest)
	if kind != "command" {
		return runNonCommand(reg, rest, path, args, kind, out, errOut)
	}
	// kind == "command": execute or print detail help.
	cmd, _ := reg.Get(path)
	args, jsonOut := commandArgs(cmd, argv, len(strings.Split(path, ".")))
	if hasHelpFlag(args) {
		printCommandHelp(cmd, out)
		return 0
	}

	params, err := parseArgs(cmd, args)
	if err != nil {
		fmt.Fprintf(errOut, "%s: %v\n", strings.ReplaceAll(cmd.Path, ".", " "), err)
		printCommandHelp(cmd, errOut)
		return 2
	}
	if !resolveAbsPathArgs(cmd, params, errOut) {
		return 1
	}

	if code, followed := runFollow(ctx, cmd, params, local, out, errOut); followed {
		return code
	}
	// A Local command runs in this process and prints its own output; its
	// result only feeds ExitCodeFrom. Without a local context its HTTP route,
	// if any, still serves it.
	if cmd.Local != nil && local != nil {
		return runLocal(ctx, cmd, params, local, jsonOut, out, errOut)
	}
	if cmd.HTTP == nil {
		return runInProcess(ctx, cmd, params, local, jsonOut, out, errOut)
	}
	return runHTTP(cmd, params, call, jsonOut, out, errOut)
}

// runNonCommand answers an argv that resolved to a group or to nothing: the
// group's help, or an unknown-command error.
func runNonCommand(reg *dispatch.Registry, rest []string, path string, args []string, kind string, out, errOut io.Writer) int {
	if kind == "" {
		fmt.Fprintf(errOut, "unknown command: %s\n", strings.Join(rest, " "))
		printClosest(reg, rest[0], errOut)
		return 2
	}
	// Bareword `help` mirrors root-level dispatch: `tariboy agent help`
	// prints the group's help, same as `tariboy agent -h`.
	if len(args) == 0 || hasHelpFlag(args) || args[0] == "help" {
		printGroupHelp(reg, path, out)
		return 0
	}
	// Unknown token under a valid group.
	fmt.Fprintf(errOut, "unknown command: %s\n", strings.Join(rest, " "))
	printGroupHelp(reg, path, errOut)
	return 2
}

// resolveAbsPathArgs makes the command's path arguments absolute against the
// CLI's working directory. It reports a failure on errOut and returns false.
func resolveAbsPathArgs(cmd dispatch.Command, params registry.Params, errOut io.Writer) bool {
	for _, name := range cmd.AbsPathArgs {
		if path, ok := params[name].(string); ok && path != "" {
			absolutePath, absErr := filepath.Abs(path)
			if absErr != nil {
				fmt.Fprintf(errOut, "%s: resolve --%s: %v\n", strings.ReplaceAll(cmd.Path, ".", " "), name, absErr)
				return false
			}
			params[name] = absolutePath
		}
	}
	return true
}

// runFollow handles follow mode: a command with a follow flag set runs a
// CLI-local streaming/polling composite over the daemon socket, regardless of
// whether its non-follow path is remote (logs, channel tail). followed is false
// when the command is not in follow mode and dispatch continues.
func runFollow(ctx context.Context, cmd dispatch.Command, params registry.Params, local *dispatch.Ctx, out, errOut io.Writer) (code int, followed bool) {
	if cmd.Follow == nil || cmd.FollowFlag == "" {
		return 0, false
	}
	if f, _ := params[cmd.FollowFlag].(bool); !f {
		return 0, false
	}
	sock := ""
	if local != nil {
		sock = local.Socket
	}
	if sock == "" {
		fmt.Fprintf(errOut, "%s: follow mode needs a daemon socket\n", strings.ReplaceAll(cmd.Path, ".", " "))
		return 2, true
	}
	if err := cmd.Follow(ctx, sock, params, out); err != nil {
		return printCLIError(err, errOut), true
	}
	return 0, true
}

func runLocal(ctx context.Context, cmd dispatch.Command, params registry.Params, local *dispatch.Ctx, jsonOut bool, out, errOut io.Writer) int {
	lc := *local
	lc.Out, lc.ErrOut, lc.JSON = out, errOut, jsonOut
	result, err := registry.CallLocal(&lc, ctx, cmd, params)
	if err != nil {
		return printCLIError(err, errOut)
	}
	raw, _ := json.Marshal(result)
	return resultExitCode(cmd, raw)
}

// runInProcess runs a command without an HTTP route through its handler, which
// needs a local context.
func runInProcess(ctx context.Context, cmd dispatch.Command, params registry.Params, local *dispatch.Ctx, jsonOut bool, out, errOut io.Writer) int {
	if local == nil {
		fmt.Fprintf(errOut, "command %s is not available here\n", strings.ReplaceAll(cmd.Path, ".", " "))
		return 2
	}
	result, err := registry.Call(local, ctx, cmd, params)
	if err != nil {
		return printCLIError(err, errOut)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	printResult(raw, jsonOut, out)
	return resultExitCode(cmd, raw)
}

// runHTTP sends the command to the daemon: path values fill the route and the
// remaining params form the query (GET, DELETE) or the body.
func runHTTP(cmd dispatch.Command, params registry.Params, call Caller, jsonOut bool, out, errOut io.Writer) int {
	route := cmd.HTTP.Path
	for _, wc := range wildcardNames(cmd.HTTP.Path) {
		v, ok := params[wc]
		if !ok {
			fmt.Fprintf(errOut, "%s: missing %s\n", strings.ReplaceAll(cmd.Path, ".", " "), wc)
			return 2
		}
		route = strings.Replace(route, "{"+wc+"}", url.PathEscape(fmt.Sprintf("%v", v)), 1)
		delete(params, wc)
	}
	var body any = params
	if cmd.HTTP.Method == "GET" || cmd.HTTP.Method == "DELETE" {
		q := map[string]string{}
		for k, v := range params {
			q[k] = fmt.Sprintf("%v", v)
		}
		body = q
	}
	raw, err := call.Call(cmd.HTTP.Method, route, body)
	if err != nil {
		return printCLIError(err, errOut)
	}
	printResult(raw, jsonOut, out)
	return resultExitCode(cmd, raw)
}

func printResult(raw json.RawMessage, jsonOut bool, out io.Writer) {
	if jsonOut {
		fmt.Fprintln(out, string(raw))
	} else {
		registry.PrintHuman(raw, out)
	}
}

// resultExitCode is the command's ExitCodeFrom applied to a successful
// result, or 0.
func resultExitCode(cmd dispatch.Command, raw json.RawMessage) int {
	if cmd.ExitCodeFrom == nil {
		return 0
	}
	return cmd.ExitCodeFrom(raw)
}

// commandArgs returns the argv after the command's depth path tokens without
// the global --json flag, and whether that flag was given. A --json that is
// the value of a flag taking one stays an argument.
func commandArgs(cmd dispatch.Command, argv []string, depth int) (args []string, jsonOut bool) {
	i := 0
	for seen := 0; i < len(argv) && seen < depth; i++ {
		if argv[i] == "--json" {
			jsonOut = true
			continue
		}
		seen++
	}
	for ; i < len(argv); i++ {
		a := argv[i]
		if a == "--json" {
			jsonOut = true
			continue
		}
		args = append(args, a)
		if takesValue(cmd, a) && i+1 < len(argv) {
			i++
			args = append(args, argv[i])
		}
	}
	return args, jsonOut
}

// takesValue reports whether token is a flag of cmd that consumes the next
// token as its value, as parseArgs reads it.
func takesValue(cmd dispatch.Command, token string) bool {
	var name string
	switch {
	case strings.HasPrefix(token, "--"):
		name = token[2:]
	case len(token) > 1 && token[0] == '-':
		name = token[1:]
	default:
		return false
	}
	if strings.Contains(name, "=") {
		return false
	}
	arg, ok := findArg(cmd, name)
	return ok && arg.Type != registry.Bool
}

// printCLIError renders a handler/transport error to errOut and returns the
// process exit code (2 for "daemon down", 1 otherwise).
func printCLIError(err error, errOut io.Writer) int {
	var code registry.ExitCode
	if errors.As(err, &code) {
		return int(code)
	}
	var ue apierror.UserError
	if errors.As(err, &ue) {
		fmt.Fprintf(errOut, "error (%s): %s\n", ue.Code, ue.Msg)
		return 1
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		fmt.Fprintf(errOut, "error (%s): %s\n", apiErr.Code, apiErr.Msg)
		return 1
	}
	if client.IsDaemonDown(err) {
		fmt.Fprintln(errOut, "tariboyd is not running (start it with: tariboyd)")
		return 2
	}
	fmt.Fprintf(errOut, "error: %v\n", err)
	return 1
}

// hasHelpFlag reports whether -h/--help appears anywhere in args. These are
// reserved globally and win over any command's short-flag inference.
func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// resolveNode returns the deepest argv prefix that matches either a command or a
// group. kind is "command", "group", or "" (no match). args is the remaining argv.
func resolveNode(reg *dispatch.Registry, argv []string) (path string, args []string, kind string) {
	for n := len(argv); n > 0; n-- {
		p := strings.Join(argv[:n], ".")
		if c, ok := reg.Get(p); ok && !c.CLIHidden {
			return p, argv[n:], "command"
		}
		if _, ok := reg.Group(p); ok {
			return p, argv[n:], "group"
		}
	}
	return "", argv, ""
}

func parseArgs(cmd dispatch.Command, args []string) (registry.Params, error) {
	p := registry.Params{}
	positional, err := parseFlags(cmd, args, p)
	if err != nil {
		return nil, err
	}
	if err := bindPositional(cmd, positional, p); err != nil {
		return nil, err
	}
	return p, nil
}

// parseFlags stores every flag of args in p and returns the other tokens.
func parseFlags(cmd dispatch.Command, args []string, p registry.Params) ([]string, error) {
	positional := []string{}
	i := 0
	for i < len(args) {
		a := args[i]
		var name string
		isFlag := false
		if strings.HasPrefix(a, "--") {
			name, isFlag = a[2:], true
		} else if len(a) > 1 && a[0] == '-' {
			name, isFlag = a[1:], true
		}
		if !isFlag {
			positional = append(positional, a)
			i++
			continue
		}
		val := ""
		hasVal := false
		if eq := strings.Index(name, "="); eq >= 0 {
			name, val, hasVal = name[:eq], name[eq+1:], true
		}
		arg, ok := findArg(cmd, name)
		if !ok {
			return nil, fmt.Errorf("unknown flag %s", a)
		}
		if !hasVal {
			var err error
			if val, i, err = nextFlagValue(arg, args, i); err != nil {
				return nil, err
			}
		}
		v, err := convert(arg, val)
		if err != nil {
			return nil, err
		}
		if err := storeFlag(p, arg, v); err != nil {
			return nil, err
		}
		i++
	}
	return positional, nil
}

// nextFlagValue reads the value of the flag at args[i], written without `=`,
// and returns it with the index of the last token the flag used.
func nextFlagValue(arg registry.Arg, args []string, i int) (string, int, error) {
	if arg.Type == registry.Bool {
		// Space-separated form: `--archive true` / `--archive false` both
		// consume the next token as the value; any other next token (a
		// subcommand, a positional, another flag) leaves bare `--archive`
		// meaning true and does not consume it.
		if i+1 < len(args) && (args[i+1] == "true" || args[i+1] == "false") {
			return args[i+1], i + 1, nil
		}
		return "true", i, nil
	}
	if i+1 >= len(args) {
		return "", i, fmt.Errorf("flag %s needs a value", args[i])
	}
	return args[i+1], i + 1, nil
}

func storeFlag(p registry.Params, arg registry.Arg, v any) error {
	if !arg.Repeatable {
		p[arg.Name] = v
		return nil
	}
	values, _ := p[arg.Name].([]string)
	value, ok := v.(string)
	if !ok {
		return fmt.Errorf("repeatable argument %s must be a string", arg.Name)
	}
	p[arg.Name] = append(values, value)
	return nil
}

// bindPositional fills the arguments flags left unset from the positional
// tokens in declaration order, then applies required checks and defaults.
func bindPositional(cmd dispatch.Command, positional []string, p registry.Params) error {
	pi := 0
	flagsOnly := false
	for _, arg := range cmd.Args {
		if arg.Rest && pi < len(positional) {
			values, _ := p[arg.Name].([]string)
			p[arg.Name] = append(values, positional[pi:]...)
			pi = len(positional)
		}
		if _, set := p[arg.Name]; set {
			flagsOnly = flagsOnly || arg.Rest
			continue
		}
		if pi < len(positional) && !flagsOnly {
			v, err := convert(arg, positional[pi])
			if err != nil {
				return err
			}
			p[arg.Name] = v
			pi++
			continue
		}
		flagsOnly = flagsOnly || arg.Rest
		if arg.Required {
			return fmt.Errorf("missing required argument: %s", arg.Name)
		}
		if arg.Default != nil {
			p[arg.Name] = arg.Default
		}
	}
	if pi < len(positional) {
		return fmt.Errorf("unexpected argument: %s", positional[pi])
	}
	return nil
}

func findArg(cmd dispatch.Command, flag string) (registry.Arg, bool) {
	for _, a := range cmd.Args {
		if a.Flag == flag || a.Name == flag {
			return a, true
		}
	}
	for _, a := range cmd.Args {
		if a.Short != "" && a.Short == flag {
			return a, true
		}
	}
	if len(flag) == 1 { // single-dash short flag: match by first letter of Flag/Name
		for _, a := range cmd.Args {
			fn := a.Flag
			if fn == "" {
				fn = a.Name
			}
			if len(fn) > 0 && fn[0] == flag[0] {
				return a, true
			}
		}
	}
	return registry.Arg{}, false
}

func convert(a registry.Arg, s string) (any, error) {
	switch a.Type {
	case registry.JSONObject:
		var value map[string]any
		if err := json.Unmarshal([]byte(s), &value); err != nil || value == nil {
			return nil, fmt.Errorf("argument %s must be a JSON object", a.Name)
		}
		return value, nil
	case registry.Bool:
		switch s {
		case "true", "1":
			return true, nil
		case "false", "0":
			return false, nil
		default:
			return nil, fmt.Errorf("argument %s: %q is not a boolean (use true/false)", a.Name, s)
		}
	case registry.Int:
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil, fmt.Errorf("argument %s: %q is not an integer", a.Name, s)
		}
		return n, nil
	case registry.IntegerList:
		if strings.TrimSpace(s) == "" {
			return []int64{}, nil
		}
		parts := strings.Split(s, ",")
		values := make([]int64, 0, len(parts))
		for _, part := range parts {
			n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("argument %s: %q is not a comma-separated integer list", a.Name, s)
			}
			values = append(values, n)
		}
		return values, nil
	default:
		return s, nil
	}
}

// childrenOf returns the direct group and command children of a group prefix
// ("" for the root). Names are the last path segment.
func childrenOf(reg *dispatch.Registry, prefix string) (groups, cmds [][2]string) {
	seen := map[string]bool{}
	depth := 0
	if prefix != "" {
		depth = len(strings.Split(prefix, "."))
	}
	add := func(store *[][2]string, full, summary string) {
		parts := strings.Split(full, ".")
		if len(parts) != depth+1 {
			return
		}
		if prefix != "" && !strings.HasPrefix(full, prefix+".") {
			return
		}
		name := parts[len(parts)-1]
		if seen[name] {
			return
		}
		seen[name] = true
		*store = append(*store, [2]string{name, summary})
	}
	for _, g := range reg.Groups() {
		add(&groups, g.Path, g.Summary)
	}
	for _, c := range reg.Commands() {
		if c.CLIHidden {
			continue
		}
		add(&cmds, c.Path, c.Summary)
	}
	return groups, cmds
}

func printSections(out io.Writer, groups, cmds [][2]string) {
	if len(groups) > 0 {
		fmt.Fprintln(out, "Command groups:")
		for _, g := range groups {
			fmt.Fprintf(out, "  %-16s %s\n", g[0], g[1])
		}
	}
	if len(cmds) > 0 {
		if len(groups) > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, "Commands:")
		for _, c := range cmds {
			fmt.Fprintf(out, "  %-16s %s\n", c[0], c[1])
		}
	}
}

func printRootHelp(reg *dispatch.Registry, out io.Writer) {
	fmt.Fprintln(out, "Usage: tariboy <command> [args]")
	fmt.Fprintln(out)
	groups, cmds := childrenOf(reg, "")
	printSections(out, groups, cmds)
	fmt.Fprintln(out, "\nGlobal flags: --json, --help, -h, --help-json, --version")
}

func printGroupHelp(reg *dispatch.Registry, path string, out io.Writer) {
	display := strings.ReplaceAll(path, ".", " ")
	fmt.Fprintf(out, "Usage: tariboy %s <command> [args]\n", display)
	if s, ok := reg.Group(path); ok {
		fmt.Fprintf(out, "\n%s\n", s)
	}
	fmt.Fprintln(out)
	groups, cmds := childrenOf(reg, path)
	printSections(out, groups, cmds)
}

func printCommandHelp(cmd dispatch.Command, out io.Writer) {
	fmt.Fprintf(out, "Usage: tariboy %s", strings.ReplaceAll(cmd.Path, ".", " "))
	for _, a := range cmd.Args {
		if a.Rest {
			fmt.Fprintf(out, " [%s...]", a.Name)
		} else if a.Required {
			fmt.Fprintf(out, " <%s>", a.Name)
		} else {
			fmt.Fprintf(out, " [--%s %s]", flagName(a), a.Type)
		}
	}
	fmt.Fprintf(out, "\n\n%s\n", cmd.Summary)
	if cmd.Help != "" {
		fmt.Fprintf(out, "\n%s\n", cmd.Help)
	}
	if len(cmd.Args) > 0 {
		fmt.Fprintln(out, "\nArguments:")
		for _, a := range cmd.Args {
			req := ""
			if a.Required {
				req = " (required)"
			}
			if a.Rest {
				fmt.Fprintf(out, "  %-18s %s%s\n", a.Name+"...", a.Help, req)
				continue
			}
			fmt.Fprintf(out, "  --%-16s %s%s\n", flagName(a), a.Help, req)
		}
	}
}

func flagName(a registry.Arg) string {
	if a.Flag != "" {
		return a.Flag
	}
	return a.Name
}

func wildcardNames(pattern string) []string {
	var out []string
	for _, seg := range strings.Split(pattern, "/") {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			out = append(out, seg[1:len(seg)-1])
		}
	}
	return out
}

func printClosest(reg *dispatch.Registry, word string, out io.Writer) {
	for _, c := range reg.Commands() {
		if c.CLIHidden {
			continue
		}
		if strings.HasPrefix(c.Path, word) {
			fmt.Fprintf(out, "  did you mean: %s?\n", strings.ReplaceAll(c.Path, ".", " "))
		}
	}
}
