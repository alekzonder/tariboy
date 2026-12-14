package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/assessmentcli"
	"github.com/alekzonder/tariboy/internal/cli"
	"github.com/alekzonder/tariboy/internal/compose"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/mailcli"
	"github.com/alekzonder/tariboy/internal/modules/assessments"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskcli"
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
	local := &registry.Ctx{
		Log:       slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelWarn})),
		BaseDir:   p.Base,
		Socket:    sock,
		Version:   version.Version,
		StartedAt: time.Now(),
		// Store stays nil: CLI-local commands touch the filesystem, not the DB.
	}
	reg := commands.BuildRegistryWithTransfers(commands.RegistryHandlers{
		Push:    registryPush,
		Pull:    registryPull,
		Login:   registryLogin,
		Compose: compose.Local,
	})
	// Keep bundled operator commands available for offline help before first install.
	// The tasks.* commands stay hidden here because tariboy tasks runs ttasks.
	if err := registerTasksModule(reg); err != nil {
		fmt.Fprintln(errOut, "tariboy: warning:", err)
	}
	if err := registerAssessmentsModule(reg); err != nil {
		fmt.Fprintln(errOut, "tariboy: warning:", err)
	}
	for _, manifest := range []func(string) (plugins.Manifest, error){plugins.StoresManifest, plugins.ComposeManifest} {
		if err := registerBundledModule(reg, manifest); err != nil {
			fmt.Fprintln(errOut, "tariboy: warning:", err)
		}
	}
	// Discover other modules from disk so help works with the daemon down.
	if os.Getenv("TARIBOY_MODULES") != "off" {
		if err := cli.LoadModuleCommands(reg, p.PluginsDir(), tasksmodule.Name, assessments.Name, "stores", "compose"); err != nil {
			fmt.Fprintln(errOut, "tariboy: warning:", err)
		}
	}
	caller := client.New(sock)
	// Plugin discovery is best-effort so core help and local commands still work
	// while the daemon is down. A contributed command itself necessarily needs
	// the daemon that supplied its schema. A core command skips it: plugins
	// cannot claim a core name, and `daemon stop` must not wait on a wedged
	// daemon.
	if !isCoreCommand(reg, rest) {
		_ = cli.LoadPluginCommands(reg, caller, os.Stdin)
	}
	return cli.Run(ctx, reg, rest, caller, local, out, errOut)
}

// registerTasksModule registers the groups and commands of the tasks module.
func registerTasksModule(reg *registry.Registry) error {
	m, err := plugins.ManifestOf(tasksmodule.ProcessManifest(version.Version))
	if err != nil {
		return err
	}
	return cli.RegisterModule(reg, m, commands.DecorateWorkflowCLI)
}

func registerAssessmentsModule(reg *registry.Registry) error {
	m, err := plugins.ManifestOf(assessments.Manifest(version.Version))
	if err != nil {
		return err
	}
	return cli.RegisterModule(reg, m, assessmentcli.DecorateMetricsCLI)
}

func registerBundledModule(reg *registry.Registry, manifest func(string) (plugins.Manifest, error)) error {
	m, err := manifest(version.Version)
	if err != nil {
		return err
	}
	return cli.RegisterModule(reg, m, nil)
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

// isCoreCommand reports whether argv's first word names a core group or
// command.
func isCoreCommand(reg *registry.Registry, argv []string) bool {
	for _, a := range argv {
		if strings.HasPrefix(a, "-") || a == "help" {
			continue
		}
		_, group := reg.Group(a)
		_, command := reg.Get(a)
		return group || command
	}
	return false
}
