package cli

import (
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/local"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

// Builtins combines the generated wire catalog with client-side commands.
func Builtins(data []byte) remote.Catalog {
	commands := remote.Builtins(data)
	imageCommands(commands)
	login := commands["registry login"]
	login.Definition.Fields = append(login.Definition.Fields, ck.Field{Key: "password_stdin", Name: "password-stdin", Type: "bool", Help: "Read a password or token from stdin with --username"})
	commands["registry login"] = login
	add := func(c ck.Command, err error) {
		if err != nil {
			panic(err)
		}
		key := strings.ReplaceAll(c.Path, ".", " ")
		if _, dup := commands[key]; dup {
			panic("duplicate command " + key)
		}
		commands[key] = remote.Binding{Definition: c}
	}
	add(local.UpdateCommand, nil)
	add(ck.Define[struct{}]("tui", ck.Stream(), ck.Summary("Open the interactive operator workspace"), ck.Description("Browse threads and agents. Press Ctrl+K for workspace sections, F2 for actions and Ctrl+C to exit. Requires a terminal without --json."), ck.Examples("tariboy tui", "tariboy --context team tui")))
	accessCommands(add)
	moduleConfigCommands(add)
	type programArgs struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	program := ck.Arg("name").Required().Help("Declared program name")
	add(ck.Define[programArgs]("module.link", ck.Local(), ck.Summary("Link a trusted module program in ~/.local/bin"), ck.Description("Copy the program from a local package. An existing command must be managed by the same module."), ck.Arg("path").Required().Help("Local package directory"), program, ck.Examples("tariboy module link ./sample tsample")))
	add(ck.Define[programArgs]("module.unlink", ck.Local(), ck.Summary("Remove a linked module program"), ck.Description("Remove only an unchanged local link and its private copy."), program, ck.Examples("tariboy module unlink tsample")))
	for _, cmd := range []struct{ path, summary, description string }{
		{"version", "Print the CLI version", "Works without a daemon or configuration."},
		{"paths", "Show resolved storage and runtime paths", "Use these paths to locate the daemon socket, status file and logs."},
		{"doctor", "Check local setup", "Check daemon status, credentials and helper executables."},
		{"daemon.start", "Start the local daemon", "Launch with the selected configuration."},
		{"daemon.stop", "Stop the local daemon", "Active iterations can continue under their shims."},
		{"daemon.restart", "Restart the local daemon", "Use the selected configuration when restarting."},
		{"daemon.status", "Check the local daemon", "Show running state and available process information."},
		{"config.show", "Show resolved settings", "Include environment and command-line overrides."},
		{"config.validate", "Check configuration", "Validate settings and configured credential files."},
		{"rollback", "Activate the previous release", "Restore the previous running or stopped state."},
		{"completion.bash", "Print Bash completion", "Source the output in Bash to complete built-in commands and flags."},
	} {
		add(ck.Define[struct{}](cmd.path, ck.Local(), ck.Summary(cmd.summary), ck.Description(cmd.description), ck.Examples("tariboy "+strings.ReplaceAll(cmd.path, ".", " "))))
	}
	type attachParams struct {
		ID string `json:"id"`
	}
	type threadAttachParams struct {
		ID    string `json:"id"`
		RunID string `json:"run_id,omitempty"`
	}
	add(ck.Define[threadAttachParams]("thread.attach", ck.Stream(), ck.Summary("Chat with a session or attach to a tmux thread"), ck.Description("Use --run-id RUN to attach to tmux and Ctrl+] to detach. In a session use /respond REQUEST CHOICE, /cancel or /exit."), ck.Arg("id").Required().Help("Thread ID"), ck.Flag("run_id").Help("Expected tmux run ID"), ck.Examples("tariboy thread attach ID")))
	add(ck.Define[attachParams]("thread.watch", ck.Stream(), ck.Summary("Observe a thread"), ck.Description("Stream ordered events without sending input. Use --json for JSON Lines."), ck.Arg("id").Required().Help("Thread ID"), ck.Examples("tariboy thread watch ID")))
	add(ck.Define[attachParams]("iteration.attach", ck.Stream(), ck.Summary("Attach to an iteration terminal"), ck.Description("Press Ctrl+] to detach. Requires a terminal without --json."), ck.Arg("id").Required().Help("Iteration ID"), ck.Examples("tariboy iteration attach 42")))
	type followParams struct {
		ID int64 `json:"id"`
	}
	add(ck.Define[followParams]("operation.follow", ck.Stream(), ck.Summary("Follow an operation to completion"), ck.Description("Show the current stage, new events and final result. Ctrl+C stops observing and leaves the operation running. Use --json for JSON Lines."), ck.Arg("id").Required().Help("Operation ID"), ck.Examples("tariboy operation follow 42")))
	type logParams struct {
		Follow    bool   `json:"follow"`
		Tail      int    `json:"tail"`
		Level     string `json:"level"`
		Component string `json:"component"`
		Operation int64  `json:"operation"`
		Request   string `json:"request"`
		Since     string `json:"since"`
	}
	add(ck.Define[logParams]("daemon.logs", ck.Local(), ck.Summary("Read local daemon logs"), ck.Description("Read retained logs even while the daemon is stopped."), ck.Examples("tariboy daemon logs --tail 20 --follow"),
		ck.Flag("follow").Help("Continue reading new records"),
		ck.Flag("tail").Help("Last 1–10000 matching records, 0 for all").Default(0),
		ck.Flag("level").Help("Minimum severity").Enum("debug", "info", "warn", "error").Default("debug"),
		ck.Flag("component").Help("Component name"), ck.Flag("operation").Help("Positive operation ID"), ck.Flag("request").Help("Request ID"), ck.Flag("since").Help("RFC3339 timestamp or positive duration such as 30m")))
	flags := config.Flags()
	for _, b := range commands {
		for _, f := range b.Definition.Fields {
			if flags.Lookup(f.Name) != nil || f.Name == "context" || f.Name == "version" {
				panic("reserved flag " + f.Name)
			}
		}
	}
	return commands
}

func moduleConfigCommands(add func(ck.Command, error)) {
	type args struct {
		Name  string `json:"name"`
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	name := ck.Arg("name").Required().Help("Installed local module")
	for _, cmd := range []struct{ action, summary string }{
		{"get", "Show effective settings with secrets hidden"},
		{"validate", "Check the local configuration against the installed schema"},
		{"edit", "Repair settings or enter secrets with the local editor"},
	} {
		add(ck.Define[args]("module.config."+cmd.action, ck.Local(), ck.Summary(cmd.summary), ck.Description("Works offline with disabled modules. Restart the module to apply changes."), name, ck.Examples("tariboy module config "+cmd.action+" sample")))
	}
	add(ck.Define[args]("module.config.set", ck.Local(), ck.Summary("Set one non-secret module setting"), ck.Description("Use edit for secret values. Restart the module to apply changes."), name, ck.Arg("key").Required().Help("Dotted setting name"), ck.Arg("value").Required().Help("New non-secret value"), ck.Examples("tariboy module config set sample server.port 8080")))
}
