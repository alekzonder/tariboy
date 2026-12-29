// Package cli routes offline, local lifecycle and remote operator commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/internal/cli/local"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/operationargs"
	"github.com/alekzonder/tariboy/next/internal/version"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type options struct {
	target                                       string
	config, command                              []string
	machine, watch, detach, help, verbose, debug bool
	workspace                                    bool
}

func parse(args []string) (options, error) {
	var o options
	if i := slices.Index(args, "--"); i >= 0 {
		o.machine = slices.Contains(args[:i], "--json")
	} else {
		o.machine = slices.Contains(args, "--json")
	}
	flags := config.LaunchFlags(&config.Config{})
	flags.Func("context", "", func(name string) error {
		if name == "" {
			return errors.New("empty context")
		}
		o.target = name
		return nil
	})
	alias := false
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			o.command = append(o.command, args[i:]...)
			break
		}
		switch arg {
		case "--json":
		case "--detach":
			o.detach = true
		case "--watch":
			o.watch = true
		case "-v", "--verbose":
			o.verbose = true
			arg = "--verbose"
		case "--debug":
			o.debug = true
		case "-h", "--help":
			o.help = true
			arg = "--help"
		case "--version":
			alias = true
		default:
			name, value, inline := strings.Cut(arg, "=")
			f := flags.Lookup(strings.TrimPrefix(name, "--"))
			if !strings.HasPrefix(arg, "--") || f == nil {
				o.command = append(o.command, arg)
				continue
			}
			start := i
			if !inline {
				if _, ok := f.Value.(interface{ IsBoolFlag() bool }); ok {
					value = "true"
				} else {
					if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
						return o, fmt.Errorf("missing value for %s", name)
					}
					i++
					value = args[i]
				}
			}
			if name != "--context" {
				o.config = append(o.config, args[start:i+1]...)
			}
			if f.Value.Set(value) != nil {
				return o, fmt.Errorf("invalid value for %s", name)
			}
			arg = name
		}
		if seen[arg] {
			return o, fmt.Errorf("duplicate option %s", arg)
		}
		seen[arg] = true
	}
	if alias {
		if len(o.command) > 0 {
			return o, errors.New("--version must be a top-level option")
		}
		o.command = []string{"version"}
	}
	if len(o.command) > 0 && o.command[0] == "help" {
		o.help = true
		o.command = o.command[1:]
	}
	return o, nil
}

func Run(ctx context.Context, args []string, in io.Reader, out, diagnostics io.Writer) error {
	o, err := parse(args)
	catalog := Builtins(nil)
	if err != nil {
		path := ""
		if len(o.command) > 0 && known(catalog, o.command[0]) {
			path = o.command[0]
			if len(o.command) > 1 {
				if key := path + " " + o.command[1]; catalog[key].Definition.Path != "" {
					path = key
				}
			}
		}
		return usage(o, err, catalog, path)
	}
	if key := os.Getenv(terminalProfile); key != "" {
		os.Unsetenv(terminalProfile)
		ctx = remote.WithTerminalProfile(ctx, key)
		o.workspace = true
	}
	err = o.run(ctx, catalog, in, out, diagnostics)
	if err == nil {
		return nil
	}
	var f *failure
	if errors.As(err, &f) {
		return err
	}
	return execution(o, err)
}

func (o options) helpText(commands remote.Catalog, key string, out io.Writer) error {
	var text strings.Builder
	field := "help"
	if key == "completion bash" && !o.help {
		field = "completion"
		if err := completion(commands, &text); err != nil {
			return err
		}
	} else if err := helpFor(commands, key, &text); err != nil {
		return err
	}
	if o.machine {
		return json.NewEncoder(out).Encode(map[string]string{field: text.String()})
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func (o options) run(ctx context.Context, commands remote.Catalog, in io.Reader, out, diagnostics io.Writer) error {
	cmd := o.command
	if len(cmd) == 0 {
		return o.helpText(commands, "", out)
	}
	group := cmd[0]
	if strings.ContainsAny(group, " \t\n") {
		return unknown(o, commands, "", group)
	}
	if group == "_install" && !o.help && !o.watch && !o.detach {
		return o.update(ctx, commands, out)
	}
	if !known(commands, group) {
		if strings.HasPrefix(group, "-") || group == "core" || group == "_install" {
			return unknown(o, commands, "", group)
		}
		c, err := o.loadConfig(false)
		var dynamic remote.Catalog
		if err == nil {
			dynamic, err = remote.Discover(ctx, c, group)
		}
		if err != nil {
			if suggestion(commands, "", group) != "" {
				return unknown(o, commands, "", group)
			}
			return fmt.Errorf("unknown built-in command, module discovery unavailable: %w", err)
		}
		if len(dynamic) == 0 {
			return unknown(o, commands, "", group)
		}
		maps.Copy(commands, dynamic)
	}
	key := group
	for i := 1; commands[key].Definition.Path == ""; i++ {
		if len(cmd) == i {
			return o.helpText(commands, key, out)
		}
		next := key + " " + cmd[i]
		if strings.ContainsAny(cmd[i], " \t\n") || !known(commands, next) {
			return unknown(o, commands, key, cmd[i])
		}
		key = next
	}
	if o.help {
		return o.helpText(commands, key, out)
	}
	return o.runBinding(ctx, commands, key, cmd[len(strings.Fields(key)):], in, out, diagnostics)
}

func (o options) runBinding(ctx context.Context, commands remote.Catalog, key string, args []string, in io.Reader, out, diagnostics io.Writer) error {
	b := commands[key]
	if err := o.checkMode(b); err != nil {
		return usage(o, err, commands, key)
	}

	if key == "update" || key == "rollback" {
		o.command = append([]string{key}, args...)
		return o.update(ctx, commands, out)
	}
	params, err := b.Definition.Parse(args)
	if err != nil {
		return usage(o, err, commands, key)
	}
	if err := readTextInput(b.Definition, params, in); err != nil {
		return usage(o, err, commands, key)
	}
	if err := prepareArgs(key, params); err != nil {
		return usage(o, err, commands, key)
	}
	return o.execute(ctx, commands, b, params, in, out, diagnostics)
}

func readTextInput(c ck.Command, params map[string]any, in io.Reader) error {
	for _, f := range c.Fields {
		if !f.Stdin || params[f.Key] != "-" {
			continue
		}
		if in == nil {
			return errors.New("missing standard input")
		}
		data, err := io.ReadAll(io.LimitReader(in, rpckit.MaxMessageSize))
		if err != nil || len(data) >= rpckit.MaxMessageSize || !utf8.Valid(data) {
			return errors.New("expected UTF-8 input under 1 MiB")
		}
		params[f.Key] = string(data)
	}
	return nil
}

func prepareArgs(key string, p map[string]any) error {
	switch key {
	case "image build":
		return buildArgs(p)
	case "image push":
		return pushArgs(p)
	case "operation cleanup":
		age, _ := p["older_than"].(string)
		_, err := operationargs.ParseAge(age)
		return err
	case "operation list", "operation logs", "mail list":
		for _, name := range []string{"before", "after"} {
			if cursor, _ := p[name].(int64); cursor < 0 {
				return fmt.Errorf("--%s must be nonnegative", name)
			}
		}
		if limit, _ := p["limit"].(int); limit < 0 {
			return errors.New("--limit must be nonnegative")
		}
	}
	return nil
}

func (o options) update(ctx context.Context, commands remote.Catalog, out io.Writer) error {
	req, err := local.UpdateRequest(o.command)
	if err != nil {
		return usage(o, err, commands, o.command[0])
	}
	c, err := o.loadConfig(true)
	if err != nil {
		return err
	}
	return local.Update(ctx, c, o.config, req, o.machine, out)
}

func (o options) execute(ctx context.Context, commands remote.Catalog, b remote.Binding, p map[string]any, in io.Reader, out, diagnostics io.Writer) error {
	if b.Definition.Path == "tui" {
		return o.runTUI(ctx, commands, in, out)
	}
	if err := o.checkJSON(commands, b, p); err != nil {
		return err
	}
	switch b.Definition.Path {
	case "version":
		if o.machine {
			return json.NewEncoder(out).Encode(struct {
				Version string `json:"version"`
				version.Build
			}{version.Version, version.Current()})
		}
		_, err := fmt.Fprintln(out, version.Current().Display(version.Version))
		return err
	case "module.link", "module.unlink":
		return local.Program(b.Definition.Path, p, o.machine, out)
	case "completion.bash":
		return o.helpText(commands, "completion bash", out)
	}
	path := b.Definition.Path
	if b.Definition.Model == "local" && isAccessCommand(path) {
		return o.access(ctx, path, p, in, out, diagnostics)
	}
	c, err := o.loadConfig(b.Definition.Model == "local")
	if err != nil {
		return err
	}
	switch b.Definition.Path {
	case "registry.login":
		if err := registryInput(p, in, diagnostics); err != nil {
			return err
		}
	case "module.config.get", "module.config.set", "module.config.validate", "module.config.edit":
		return local.ModuleConfig(ctx, c.BaseDir, path, p, o.machine, in, out, diagnostics)
	case "daemon.logs":
		err := local.Logs(ctx, c, p, o.machine, out)
		if errors.Is(err, local.ErrLogFilter) {
			return usage(o, err, commands, "daemon logs")
		}
		return err
	case "thread.watch", "thread.attach":
		if path == "thread.watch" {
			in = nil
		}
		runID, _ := p["run_id"].(string)
		return threadStream(ctx, c, p["id"].(string), runID, in, out, o.machine)
	case "iteration.attach":
		return attach(ctx, c, p["id"].(string), "", in, out)
	}
	if b.Definition.Model == "local" {
		return local.Run(ctx, c, o.config, strings.Split(b.Definition.Path, "."), o.machine, out)
	}
	o.traceCall(b, diagnostics)
	run := b.Run
	if o.workspace || p["environment"] != nil {
		run = b.RunSDK
	}
	err = run(ctx, c, p, remote.Options{Machine: o.machine, Watch: o.watch, Detach: o.detach, Verbose: o.verbose, Debug: o.debug}, in, out, diagnostics)
	if rpc, ok := err.(*rpckit.Error); ok && rpc.Code == -32602 {
		return usage(o, errors.New("invalid command parameters"), commands, strings.ReplaceAll(b.Definition.Path, ".", " "))
	}
	return err
}

func (o options) traceCall(b remote.Binding, diagnostics io.Writer) {
	if !o.machine && (o.verbose || o.debug) {
		fmt.Fprintln(diagnostics, "Calling", b.Definition.Path)
		if o.debug && (strings.HasPrefix(b.Method, "core.") || strings.HasPrefix(b.Method, "daemon.")) {
			fmt.Fprintln(diagnostics, "RPC method:", b.Method)
		}
	}
}

func known(commands remote.Catalog, group string) bool {
	for key := range commands {
		if key == group || strings.HasPrefix(key, group+" ") {
			return true
		}
	}
	return false
}

func suggestion(commands remote.Catalog, group, name string) string {
	for _, key := range commands.Paths() {
		first, last, _ := strings.Cut(key, " ")
		if group == "" && ck.CloseName(name, first) {
			return first
		}
		if group == first && ck.CloseName(name, last) {
			return key
		}
	}
	return ""
}

func (o options) checkMode(b remote.Binding) error {
	if o.detach && b.Definition.Model != "operation" {
		return errors.New("command does not support --detach")
	}
	if o.watch && !b.Definition.Watchable {
		return errors.New("command does not support --watch")
	}
	return nil
}

func (o options) checkJSON(commands remote.Catalog, b remote.Binding, p map[string]any) error {
	if o.machine {
		switch b.Definition.Path {
		case "module.install":
			if p["approved"] == nil {
				return usage(o, errors.New("module install requires --approved with --json"), commands, "module install")
			}
		case "iteration.attach", "thread.attach":
			return usage(o, errors.New("attach does not support --json"), commands, strings.ReplaceAll(b.Definition.Path, ".", " "))
		}
	}
	return nil
}
