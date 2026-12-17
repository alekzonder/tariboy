// Package cli routes offline, local lifecycle and remote operator commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/local"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/version"
)

type options struct {
	config, command      []string
	machine, watch, help bool
}

func parse(args []string) (options, error) {
	var o options
	var filtered []string
optionsLoop:
	for i, arg := range args {
		switch arg {
		case "--json":
			o.machine = true
		case "--watch":
			o.watch = true
		case "--help", "-h":
			o.help = true
		case "--version":
			if len(filtered) > 0 || i != len(args)-1 {
				return o, errors.New("--version must be a top-level option")
			}
			filtered = append(filtered, "version")
		case "--":
			filtered = append(filtered, args[i:]...)
			break optionsLoop
		default:
			filtered = append(filtered, arg)
		}
	}
	var err error
	o.config, o.command, err = config.Split(filtered)
	return o, err
}

func Run(ctx context.Context, args []string, in io.Reader, out, diagnostics io.Writer) error {
	o, err := parse(args)
	if err != nil {
		return err
	}
	cmd := o.command
	switch {
	case o.help || len(cmd) == 0:
		return help(cmd, out)
	case cmd[0] == "help":
		return help(cmd[1:], out)
	case cmd[0] == "version" && len(cmd) == 1:
		if o.machine {
			return json.NewEncoder(out).Encode(map[string]string{"version": version.Version})
		}
		_, err := fmt.Fprintln(out, version.Version)
		return err
	case cmd[0] == "completion":
		return completion(cmd[1:], out)
	}
	c, err := config.Load(o.config)
	if err != nil {
		return err
	}
	if isLocal(cmd) {
		if o.watch {
			return errors.New("local commands do not support --watch")
		}
		return local.Run(ctx, c, o.config, cmd, o.machine, out)
	}
	if len(cmd) >= 2 && cmd[0] == "iteration" && cmd[1] == "attach" {
		if len(cmd) != 3 || o.machine || o.watch {
			return errors.New("usage: tariboy iteration attach ID")
		}
		return attach(ctx, c, cmd[2], in, out)
	}
	return remote.Run(ctx, c, cmd, o.machine, o.watch, in, out, diagnostics)
}

var localPaths = []string{"version", "help", "update", "rollback", "completion bash", "daemon start", "daemon stop", "daemon status", "daemon restart", "daemon logs", "paths", "doctor", "config show", "config validate"}

func isLocal(cmd []string) bool {
	switch cmd[0] {
	case "update", "rollback", "_install", "paths", "doctor", "config":
		return true
	case "daemon":
		return len(cmd) < 2 || cmd[1] != "usage"
	}
	return false
}
func help(path []string, w io.Writer) error {
	if len(path) == 0 {
		fmt.Fprintln(w, "Usage: tariboy [--json] [--watch] [global flags] COMMAND\n\nLocal commands:")
		for _, p := range localPaths {
			fmt.Fprintln(w, " ", p)
		}
		fmt.Fprintln(w, "\nGlobal flags:")
		config.Help(w)
		fmt.Fprintln(w, "\nOperator commands:\n  iteration attach ID  (Ctrl+] to detach)")
		return remote.Help(nil, w)
	}
	name := strings.Join(path, " ")
	if name == "update" {
		_, err := fmt.Fprintln(w, "tariboy update [latest|VERSION] [--cleanup [--keep N]]\nInstall a next server release. Keep 5 releases by default with --cleanup.")
		return err
	}
	if name == "iteration" {
		fmt.Fprintln(w, "  iteration attach ID  (Ctrl+] to detach)")
	}
	if name == "iteration attach" {
		_, err := fmt.Fprintln(w, "tariboy iteration attach ID  (Ctrl+] to detach)")
		return err
	}
	printed := false
	for _, p := range localPaths {
		if name == p || strings.HasPrefix(p, name+" ") {
			fmt.Fprintln(w, "tariboy", p)
			printed = true
		}
	}
	if printed && name != "daemon" {
		return nil
	}
	return remote.Help(path, w)
}
func completion(args []string, out io.Writer) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "bash" {
		return errors.New("usage: tariboy completion [bash]")
	}
	paths := append(slices.Clone(localPaths), remote.Paths()...)
	paths = append(paths, "iteration attach")
	_, err := fmt.Fprintf(out, `_tariboy() {
    local cur="${COMP_WORDS[COMP_CWORD]}" path words=""
    for path in %s; do
        if ((COMP_CWORD == 1)); then words+=" ${path%%%% *}"
        elif ((COMP_CWORD == 2)) && [[ $path == "${COMP_WORDS[1]} "* ]]; then words+=" ${path#* }"
        fi
    done
    COMPREPLY=( $(compgen -W "$words" -- "$cur" | sort -u) )
}
complete -F _tariboy tariboy
`, "'"+strings.Join(paths, "' '")+"'")
	return err
}
