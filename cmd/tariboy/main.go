package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/assessmentcli"
	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/cli"
	"github.com/alekzonder/tariboy/internal/compose"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/mailcli"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskcli"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	// Ctrl-C / SIGTERM cancels follow-mode composites (logs -f, channel tail -f)
	// and local verbs (daemon logs -f, compose) so they exit cleanly instead of
	// being hard-killed mid-print.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintln(out, version.Version)
		return 0
	}
	sock := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--version":
			fmt.Fprintln(out, version.Version)
			return 0
		case args[i] == "--socket" && i+1 < len(args):
			i++
			sock = args[i]
		default:
			rest = append(rest, args[i])
		}
	}
	p, err := paths.Resolve(os.Getenv)
	if err != nil {
		fmt.Fprintln(errOut, "tariboy:", err)
		return 2
	}
	if sock == "" {
		sock = p.Socket()
	}
	if argv, ok := tasksArgs(rest); ok {
		return taskcli.Runner{Host: cli.ModuleHost{}}.RunOperator(ctx, argv, sock, out, errOut)
	}
	if argv, ok := mailArgs(rest); ok {
		return mailcli.RunOperator(ctx, argv, sock, out, errOut)
	}
	// tariboy assessment writes only as the agent of TARIBOY_TOOLS_SOCKET;
	// without it ls and show read through the operator socket.
	if argv, ok := clientArgs(rest, "assessment"); ok {
		return assessmentcli.Run(argv, os.Getenv("TARIBOY_TOOLS_SOCKET"), sock, os.Stdin, out, errOut)
	}
	// compose has always accepted its flags before the verb
	// (`compose -f FILE up`); the registry resolves the verb first.
	if len(rest) > 0 && rest[0] == "compose" {
		rest = append([]string{"compose"}, compose.VerbFirst(rest[1:])...)
	}
	local := &cli.Ctx{BaseDir: p.Base, Socket: sock, Version: version.Version}
	reg := cli.BuildRegistry(cli.RegistryHandlers{
		Push:    registryPush,
		Pull:    registryPull,
		Login:   registryLogin,
		Compose: compose.Local,
	})
	// Keep bundled operator commands available for offline help before first install.
	// The tasks.* commands stay hidden here because tariboy tasks runs ttasks.
	registered := registerBundledModules(reg, errOut)
	caller := client.New(sock)
	// Local verbs such as daemon stop must not wait on a wedged daemon.
	if os.Getenv("TARIBOY_MODULES") != "off" && !isCoreCommand(reg, rest) {
		discovery, cancel := context.WithTimeout(ctx, time.Second)
		err := cli.LoadContributions(discovery, reg, caller, os.Stdin, registered...)
		cancel()
		if sock == p.Socket() && client.IsDaemonDown(err) {
			if err := cli.LoadModuleCommands(reg, p.PluginsDir(), registered...); err != nil {
				fmt.Fprintln(errOut, "tariboy: warning:", err)
			}
		}
	}
	return cli.Run(ctx, reg, rest, caller, local, out, errOut)
}

func registerBundledModules(reg *cli.Registry, errOut io.Writer) []string {
	decorators := map[string]func(*cli.Command){
		"tasks":       cli.DecorateWorkflowCLI,
		"assessments": assessmentcli.DecorateMetricsCLI,
	}
	var reserved []string
	for _, decl := range bundled.OperatorDeclarations() {
		reserved = append(reserved, decl.Name)
		m, err := cli.BundledManifest(decl)
		if err == nil {
			err = cli.RegisterModule(reg, m, decorators[m.Name])
		}
		if err != nil {
			fmt.Fprintln(errOut, "tariboy: warning:", err)
		}
	}
	return reserved
}

// tasksArgs reports whether argv's first word is tasks and returns argv
// without it: tariboy tasks is the ttasks client, always in operator mode.
func tasksArgs(argv []string) ([]string, bool) { return clientArgs(argv, "tasks") }

// mailArgs reports whether argv's first word is mail and returns argv
// without it: tariboy mail is the tmail client, always in operator mode.
func mailArgs(argv []string) ([]string, bool) { return clientArgs(argv, "mail") }

// clientArgs reports whether argv's first word is group and returns argv
// without it.
func clientArgs(argv []string, group string) ([]string, bool) {
	for i, a := range argv {
		if strings.HasPrefix(a, "-") || a == "help" {
			continue
		}
		if a != group {
			return nil, false
		}
		return append(slices.Clone(argv[:i]), argv[i+1:]...), true
	}
	return nil, false
}

// A module may add a new verb to an existing group.
func isCoreCommand(reg *cli.Registry, argv []string) bool {
	var path string
	for _, a := range argv {
		if a == "--json" {
			continue
		}
		if strings.HasPrefix(a, "-") || a == "help" {
			break
		}
		if path != "" {
			path += "."
		}
		path += a
		if _, ok := reg.Get(path); ok {
			return true
		}
		if _, ok := reg.Group(path); !ok {
			return false
		}
	}
	return path != ""
}
