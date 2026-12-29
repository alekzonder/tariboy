# Tariboy core

Use this Go module to run agents in a local application. The host owns the
runtime and controls access to the API. No daemon or product modules are
required. See the [standalone consumer](../scripts/testdata/core-consumer/main.go)
for a complete example.

For a separate application, run
`go get github.com/alekzonder/tariboy/next/core@main` in its Go module.
Build the two helpers from the matching revision. When working inside this
checkout, go.work selects the local libraries.

From the directory containing go.work, use Go 1.26.3 or later and run
`bash scripts/core-consumer-test.sh`. This builds the separate shim and mail
helpers, creates an external module with local source replacements and tests
a two-agent exchange in a temporary directory. To build just the helpers
run `go build -o bin/ ./cmd/tariboy-shim ./cmd/tariboy-mail`.

```go
r, err := core.Open(core.Options{
    BaseDir: dataDir,
    RuntimeDir: socketDir,
    ShimBin: "tariboy-shim",
    MailBin: "tariboy-mail",
})
if err != nil { return err }
defer r.Close()
if err := r.Start(ctx); err != nil { return err }
_, err = r.Images.Build(sourceDir, "local", nil)
if err != nil { return err }
_, err = r.Agents.Create(ctx, core.AgentConfig{
    Name: "bob", Image: "local", Harness: "codex",
})
if err != nil { return err }
it, err := r.Iterations.Start(ctx, "bob")
```

Use absolute data and short private runtime directories. Each helper can
be an absolute path or a command on PATH. Use a fresh data directory.
A missing or empty directory receives a VERSION marker containing 2.
An existing unversioned installation is refused. Back up important files
before manually removing an incompatible directory. Removing the shared
base destroys local images as well as mail, agent and module data.

A created agent can run manually. Agents.Start enables wake on mail and
optional intervals. Agents.Stop disables automatic launches and requests
cancellation. Inspect Iterations.Get, List and Logs to track the outcome.
Shutdown detaches active shims. Reopen with the same paths and call Start
to recover their results and control sockets. Supply a host Environment
containing only values intended for child processes. By default children
inherit the embedding application's environment. On open the runtime
probes the user's login shell once for PATH and falls back to the inherited
PATH. Set `TARIBOY_SHELL_ENV=1` to preserve an already prepared PATH or
provide Options.Environment explicitly. Runtime.HarnessPath returns the
effective PATH for executable discovery. Run only trusted code.

Agent images stay pinned to a verified digest until an explicit assignment
or reference change between iterations. Images.Build and Images.BuildContext
publish local OCI images. Pass true for noCache in BuildContext for a fresh
build. Images.Push(ctx, ref, target) and Images.Pull(ctx, ref) use the
host's registry credentials. Each launch verifies the shared read-only
snapshot even after a tag moves or disappears. Removing an idle agent
deletes its directory and iteration history. Shared snapshots and other
correspondents' mail history survive removal.
Options.RemoveAgent lets the host coordinate file deletion with its own
cleanup. It must call removeFiles and be safe to retry. The name becomes
available after cleanup. External working directories are preserved.

Events.Subscribe gives live hints, with a closed channel on overflow.
Register a durable consumer with Events.Replay before its first change,
drain batches, and call Events.Ack after processing each event. On reset
refresh from the services before acknowledging the new boundary.

Prepare and Finished hooks run while the lifecycle lock is held. Do not
call lifecycle mutations from these callbacks. With the mail grant, launches
assign a batch of letters for `tmail current`. Reading leaves them unhandled.
The agent must reply to requests and acknowledge notices. Automatic
delivery stops at either the unanswered or error limit. Set MailPolicy
from mailkit.DefaultPolicy() to override individual limits. See the [mail reference](../docs/docs/reference/mail.md).

Creation defaults to all image capabilities. Assign and changes to the
image reference replace grants. A change of digest pauses persistent resume.
Restore the original digest or explicitly reset the idle session.

## Optional modules

Only install trusted executables. Each process runs as the host user with
its own working directory and private connection. RPC permissions cannot
isolate processes from the host filesystem or prevent direct OS access.

After Start, use Modules.Preview(ctx, path) to display the manifest. Pass
only the exact approved permissions to Modules.Install. Enable starts the
installed provider. Send operator requests with Services.Call using the
full provider.service.method name and JSON parameters. Use Modules.List,
Inspect, Logs, Restart and Disable to manage providers. Logs retain the
latest 64 KiB for the current supervisor. A failed launch can retry twice.
Inspect enabled and running separately.

Modules.Uninstall(ctx, name, false) keeps local state, including the mailbox
and delivery cursor. Installing the same name resumes that identity. Use
true only for an explicit purge. This removes the data directory, forgets
the delivery position and disconnects the old mailbox. Correspondents
retain their history. Pending requests to and from that address close.

Creation and assignment grant image capabilities by default. A tool requires its qualified name in both the image capabilities and the
agent's Capabilities. Agents.Update and Agents.Patch save changes during a
run for the next launch. Revocations take effect immediately. Check
Agent.SessionConflict() for a setting that prevents persistent resume. Run `ttool list` in the agent environment to
discover available tools, then `ttool sample.measure '{"text":"hello"}'`.
Both use the current iteration's authenticated local socket. The core
checks access again before returning the provider's JSON response.

## Interactive threads

After Start, register an independent conversation in an absolute project
directory. Registration requires no agent, image or daemon. The first Send
starts the shim and native harness.

```go
t, err := r.Threads.Create(ctx, core.ThreadConfig{
    Title: "Project review", Harness: "codex", CWD: project,
})
if err != nil { return err }
if err := r.Threads.Send(ctx, t.ID, "Review the project structure"); err != nil {
    return err
}
batch, err := r.Threads.Watch(ctx, t.ID, "", 0)
```

Send acknowledges adapter delivery. Check Get for current status and
pending permissions. Pass a permission ID and a listed choice to Respond.
Use Cancel to interrupt the current request. A concurrent Send can return
harnesskit.ErrBusy. During generation the shim targets the existing
request when steering is supported. A disconnected caller should check
status and History before deciding whether to resend.

Watch returns one batch. Poll with batch.RunID and batch.Seq to continue.
On Gap refresh Get and native History. Reading an unloaded thread
leaves it unloaded. History can return ErrBusy or ErrUnsupported. Treat events, settings
and history as private. Keep them out of general logs and module APIs.

List accepts an absolute cwd or an empty string for all threads.
Use Threads.ListAgent(ctx, cwd, name) to select one agent.
For bounded reads call Threads.Page with ThreadFilter.Before set to
the last ID of the previous page. Stop on an empty page. Iteration.ThreadID
identifies the conversation. Agent.CurrentThreadID pins a persistent context.
Use Iterations.StartInThread(ctx, name, prompt, expectedID) to guard a new
iteration against a concurrent reset. Threads.Fork(ctx, id, prompt) requires
a native fork and a prompt for an agent, or an empty prompt for standalone
work. The returned thread has a new ID and an optional ParentThreadID.

To start without reusing a persistent conversation, call
`Iterations.StartAgent(ctx, name, prompt, expectedID, nil, true, core.AgentAttachment{})`.
Supply the observed CurrentThreadID for persistent agents and an empty ID
for fresh agents. The previous binding stays in place until the harness
accepts the new request. An uncertain delivery may require a session reset.

For manual session starts or forks with files, upload as a verified operator
through Threads.UploadAttachments. Set ThreadID to `"agent/"+name` and CWD to
the configured directory, leaving it empty for the default workspace.
Pass the authenticated principal and returned batch ID in AgentAttachment
to Iterations.StartAgent or Threads.ForkWithAttachments. Use the batch suffix
as the prompt or append it after two newlines. Reservation pins the staged
files to the resulting thread. To steer a running session, upload using
the live thread ID and directory, then call Threads.SendAttachments with
the observed run and request IDs. Never retry an uncertain delivery blindly.

For standalone exec or tmux, set ThreadConfig.ExecutionMode and use
Threads.Start(ctx, id, prompt) for each process. Use Threads.SendRequest
with the active RunID for tmux input. Agent session input requires both
RunID and RequestID. Use iteration IDs to retrieve older runs.

Only standalone threads support Update, Unload and Remove. Update
takes the complete Config from Get with your changes. Unload before changing
harness settings. A bound session keeps its harness and directory. On
confirmed session loss create a separate thread. Remove requires idle work
and leaves the project, harness data and proxy audit intact.

Options.ThreadIdleTimeout defaults to 15 minutes. PrepareThread can supply a
private proxy base URL ending in /v1. FinishedThread receives the exact run
to release. Active checks a lease during recovery. Hooks can run concurrently
for different threads and must honor cancellation.

## Terminal iterations

With AgentConfig.ExecutionMode set to "tmux", Iterations.Send writes literal
text followed by Enter. Use Iterations.SendKeys for a sequence such as
`[]harnesskit.KeyItem{{Text: "Enter"}, {Key: "Enter"}}`. Iterations.Screen
captures the private pane. Always target the running iteration ID and
avoid replaying uncertain input. Exec supports no terminal operations.

## Session iterations

Core checks the session policy, harness identity and image digest before
rebinding a session. The [harnesskit library](../libs/harnesskit/README.md)
defines whether a directory change is allowed, when history can be read
and which failure details are safe to store.

Set AgentConfig.ExecutionMode to "session" and SessionPolicy to "fresh"
(default) or "persistent". Use Iterations.StartWithPrompt for additional
instructions on one run and Iterations.Send to steer a live generation.
Iterations.History returns native events with Scope "iteration" or
"session". Agents.ResetSession clears an idle persistent binding and
disables scheduling. Check Agent.ResetRequired after failures and inspect
Iterations.Logs with stream "core" or "shim". See the
[iteration guide](../docs/docs/architecture/iteration-loop.mdx).

## Tracing operations

Set `Options.TracerProvider` to a host-owned OpenTelemetry Go provider and
`Options.Logger` to a context-aware slog logger. Leave the provider nil
to disable spans. No global provider is installed. Pass the caller context
to each operation. Shut the runtime down before flushing the host's provider.

A thread send measures contention with background updates or history,
session preparation and adapter delivery. Follow `thread_id` and `run_id`
to find later operations. Acceptance does not mean generation has finished.
Iteration spans use `iteration_id` and `thread_id` to join launch, completion
and recovery across independent traces. An agent run uses its iteration ID.
Empty scheduler polls produce no spans. Enable DEBUG for `core.thread`,
`core.agent` or `core.iteration` to see stage boundaries in context.
No prompt, working directory, private error text or harness output is
needed to identify the failing stage.
