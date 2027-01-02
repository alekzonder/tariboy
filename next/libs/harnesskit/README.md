# harnesskit

A standalone Go client for one execution on Linux or macOS.
Use a trusted project, an absolute working directory and a private environment.
The session client starts the commands below over private stdio.

| Harness | Command | Protocol |
| --- | --- | --- |
| codex | `codex app-server` | App Server |
| claude | `claude -p` | bidirectional stream-json |
| opencode | `opencode acp` | ACP v1 |

## Execution contract

Use `New(config)` for a single execution. It validates settings without
launching anything. Call `Start(ctx)` once. The context governs startup
only. A failed start cleans up the child. `Close()` is safe before start,
during startup and repeatedly after exit. The empty mode selects session.
Set Mode to `exec` for one command or `tmux` for a terminal.
Session terminal operations return ErrUnsupported.

Use `Config.HistoryAction` to decide when clients should request history,
`ResumeAcrossCWD` when rebinding a saved session, `CanReadHistory`
to check reported history support and `SafeSessionError` before storing
failed session diagnostics. These checks do not launch or probe executables.

`Status()` combines PID, StartedAt and State (new, starting, running or
closed) with SessionID, sequence cursor, active RequestID, retained TurnID,
Accepted, Outcome and pending permissions. Accepted becomes true on a
confirmed Codex turn ID or successful Claude or ACP completion. A false
value alone cannot establish rejection. On disconnect preserve the binding
and investigate before sending again.

For an agent set `Iteration: true`. Persist Status().SessionID and have
the owner call Send with the first prompt before allowing external input.
Every subsequent Send can only steer that active request. A late send
returns ErrBusy. A confirmed iteration clarification emits one user event
with the same request ID. For a thread, leave Iteration false to allow another turn
after completion. The New event stream includes started after handshake
and exited before closure. Ignore started when checking turn completion.
The compatibility entry point Open starts the same session and keeps its
original stream of conversation events only.

## Processes and terminals

Set PromptPath to a private absolute file containing the complete initial
prompt. Keep it available until exit. Set Bare for a promptless launch.
Exec uses stdin for Claude, Codex and OpenCode. Claude also takes stdin in
tmux. Claude exec and tmux use a fresh UUID for each blank SessionID.
Status reports the UUID passed to the CLI. Codex and OpenCode TUIs and Cursor need an argument shorter than
131072 bytes. Stub reads the path itself from its single argument and
requires an absolute TARIBOY_STUB_HARNESS in Env. Cursor uses `agent`.
Use trusted environments only. Process launches add no implicit permission
bypass. The CLI may still require onboarding.

Use Stdout and Stderr for private exec output. In tmux set Tmux.LogPath
for the combined pane log in a private directory. Neither stream appears
in Events. Drain Events until closed, then read Status().ExitCode. A
missing status gives -1. Cancel requests termination and changes state to
stopping. Close waits for cleanup. Exec escalates SIGTERM after TermGrace
(default two seconds). Subsequent input is unsupported in exec.

Tmux requires a local tmux executable. Each run owns a private server.
Send pastes literal text and presses Enter once. SendKeys takes an
ordered sequence of KeyItem values with either Text or Key and adds no
Enter. Both methods use bracketed paste for all literal text when the
application enables it, keeping subsequent keys outside the paste.
All keys are validated before the batch starts. Use Enter, Escape,
Tab, BTab, Space, BSpace, Up, Down, Left, Right, Home, End, Insert,
Delete, PageUp, PageDown, F1 through F12, or C-a through C-z. Use Text
for literal characters. A partial write has unknown outcome. Never retry automatically.
Screen captures the pane and up to 10000 lines of scrollback with escapes.
Attach returns a separate PTY per client. Closing it detaches only that
client. Resize applies to all attached PTYs.

Hosts can use Started to record the exec process group or pane leader.
With StartupLease, ProcessCommand writes the group ID to fd 3 before
exec. A leased terminal requires a TerminalConfig.Supervisor prefix to
reacquire its lock in the pane and launch the appended argv with
ProcessCommand. Supply supervisor-only variables in TerminalConfig.Env,
strip them before launching the child, then signal Exited after recording
the result. ExitCode reads that result. The host owns authentication,
watchdogs, accounting, recovery and durable files.

For agent images call config.PrepareImage(ctx, dir, prompt, first, request)
with a private absolute run directory and a SkillBridgeRequest containing
the pinned image name, 64-character lowercase hex digest, absolute shared
skills directory and descriptors. PrepareImage sets TARIBOY_SKILLS_DIR in
config.Env. For exec and tmux it prepares the bridge, checks support and
writes PROMPT.md. For sessions send the returned text after persisting the
native ID. Claude and OpenCode use native skills in every mode. Codex
sessions use skills/extraRoots/set and verify discovery with skills/list
on each launch. A rejected registration or incomplete list falls back to
the catalog on the first Send of a new conversation. A catalog-only first
prompt stays intact. Set first to false on resume or fork. Codex process
modes and Cursor use the catalog directly. Use a fresh config for each
run and supply launch settings only from a trusted host.

Pass verified stdio servers in SkillBridgeRequest.MCP on every launch,
including resume. Each MCPServer contains the server name from the image,
a clean absolute command path and literal arguments. Codex, Claude and
OpenCode receive these servers under the reserved prefix `tb_` in session,
exec and tmux. Keep arguments free of secrets. They can appear in the
process list. Cursor and stub reject MCP. History and discovery skip it.
The serialized descriptor list may use up to 64 KiB. OpenCode requires
valid JSON in OPENCODE_CONFIG_CONTENT when merging servers and rejects
duplicate server names. Proxy mode keeps its isolated provider settings.

Use Config.NativeMCP() for a static inventory of installed harnesses in
the launch environment and working directory. Leave Harness empty for all.
Only names, scope, plugin name, transport and status are returned. The
`native` status describes configuration, without testing connectivity.
`disabled` means a configuration explicitly disabled the server. Cursor,
static plugin declarations, shadowed servers and untrusted projects can
appear as `unverified`. Discovery skips dynamic plugin code and invalid or
oversized configuration files. Project discovery looks in CWD itself.

Set SkillBridgeRequest.DisabledNativeMCP to server names for the next
PrepareImage call, even with no image skills. Codex receives per-process
config flags. OpenCode merges disabled entries and skill paths into its
configuration overlay while retaining the operator's OPENCODE_CONFIG_DIR.
Claude receives a deny list. In proxy mode PrepareImage restores enabled
user and local servers plus project entries explicitly approved by name
in the operator profile. Keep the private run directory through exit and
remove native-mcp.json and native-plugins on exit or startup failure.
The file can contain server credentials. Never include it in diagnostics.

Claude plugin skill discovery requires an enabled installation in the v2
registry under the profile plugin cache with user scope. Project and local
installations matching CWD contribute only unverified MCP metadata. Proxy launches expose only the skills directory through
a separate plugin manifest and disable hooks. Trees containing symbolic
links or special files are skipped. Trust the profile and project before
launching. MCP commands execute with the operator's privileges.

Preflight(ctx, config) checks the selected executable and tmux when needed.
With Proxy it checks for the CLI option used to configure the launch
(`--config`, `--setting-sources`, `--standalone` or `--endpoint`).
Cursor requires a process-bound route. The test stub uses no model. Supply Proxy.Provider to check the lease
family against the catalog (openai for Codex and OpenCode, anthropic for
Claude). The caller must obtain a fresh lease. Start repeats verification
before passing the prompt. Proxy-free execution uses native credentials.
OpenCode TUI reads the model from OPENCODE_CONFIG_CONTENT and requires
valid JSON there when overriding the model.

## Catalog and discovery

`DefaultExecutionMode(name)` selects session for new agents when supported
and exec otherwise. Use the recorded mode when restoring an existing agent.
`DescribeMode(mode)` reports the session, terminal and Send features without
probing PATH. Use these for supervision and recovery. Validate the selected
harness with Catalog and check live capabilities before steering or resuming.
`Catalog(name, mode)` reports modes, static fields and adapter policy.
Cursor and stub support only exec and tmux. Provider identifies the key
family for managed access. RequiresProxyModel indicates a mandatory model.
Always check the live handshake with
a fresh lease. Discovery never authorizes a route. OfflineHistory means
the host can read without activating the thread. ExclusiveHistory marks
reads that need sole ownership. AcceptsOnStart marks the native turn
acknowledgment checkpoint.

`Discover(ctx, config)` reads settings on demand in the configured project
and environment. It ignores SessionID and ForkSessionID and never sends a prompt. Codex
uses every page of model/list. Claude initializes with persistence disabled.
OpenCode initializes ACP without creating a session and runs
`opencode models --standalone`. A provider-qualified model filters that
list. ACP effort depends on an active session. ACP agent modes do not
select permission policies.

Field.Support distinguishes unknown, supported and unsupported settings.
Values and Default describe choices. Model, Effort and PermissionMode
describe the requested selection during discovery and the runtime selection
after startup. Discover again when model changes. Preserve partial results
on error. An empty list can indicate missing metadata. The library stores
no cache. The CLI catalog cannot establish access through a provider.

`Inspect(ctx, name)` checks the caller's PATH and reports the schema.
Use config.Catalog() to check installation in the launch environment and
config.Executable() to resolve the same program as Start. The last PATH
entry in Env wins when PATH is set repeatedly.
Capabilities that need a handshake start as `unknown`. CLI versions are diagnostic
metadata. Codex binds steering to the active turn and reports ErrUnsupported
when the server lacks the method. Use
`session.Capabilities()` after opening. A nil Env inherits the parent
environment. An explicit Env replaces it and must include an absolute PATH
entry for the selected binary. Env and Proxy come from the trusted host and
are excluded from JSON. Never log the config, environment or conversation.

```go
s, err := harnesskit.Open(ctx, harnesskit.Config{
    Harness: "codex", CWD: project, Env: env,
})
if err != nil {
    return err
}
defer s.Close()
if err := s.Send(prompt); err != nil {
    return err
}
for event := range s.Events() {
    switch event.Kind {
    case "permission":
        if !slices.Contains(event.Choices, "deny") {
            return s.Cancel()
        }
        if err := s.Respond(event.PermissionID, "deny"); err != nil {
            return err
        }
    case "done", "error":
        return handleResult(event)
    }
}
return harnesskit.ErrClosed
```

For a native fork, pass the trusted source ID in `ForkSessionID` and leave
`SessionID` empty. The owner must first ensure the source is idle and
exclude concurrent changes. Only Codex App Server supports this
operation. The adapter sends `thread/fork` after initialization. Opening returns a
distinct ID without sending input. If the operation fails there is no fallback.
Persist the new ID and use it as `SessionID` to resume the child.

Open uses ctx for setup. The owner calls Close to end the process group.
Record `s.ID()` and pass it as SessionID with the same harness and cwd to
resume. A failed restore never starts a replacement. Only ErrSessionLost
confirms missing native context. Preserve the binding for other failures. Send waits for the
Codex turn ID or a successful write to Claude or ACP. Errors can arrive later.
During generation Send binds to the active Codex turn or uses the advertised
ACP steering extension with idle behavior `promptRequired`. A busy or
rejected request never becomes a new turn. Use Steer(requestID, text) for
an iteration clarification. It rejects stale IDs and idle sessions.
`SteerRequest(text, clientRequestID, requestID)` applies the same checks
and tags the accepted input with the client ID. Cancel requests interruption.
Respond accepts a pending one-use PermissionID and an ID from its Options.
Each option gives the English Label, Decision and Scope. Choices retains only
one-time IDs for older callers. Check for an offered denial before sending one. An
invalid option leaves the request pending. Sessions accept up to 64 pending
requests, with an 8 KiB limit on each encoded permission event and native
request ID. The adapter rejects excess requests without granting access.
If Claude's updated input exceeds the native frame limit, Respond returns
ErrInvalid before writing. The operator can still deny the request.
After an uncertain response, read Snapshot again without automatically
sending a second decision.

Use `SessionTitle()` for the latest matching session name. A nil pointer
means no title metadata has arrived. An empty string means the name was
cleared. ACP session metadata updates and Codex name changes can arrive
between turns. Title updates do not advance the event sequence.

Standalone Codex sessions also read the current name asynchronously on
resume, after a completed or interrupted turn and after a live history read.
A notification received during the lookup takes precedence. For ACP sessions
that advertise listing, a missing title on resume or after a turn triggers
a lookup with up to three retries. OpenCode's timestamped `New session`
placeholder does not count as a name. These reads use the running process
and never submit a prompt.

After the first accepted prompt in a new unnamed standalone Codex session,
call `Session.GenerateTitle(prompt)` to opt into one additional model
request. This requires a verified proxy. The ephemeral read-only turn
uses the same model and does not publish events or change the active
turn. If the main thread is still unnamed, Codex saves the generated name.
Failures leave the conversation usable.

`Config.ReadHistoryWithTitle(ctx)` reads an offline history with optional
title metadata. It reuses the same process, tries Codex thread/read or
advertised ACP session/list, and reads Claude title entries from the
session log. A failed title lookup leaves the history available. Treat
names as private metadata because a provider may derive them from input.

Use `Session.HistoryPage(ctx, cursor)` or offline
`Config.ReadHistoryPage(ctx, cursor)` for up to 50 chronological events.
Start with an empty cursor and prepend older pages until Next is empty.
Codex reads descending turn batches. Claude scans the session log backwards
and reports optional title metadata from the head page. ACP and older Codex
servers replay history. Use `PageHistory(events, cursor)` for a cached replay.
A changed boundary returns ErrInvalid. Restart from the newest page.
Native page events can have zero Seq. Keep their array order.

One consumer should drain Events. Sequence numbers start at one per process.
The 128-event buffer discards the oldest entry on overflow. After a gap,
use Snapshot() to recover the active request ID and pending permissions,
including action categories and choices, then check history when available.
Permission events provide Category and an optional compact Detail. They omit
raw commands, tool titles, input objects and native option labels. Tool events can include
a compact `Detail`, shell source in `Command` or formatted MCP calls with
JSON arguments in `Call` when the harness reports them. OpenCode can report
multiple calls on completion, one per line in `Call`.
RequestID is a Codex turn ID or the local Claude or ACP
prompt request ID. Unpaged Codex history requests full turns in ascending order via
`thread/turns/list`. Only a method-not-found response on the first page
selects `thread/items/list` instead. Both paths preserve turn IDs. ACP uses session/load
on the idle ACP owner, separating replay from live events. ACP replay
may lack request IDs. Events omit raw frames, stderr and thought chunks.
Tool events report identifiers and state. Results keep the reported
DurationMS, including zero. For live calls without it, the adapter measures
from the first tool event to the matching result in the same turn.
History replay adds no timing. Codex commands can carry OutputPreview
(first and last four lines, at most 2 KiB).
HarnessKit passes credentials through in `Command`, `Call` and `OutputPreview`.
Treat events and native history as private and keep them out of logs.
A frame is limited to 16 MiB. Control calls and writes time out after
30 seconds. The owner sets its own generation deadline and closes the
session if cancellation stalls. Check history after a disconnect or timeout
before deciding how to proceed. No delivery is retried.

For Claude and ACP errors, only `rejected` signals explicit request validation
failure before any output. Treat `failed` after output, `uncertain` for
ambiguous failures and `disconnected` as unsafe to resend automatically.
The native stop reason `refusal` is a completed response.

## Claude Code

Install the native `claude` executable. Open assigns a UUID with `--session-id`
before the first prompt and uses `--resume` for an existing UUID. Initialization
checks the requested permission mode against `current_permission_mode`.
Model aliases and available
effort levels from initialization are hints. The provider can reject a request.
The adapter forwards tool approvals over stdio. Cancel sends an interrupt and clears
pending approvals. Claude has no verified turn-bound steering, so Send
returns ErrBusy during generation.

History reads the native JSONL file for that UUID under the project's
directory in `$CLAUDE_CONFIG_DIR/projects` or `$HOME/.claude/projects`.
Keep the same home and project path. Very long project paths with hashed
directory names are unsupported. Reads during a write can be incomplete.
A missing file alone does not confirm session loss. Only an explicit
missing-target response for the requested UUID confirms it.

## Settings and routing

Omit model, effort and permission_mode to use native defaults. Model and effort
choices are hints. Custom strings pass through unchanged and a harness
can reject them. ACP applies model before effort and checks the resulting
selection. Settings apply at Open.

Call `ResolvePermission(Thread, requested, caps)` or
`ResolvePermission(Agent, requested, caps)` before saving a configuration.
An empty creation request selects `ask` for threads and `auto-review` or
`deny` for agents. If unavailable, require a choice. Explicit `default`
preserves the harness settings. Use `config.PermissionCatalog(ctx)` for the
selected mode and set Iteration for an autonomous session. For an installed
CLI, `Fields["permission_mode"]` depends on the adapter and execution mode.
Codex sessions can request a native fork. The server confirms support when it handles the request.
If the executable is missing, choose `default` explicitly.

For an explicit policy other than `default`, Codex and Claude sessions
check the native response before sending a prompt. A missing or mismatched
setting fails startup. Exec and tmux pass native flags directly to the CLI.
They have no session handshake to confirm the effective policy.

Codex supports `read-only`, `deny`, `auto-review` and `full-access`.
Only `full-access` disables the sandbox. Codex sessions allow the optional
sandbox setting `read-only` or `workspace-write` with `default`.
Claude supports `deny`, `accept-edits` and `full-access`. Both support
`ask` for threads, agent sessions and tmux. For an agent session, use
the current `Status().Permissions` and keep the original iteration
deadline while waiting for an operator. Other harnesses support only `default`.

The daemon resolves Config.ProxyRoutes before starting a model run.
Pass the returned map in Proxy.Routes along with the local Proxy.BaseURL.
This retains the CLI's authentication. PublicProxyEndpoint requires the
gateway to check the client process group because the URL appears in argv.
OpenCode receives only verified provider URLs, including auxiliary models.
Never log the config or pass credentials as arguments.

Embedded hosts can omit Proxy or use the legacy placeholder credentials.
For the latter,
set Proxy.BaseURL to a private HTTP lease on numeric loopback ending in
/v1. Codex receives
a Responses provider over stdio. Claude receives ANTHROPIC_BASE_URL without
/v1 and disables user, project and local settings sources in proxy mode.
OpenCode requires an unqualified model ID and receives an isolated
OpenAI provider and model selection through OPENCODE_CONFIG_CONTENT.
Use a clean HOME and trusted configuration. This routes model requests and
does not sandbox network traffic from tools.

## Verification

Run `go test ./...` and `GOWORK=off go test -race ./...` here.
Tests use local process doubles. With Codex on PATH,
run `go test -count=1 -v ./scripts/testdata/codex-fork` from the directory
containing go.work to exercise the installed CLI. This test uses a temporary
home and a loopback Responses fixture. It reopens both sessions and checks
that the child inherited the source context and the source stayed independent.

Linux probes on 2026-12-17 and 2026-12-18 used temporary
homes, dummy keys and a controlled loopback upstream. Each client
returned streamed text, restored the same native ID after close and read
one then two answers from history. Codex used gpt-5.5 with low effort and
automatic review. Claude used opus with low effort and plan mode on a PATH
containing only the native executable. Additional probes exercised tool
approval, denial, interruption and provider rejection. OpenCode
used gpt-5.4 and gpt-5.5 and routed both the prompt and title requests. OpenCode
returned promptRequired for an idle steering request.
A separate run with Proxy unset reached the same test server using each
harness's own configuration. Codex used a named provider in the temporary
home config. Setting OPENAI_BASE_URL alone did not establish that route.

Use `ReadHistory(ctx, config)` with a known SessionID when the session is
offline. Codex reads items without resuming. ACP requires exclusive access
during load. For an active session use its History method. Snapshot.TurnID
retains the native Codex turn ID after completion for history filtering.


On 2026-12-18 Linux probes exercised exec and tmux with all three
clients using both managed routing and native configuration.
The test server saw prompt and background requests on the selected
loopback routes. OpenCode used a provider-qualified model for run and
an isolated provider in standalone TUI mode. Its internal transport
also required ephemeral ports. Claude TUI requested explicit first-run
confirmation. Tests used temporary homes and dummy keys.
