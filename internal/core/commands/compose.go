package commands

import (
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/composecmd"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// composeVerbs describes each `tariboy compose VERB`. The verbs run in the CLI
// process: they read a compose file next to the operator and drive the daemon
// API, and `up` starts the daemon first.
var composeVerbs = map[string]struct {
	summary string
	args    []registry.Arg
}{
	"up":      {summary: "Build, create and start the file's images, task queues, agents and groups phase by phase; start the daemon first; --dry-run prints the plan"},
	"down":    {summary: "Remove the file's agents and groups; --volumes also deletes their data"},
	"start":   {summary: "Start the file's agents, or the named agents and groups", args: composeMembers()},
	"stop":    {summary: "Stop the file's agents, or the named agents and groups", args: composeMembers()},
	"restart": {summary: "Restart the file's agents, or the named agents and groups", args: composeMembers()},
	"kill":    {summary: "Kill the current iteration of the file's agents, or the named agents and groups", args: composeMembers()},
	"rm":      {summary: "Remove the file's stopped agents, or the named agents and groups", args: composeMembers()},
	"logs":    {summary: "Print recent events of the file's agents, or the named agents and groups", args: composeMembers()},
	"exec": {summary: "Run an iteration of one of the file's agents now, with an optional prompt", args: []registry.Arg{
		{Name: "member", Type: registry.String, Required: true, Help: "agent in the compose file"},
		{Name: "prompt", Type: registry.String, Repeatable: true, Rest: true, Help: "one-shot prompt; the words are joined by spaces"},
	}},
	"ps":       {summary: "List the file's agents and their live state"},
	"status":   {summary: "Compare the file with the daemon and report drift"},
	"build":    {summary: "Build the file's Stores, workflows and images"},
	"validate": {summary: "Check the file's schema, references, local paths and tariboy version range; --archive checks a compose archive offline; --daemon also checks the daemon"},
	"pack":     {summary: "Build the file's workflows and images, then write the file and their archives to one compose archive (-o FILE)"},
	"unpack": {summary: "Check a compose archive, then import its images and workflows without network and apply the file; --dry-run prints the plan", args: []registry.Arg{
		{Name: "path", Type: registry.String, Help: "compose archive file (or --archive)"},
	}},
	"archive": {summary: "Deprecated alias of pack; removed in the next release"},
	"import":  {summary: "Deprecated alias of unpack --archive FILE; removed in the next release"},
}

func composeMembers() []registry.Arg {
	return []registry.Arg{{Name: "members", Type: registry.String, Repeatable: true, Rest: true, Help: "agent or group names (default: every agent in the file)"}}
}

// composeFlags are accepted by every verb, as they always were; each flag
// names the verb that reads it.
func composeFlags() []registry.Arg {
	return []registry.Arg{
		{Name: "file", Flag: "file", Short: "f", Type: registry.String, Help: "compose file (default: " + composecmd.DefaultFile + ", else " + composecmd.LegacyFile + ", in the current directory)"},
		{Name: "no_start", Flag: "no-start", Type: registry.Bool, Help: "up: do not start the daemon (also TARIBOY_NO_AUTOSTART)"},
		{Name: "dry_run", Flag: "dry-run", Type: registry.Bool, Help: "up, unpack: print the plan by phase; build nothing and change nothing"},
		{Name: "volumes", Flag: "volumes", Short: "v", Type: registry.Bool, Help: "down: also delete agent data and group shared dirs"},
		{Name: "tail", Flag: "tail", Type: registry.Int, Default: composecmd.DefaultTail, Help: "logs: events per agent"},
		{Name: "output", Flag: "output", Short: "o", Type: registry.String, Help: "pack: archive file to create (required)"},
		{Name: "no_build", Flag: "no-build", Type: registry.Bool, Help: "pack: take the images and workflows already built"},
		{Name: "archive", Flag: "archive", Type: registry.String, Help: "unpack: archive file; validate: check this compose archive instead of a file"},
		{Name: "yes", Flag: "yes", Type: registry.Bool, Help: "unpack: apply without asking"},
		{Name: "daemon", Flag: "daemon", Type: registry.Bool, Help: "validate: check the daemon version and any modules required by the archive (read-only)"},
	}
}

func composeCommands(local func(string) dispatch.HandlerFunc) []dispatch.Command {
	out := make([]dispatch.Command, 0, len(composecmd.Verbs))
	for _, verb := range composecmd.Verbs {
		spec := composeVerbs[verb]
		out = append(out, dispatch.Command{
			Path: "compose." + verb, Summary: spec.summary,
			Args:  append(append([]registry.Arg{}, spec.args...), composeFlags()...),
			Local: local(verb),
		})
	}
	return out
}

func composeCLIOnly(*dispatch.Ctx, registry.Request) (any, error) {
	return nil, api.UserError{Code: "cli_only", Msg: "compose commands run only in the tariboy CLI"}
}
