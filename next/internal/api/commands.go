package api

import (
	"strings"

	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

func define[P any](path, summary, args, watch string) (ck.Command, error) {
	opts := []ck.Option{ck.Summary(summary)}
	if cols := listColumns[path]; cols != nil {
		opts = append(opts, ck.WithOutput(ck.Output{Columns: cols}))
	}
	switch path {
	case "image.build", "image.push", "image.pull", "module.install", "module.uninstall":
		opts = append(opts, ck.Background())
	}
	if watch != "" {
		opts = append(opts, ck.Watchable())
	}
	example := "tariboy " + strings.ReplaceAll(path, ".", " ")
	for _, key := range strings.Fields(args) {
		help, value := argument(path, key)
		p := ck.Arg(key).Help(help)
		if key == "stream" {
			p = p.Enum("stdout", "stderr", "shim", "core")
		} else {
			p = p.Required()
		}
		opts = append(opts, p)
		example += " " + value
	}
	desc, suffix, related, flags := details(path)
	opts = append(opts, ck.Description(desc), ck.Examples(example+suffix), ck.Related(related))
	return ck.Define[P](path, append(opts, flags...)...)
}

func argument(path, key string) (string, string) {
	switch key {
	case "host":
		return "Registry hostname with optional port", "ghcr.io"
	case "permission":
		return "Pending permission ID", "REQUEST"
	case "choice":
		return "Exact choice offered by the harness", "CHOICE"
	case "name":
		if path == "harness.inspect" {
			return "Built-in harness", "codex"
		}
		if strings.HasPrefix(path, "module.") {
			return "Installed module name", "sample"
		}
		return "Agent name", "worker"
	case "id":
		if strings.HasPrefix(path, "thread.") || path == "library.image.from-thread" {
			return "Thread ID", "ID"
		}
		if strings.HasPrefix(path, "operation.") {
			return "Operation ID from operation list", "42"
		}
		if strings.HasPrefix(path, "mail.") {
			return "Letter ID", "42"
		}
		return "Iteration ID from iteration list", "ITERATION_ID"
	case "target":
		return "Registry repository with an explicit destination tag", "ghcr.io/team/basic:latest"
	case "ref":
		if path == "image.pull" {
			return "Registry repository with tag or digest", "ghcr.io/team/basic:latest"
		}
		return "Image name, tag or digest", "basic:latest"
	case "source":
		return "Directory containing Tariboyfile.yaml", "."
	case "path":
		return "Directory containing the module package", "./sample"
	case "cols":
		return "Terminal width in columns", "120"
	case "rows":
		return "Terminal height in rows", "40"
	case "stream":
		return "Read a single raw stream", "stderr"
	case "to":
		return "Recipient name or JSON array of names", "worker"
	case "text":
		if path == "thread.send" || path == "iteration.send" {
			return "Message to the harness", "'Check the build'"
		}
		return "Letter body", "'Check the build'"
	}
	panic("missing argument description: " + key)
}

func details(path string) (desc, suffix, related string, flags []ck.Option) {
	switch path {
	case "registry.login":
		return "Enter the username and password or token when prompted. Use --username and --password-stdin for automation.", " --username operator", "registry.logout", []ck.Option{ck.Flag("username").Help("Registry username")}
	case "registry.logout":
		return "Remove the saved login on the selected daemon. Local images remain available.", "", "registry.login", nil
	}
	return commandDetails(path)
}

func commandDetails(path string) (desc, suffix, related string, flags []ck.Option) {
	if strings.HasPrefix(path, "library.") || path == "thread.configure" || path == "thread.environment" {
		return libraryDetails(path)
	}
	switch path {
	case "iteration.send-keys", "thread.send-keys":
		suffix = ` --items '[{"text":"Enter"},{"key":"Enter"}]'`
		flags = []ck.Option{ck.Flag("items").Required().Help("JSON array of 1 to 256 items totaling at most 64 KiB")}
		if path == "thread.send-keys" {
			suffix += " --run-id RUN"
			flags = append(flags, ck.Flag("run_id").Required().Help("Active tmux run ID"))
		}
		return "Use exactly one text or key per item. No automatic Enter. Never replay uncertain input.", suffix, strings.Split(path, ".")[0] + ".screen", flags
	case "thread.screen", "thread.resize":
		return "Use the active run ID from thread get. Resize requires an attached terminal.", " --run-id RUN", "thread.attach", []ck.Option{ck.Flag("run_id").Required().Help("Active tmux run ID")}
	case "harness.inspect":
		return "Discover settings without a prompt. Suggestions do not guarantee provider access.", " --mode session --model MODEL", "harness.list", []ck.Option{
			ck.Flag("mode").Enum("session", "exec", "tmux").Help("Execution mode (default session)"),
			ck.Flag("model").Help("Model identifier for effort suggestions"),
			ck.Flag("cwd").Help("Project directory (default current directory)"),
			ck.Flag("refresh").Help("Bypass the five-minute cache")}
	case "iteration.start":
		return "Start one run and return its ID for subsequent inspection.", "", "iteration.status", []ck.Option{environmentFlag, ck.Flag("prompt").Help("Instructions for this run only"), ck.Flag("expected_thread_id").Help("Start only if this is the current persistent thread")}
	case "operation.list":
		return "Read newest operations first. Request older records with --before.", " --limit 10", "operation.inspect", []ck.Option{ck.Flag("before").Help("Return IDs below this ID"), ck.Flag("limit").Help("Maximum records per page, up to 256")}
	case "operation.logs":
		return "Read retained events in sequence order. Use --debug for diagnostic events.", " --debug", "operation.follow", []ck.Option{ck.Flag("after").Help("Read events after this sequence number"), ck.Flag("limit").Help("Maximum records per page, up to 256")}
	case "operation.cancel":
		return "Request a cooperative stop. A result already published remains successful.", "", "operation.inspect", nil
	case "operation.cleanup":
		return "Expire completed logs and history according to retention settings. Active operations are protected.", " --dry-run --older-than 7d", "operation.list", []ck.Option{ck.Flag("dry_run").Help("Estimate space to free without deleting anything"), ck.Flag("older_than").Help("Override log age with a positive duration such as 7d or 24h")}
	case "agent.create", "agent.update":
		mode := "Run directly, in tmux or via a native session"
		interactive := "Select tmux (1) or exec (0)"
		image := ck.Flag("image").Help("Image reference to pin")
		harness := ck.Flag("harness").Enum("claude", "codex", "cursor", "opencode", "stub").Help("Program used to run iterations")
		desc, suffix = "Save settings for the next run. Restore incompatible persistent settings or explicitly reset the session. Use --prompt '' to clear instructions or --capability [] to revoke grants immediately.", " --effort low"
		if path == "agent.create" {
			mode = "Default to session when supported, otherwise exec"
			interactive = "Select tmux (1) or leave the mode unchanged (0)"
			image, harness = image.Required(), harness.Required()
			desc, suffix = "All image capabilities are granted by default. Reusing a removed name permanently clears any remaining agent data.", " --image basic --harness stub --permission-mode default"
		}
		return desc, suffix, "agent.assign", []ck.Option{
			image, harness,
			ck.Flag("cwd").Help("Absolute working directory"),
			ck.Flag("model").Help("Model identifier for the harness"),
			ck.Flag("effort").Help("Reasoning effort for the harness"),
			ck.Flag("prompt").Help("Additional agent instructions"),
			ck.Flag("execution_mode").Enum("exec", "tmux", "session").Help(mode),
			ck.Flag("session_policy").Enum("fresh", "persistent").Help("New context per run (default) or resume the previous session"),
			ck.Flag("permission_mode").Help("Permission policy (new agents use auto-review or deny when supported, default uses native settings)"),
			ck.Flag("interactive").NumericBool().Help(interactive),
			ck.Flag("interval_seconds").Help("Delay between iterations in seconds"),
			ck.Flag("timeout_seconds").Help("Iteration time limit in seconds"),
			ck.Flag("capabilities").Name("capability").Help("Grant a capability, repeat for more")}
	case "image.pull":
		return "Download and verify the image on the daemon host before updating local references.", "", "image.list", []ck.Option{ck.Flag("replace_digest").Help("Require the current local tag digest, or an empty string for a new tag")}
	case "image.build":
		return "Read the source when execution starts and publish an immutable image. With --detach keep the directory available and unchanged until completion.", " --name basic -t latest", "image.inspect", []ck.Option{
			ck.Flag("library_ref").Help("Verified Library reference as JSON. Use library as source and one explicit tag"), ck.Flag("replace_digest").Help("Current tag digest to replace for a Library build"), ck.Flag("name").Required().Short("n").Help("Name of the resulting image"),
			ck.Flag("no_cache").Help("Rebuild local sources without the build cache"),
			ck.Flag("tags").Name("tag").Short("t").Help("Image tag, repeat for more")}
	case "agent.activity":
		return "Pass the next cursor to --after until it is empty. A changed revision invalidates subsequent pages.", " --watch", "agent.list", []ck.Option{ck.Flag("after").Help("Previous page cursor")}
	case "agent.list", "iteration.list":
		return "Continue from the last item of the previous page with --after.", " --watch", strings.Split(path, ".")[0] + ".get", []ck.Option{ck.Flag("after").Help("Page cursor from the last item")}
	case "mail.send":
		return "Send as the operator. A notice does not require a reply.", " --notice", "mail.list", []ck.Option{ck.Flag("subject").Help("Subject line"), ck.Flag("notice").Help("Send a notice instead of a request"), ck.Flag("deadline").Help("Reply deadline in RFC 3339 format"), ck.Flag("key").Help("Idempotency key")}
	case "mail.list":
		return "Filter the operator mailbox by direction or thread.", " --sent", "mail.read", []ck.Option{ck.Flag("after").Help("Start after this letter ID"), ck.Flag("thread").Help("Thread ID"), ck.Flag("sent").Help("Show outgoing letters")}
	case "module.install":
		return "Review the package and approve its exact permissions before installation.", "", "module.preview", []ck.Option{ck.Flag("approved").Help("Exact permissions as JSON. Required with --json. Otherwise prompt for approval.")}
	case "module.uninstall":
		return "By default the module data remains available for reinstallation.", "", "module.list", []ck.Option{ck.Flag("purge").Help("Permanently delete module data")}
	case "transcript":
		return "Select --agent with --iteration, or --thread. Output may contain secrets.", " --agent worker --iteration ITERATION_ID", "daemon.usage", []ck.Option{
			ck.Flag("agent").Help("Agent name"), ck.Flag("iteration").Help("Iteration ID"),
			ck.Flag("thread").Help("Thread ID"), ck.Flag("after").Help("Previous page cursor"),
			ck.Flag("raw").Help("Include stored request and response bodies as base64")}
	case "daemon.usage":
		return "Query the daemon's AI proxy accounting records.", " --agent worker", "agent.list", []ck.Option{ck.Flag("agent").Help("Filter by agent name"), ck.Flag("iteration").Help("Filter by iteration ID"), ck.Flag("thread").Help("Select a thread instead of agent usage")}
	}
	return threadDetails(path)
}

func threadDetails(path string) (desc, suffix, related string, flags []ck.Option) {
	scope := ck.Flag("scope").Enum("active", "archived", "all").Help("Threads to include (default active, archived sorts by archive time)")
	query := ck.Flag("query").Help("Substring in title or native title")
	switch path {
	case "thread.start":
		return "Explicitly launch or restart a standalone exec or tmux process.", " --prompt 'Check the build'", "thread.output", []ck.Option{ck.Flag("prompt").Required().Help("Input for this process")}
	case "thread.fork":
		return "Create an independent native session. An agent fork starts one iteration and requires a prompt. Omit the prompt for a standalone fork.", "", "thread.get", []ck.Option{ck.Flag("prompt").Help("Instructions for the new agent iteration")}
	case "thread.create", "thread.update":
		h, c := ck.Flag("harness").Help("Harness name"), ck.Flag("cwd").Help("Working directory")
		suffix = " --model MODEL"
		if path == "thread.create" {
			h, c = h.Required(), c.Required()
			suffix = " --harness codex --cwd ."
			flags = append(flags, ck.Flag("execution_mode").Enum("session", "exec", "tmux").Help("Execution mode (default session)"), environmentFlag)
		}
		return "Register settings without sending a message. Unload before changing active harness settings.", suffix, "thread.get", append(flags, h, c, ck.Flag("title").Help("Conversation title"), ck.Flag("model").Help("Model identifier"), ck.Flag("effort").Help("Reasoning effort"), ck.Flag("permission_mode").Help("Permission policy (new threads use ask when supported, default uses native settings)"), ck.Flag("harness_options").Help("Harness-specific settings as a JSON object"))
	case "thread.send":
		return "Supply run and request IDs to steer a session, or the run ID for live tmux. Use iteration start for a current persistent agent thread or thread fork for a past session. Never replay uncertain input.", "", "thread.get", []ck.Option{environmentFlag, ck.Flag("run_id").Help("Expected active run ID"), ck.Flag("request_id").Help("Expected active request ID"), ck.Flag("client_request_id").Help("Match the reply to its live user event (up to 128 bytes). Reusing an ID sends again.")}
	case "thread.cancel":
		return "Interrupt the current request and close pending approvals. Supply both IDs to guard against a changed turn.", "", "thread.get", []ck.Option{ck.Flag("run_id").Help("Expected run ID"), ck.Flag("request_id").Help("Expected active request ID")}
	case "thread.history-page":
		return "Read the newest 50 events or fewer. Pass the next cursor for the preceding page.", "", "thread.history", []ck.Option{ck.Flag("run_id").Help("Expected active run ID"), ck.Flag("cursor").Help("Next cursor from the previous page")}
	case "thread.history":
		return "Reading native history may resume an unloaded session.", "", "thread.get", []ck.Option{ck.Flag("run_id").Help("Read only from this active run without resuming")}
	case "thread.page":
		return "Read stored conversation summaries by recent activity. An anchor selects rows on both sides and overrides the offset.", " --limit 20", "thread.get", []ck.Option{
			ck.Flag("limit").Help("Rows per page or per side of an anchor (default 20, maximum 40)"),
			ck.Flag("offset").Help("Number of rows to skip"),
			scope, query,
			ck.Flag("anchor_time").Help("Exact updated_at (archived_at for archived scope) of the anchor"),
			ck.Flag("anchor_id").Help("Thread ID paired with the anchor time"),
			ck.Flag("inclusive").Help("Count a matching anchor in the preceding rows")}
	case "thread.list":
		return "Read newest threads first. Pass the last ID to --before until the page is empty.", " --agent worker", "thread.get", []ck.Option{scope, query, ck.Flag("cwd").Help("Working directory"), ck.Flag("agent").Help("Agent name"), ck.Flag("before").Help("Last thread ID from the previous page")}
	}
	d := descriptions[path]
	return d[0], "", d[1], nil
}

var descriptions = map[string][2]string{
	"operation.inspect":   {"Read the current stage, status, last event sequence and any result or diagnostic.", "operation.follow"},
	"daemon.reindex":      {"Rebuild the proxy request index from transcripts without changing usage totals.", "transcript"},
	"iteration.output":    {"Watch a bounded snapshot of session events and pending permissions, terminal output or the journal. Use history for a completed session.", "iteration.history"},
	"iteration.respond":   {"Use one of the choices under permissions in iteration output. Only the operator can respond.", "iteration.output"},
	"harness.list":        {"Check installed programs and capabilities known before handshake.", "harness.inspect"},
	"iteration.screen":    {"Read private terminal output including bounded scrollback.", "iteration.send-keys"},
	"thread.output":       {"Watch bounded events, terminal output or the journal for a thread.", "thread.logs"},
	"thread.logs":         {"Read the latest process logs. Use iteration logs to select an earlier agent run.", "thread.output"},
	"thread.pending":      {"Read live approval requests across all standalone sessions.", "thread.respond"},
	"thread.get":          {"Check current work, last outcome and pending decisions.", "thread.respond"},
	"thread.respond":      {"Use one of the choices shown by thread get. Only the operator can respond.", "thread.get"},
	"thread.archive":      {"Hide an idle thread from active lists while retaining its session.", "thread.restore"},
	"thread.restore":      {"Return an archived thread to active lists.", "thread.archive"},
	"thread.unload":       {"Release an idle process while retaining its native binding.", "thread.get"},
	"thread.remove":       {"Retire an idle conversation without deleting project or harness files.", "thread.list"},
	"agent.session.reset": {"Requires an idle agent with persistent policy or a saved session. The next run sends full instructions. Enable scheduling again with agent start.", "agent.start"},
	"iteration.send":      {"Send literal text and one Enter in tmux, or steer an active session turn. No queue or new turn.", "iteration.get"},
	"iteration.history":   {"Check scope before interpreting events. Persistent history can include the entire session.", "iteration.get"},
	"agent.assign":        {"Pin the image for the next run and restore its grants. A different digest pauses persistent resume until you restore the image or reset the session.", "image.list"},
	"agent.get":           {"Inspect the current configuration and pinned image.", "agent.list"},
	"agent.start":         {"Enable the agent until it is stopped. Use iteration start for a single run.", "agent.stop"},
	"agent.stop":          {"Disable scheduling and request cancellation of the current run.", "agent.start"},
	"agent.remove":        {"Permanently delete the agent directory, iterations, logs and proxy usage. Disconnect mail and free the name. External working directories are preserved. Finish active iterations first.", "iteration.list"},
	"iteration.get":       {"Read the recorded state, including completed runs.", "iteration.list"},
	"iteration.status":    {"Query the shim for a running iteration.", "iteration.get"},
	"iteration.cancel":    {"Request termination of the selected run. The agent schedule stays enabled.", "agent.stop"},
	"iteration.resize":    {"Set the dimensions of the running interactive session.", "iteration.attach"},
	"iteration.logs":      {"Merge available streams by UTC receive time. Untimed lines are grouped by source. Scripts expecting process output must request stdout explicitly.", "iteration.list"},
	"image.push":          {"Upload the selected image without changing local tags. The daemon uses its own registry credentials.", "image.inspect"},
	"image.list":          {"Find references in the image store shared with tbox.", "image.inspect"},
	"image.inspect":       {"Show image metadata, including MCP server names and relative commands.", "image.list"},
	"mail.reply":          {"Send a response to the sender of the selected request.", "mail.read"},
	"mail.read":           {"Fetch the body and update the letter's read state.", "mail.list"},
	"module.preview":      {"Review the package manifest and permissions without installing it.", "module.install"},
	"module.list":         {"Check which installed modules are enabled and running.", "module.inspect"},
	"module.inspect":      {"Check the installed manifest, permissions and runtime state.", "module.logs"},
	"module.logs":         {"Read retained output for the selected module.", "module.inspect"},
	"module.enable":       {"Allow the daemon to start the installed provider.", "module.disable"},
	"module.disable":      {"Stop the provider while retaining its package and data.", "module.enable"},
	"module.restart":      {"Restart the provider process and reconnect its services.", "module.logs"},
}

var listColumns = map[string][]ck.Column{
	"agent.list": {
		{Field: "name"}, {Field: "running", Title: "Status", Format: "running"}, {Field: "image"}, {Field: "model"},
		{Field: "execution_mode", Title: "Mode", Verbose: true}, {Field: "session_policy", Title: "Session", Verbose: true}, {Field: "current_thread_id", Title: "Current thread", Verbose: true},
	},
	"iteration.list": {
		{Field: "id"}, {Field: "status"}, {Field: "trigger"}, {Field: "started_at"},
		{Field: "thread_id", Title: "Thread", Verbose: true}, {Field: "ended_at", Verbose: true}, {Field: "error_code", Verbose: true}, {Field: "reason", Verbose: true},
	},
	"image.list": {
		{Field: "name"}, {Field: "tags"}, {Field: "digest"}, {Field: "built_at", Verbose: true},
	},
	"thread.list": {
		{Field: "id"}, {Field: "status"}, {Field: "agent"}, {Field: "execution_mode", Title: "Mode"}, {Field: "harness"}, {Field: "title", Truncate: true},
		{Field: "model", Verbose: true}, {Field: "cwd", Verbose: true}, {Field: "archived_at", Verbose: true},
	},
	"mail.list": {
		{Field: "id"}, {Field: "from"}, {Field: "to"}, {Field: "status"}, {Field: "subject", Truncate: true},
		{Field: "thread", Verbose: true}, {Field: "created", Verbose: true},
	},
	"module.list": {
		{Parent: "manifest", Field: "name"}, {Parent: "manifest", Field: "version"}, {Field: "enabled"}, {Field: "running"},
		{Parent: "manifest", Field: "binary", Verbose: true},
	},
	"operation.list": {
		{Field: "id"}, {Field: "status"}, {Field: "kind"}, {Field: "title", Truncate: true},
		{Field: "stage", Verbose: true}, {Field: "created", Verbose: true}, {Field: "finished", Verbose: true},
	},
}
