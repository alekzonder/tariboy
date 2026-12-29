---
title: Command reference
description: Local control, offline command help and online discovery.
sidebar:
  label: Commands
  icon: terminal
---

Use `tariboy help`, `tariboy help agent create`, `tariboy version` or
`tariboy completion bash` without a running daemon. Global flags work anywhere before `--`.
Supply arguments positionally or by name. Repeat `--tag` or `--capability`
for lists, or pass one JSON array. Use JSON for object arguments.
Missing required values and invalid options print the relevant help.
Execution errors include safe diagnostics. With `--json`, read the result
from stdout and errors from stderr. Exit codes are 0 for success, 1 for
execution failure, 2 for usage, 3 for unavailable daemon and 130 for Ctrl+C.

```sh
tariboy image build --help
tariboy image build . -t ghcr.io/team/basic:0.1
tariboy image push ghcr.io/team/basic:0.1
tariboy image build . --name basic --tag trial --tag latest
tariboy image build --source . -n basic -t trial
```

| Group | Operations |
| --- | --- |
| tui | [Interactive workspace](../binaries/operator-cli.mdx#interactive-workspace) for threads, agents and operator commands |
| Local | paths, doctor, config show/validate, daemon start/stop/status/restart/logs |
| agent | create, get, update (selected settings), list, assign, start, stop, session reset, remove |
| harness | list, inspect |
| thread | create, list, get, environment, configure, update, start, fork, send, watch, logs, output, attach, screen, resize, send-keys, respond, history, cancel, unload, remove |
| iteration | start, get, list, status, logs, output, attach, resize, screen, send, send-keys, [respond](../binaries/operator-cli.mdx#session-permissions), history, cancel |
| library | list, inspect, source add/refresh/remove, save, copy, commit, push, image from-thread |
| image | build, inspect, list, push, pull |
| mail | send, reply, list, read |
| module | preview, install, list, inspect, enable, disable, restart, logs, uninstall |
| daemon usage | Query enabled proxy accounting |
| transcript | [Read proxy calls by owner](../architecture/ai-proxy.mdx) |
| daemon reindex | Rebuild the proxy request index |
| operation | list, inspect, logs, follow, cancel, cleanup |

By default results are [plain text](../binaries/operator-cli.mdx#reading-results),
even in a pipe. Use `tariboy -v agent list` for extra columns or
`tariboy --json agent list` for all fields in automation.

## Library and thread resources

Enable the [Library module](../modules/index.mdx#library). List resources on the target
server and use each result’s complete `ref` object. No directory is assumed.
Pass an absolute server directory to include its native skills.

```sh
tariboy --json library list --harness claude --cwd /projects/demo --kind mcp
tariboy --json library list --harness codex --cwd /projects/demo --kind skill
tariboy library inspect --source-id my --kind skill --path skills/review --revision HASH
tariboy --json library prepare --ref '{"source_id":"my","kind":"skill","path":"skills/review","revision":"HASH"}'
tariboy --json thread environment ID
tariboy thread configure ID --environment '{"revision":"REV","add":[{"source_id":"module:library:my","kind":"skill","path":"skills/review","revision":"HASH"}]}'
```

For native MCP use the complete `native:` reference from `thread environment`.
Pass it in `remove` with the current environment revision to mute a server
with status `native`. Pass the current reference in `add` to restore a
`muted` server. These operations need neither `prepare` nor `approved_mcp`.
Settings-disabled and unverified declarations cannot be enabled here.

For other additions use the reference returned by `prepare` in `add`. For an agent thread pass
`--agent` to `prepare`. Prepare again after a module restart.
Replace `HASH` with the reviewed resource revision and `REV` with the
current environment revision, initially an empty string. Use `remove` for
a previously added reference. For MCP, inspect the exact command and
arguments first and include its full reference in both `add` and
`approved_mcp` to allow local execution. The same `--environment` option on
`thread create`, `thread send` and `iteration start` applies a selection as
part of that request. For resources already connected, put the full
references in `expected`. A send or manual launch checks these references
before delivery. Using only `expected` leaves the selection unchanged and
allows steering with the current run and request IDs. A missing resource
requires a new review. Check state and history before retrying any write.

Use `library image from-thread ID --name demo --resources REF` to prepare
a draft. Repeat `--resources` for every selected JSON reference. Omitting
the flag selects no additions. Review files and exclusions, then use
`library save` to save the source. Build with
`tariboy library image build --ref REF --name demo --tag trial` using the
saved image reference. A local tag replacement needs `--replace-digest`
with the current digest in raw hex. For `image pull`, pass
`--replace-digest ''` to require an unused local tag or supply the reviewed
digest to replace. Omitting that flag keeps the usual pull behavior and
allows the local tag to move. With `--detach`, follow the returned
[operation](#background-operations). See [Library](../modules/ui.mdx#library)
for source registration and publication.

### Markdown prompts

Library API 1.1 discovers `prompts/NAME.md` in My Library, directory,
Git and archive sources. A file holds one Markdown body after YAML
frontmatter. Use the same lowercase name in the filename and header.
Description is optional.

```markdown
---
name: review
description: Check the staged changes
---
Review the staged changes and explain each finding.
```

Pass only the body to create or edit. A dash reads UTF-8 from stdin,
including the final newline. The RPC envelope must fit in 1 MiB.

```sh
tariboy library prompt create --name review --body - < body.md
tariboy --json library list --kind prompt --query review
tariboy --json library prompt show --ref "$REF"
tariboy library prompt copy --ref "$REF" --name my-review
tariboy library prompt edit --ref "$COPY_REF" --description "Check changes" --body - < revised.md
tariboy library prompt delete --ref "$EDITED_REF"
```

Use the complete JSON `ref` from the preceding list, copy or edit for
each variable. Editing replaces the body and description. A stale
revision or an occupied destination fails without overwriting a file.
Only My Library permits changes. A copy stays independent of its original.

## Creating an agent

`tariboy agent create NAME --image IMAGE --harness codex` starts with
`session` and a fresh conversation per iteration. Claude Code and OpenCode
use the same defaults. Cursor and stub use exec. Add `--session-policy persistent`
to continue a native session, or select `--execution-mode exec` or
`--execution-mode tmux` explicitly. On create, `--interactive 0` keeps the
default and `--interactive 1` selects tmux.

Creation grants all image capabilities unless you supply a list.
Review [image servers](../images/index.mdx#local-mcp-servers) and capabilities
before assignment. `agent assign` restores all grants, even for the same
digest. Changing the image reference in an update also defaults to the new
image grants. A changed digest pauses persistent resume.

## Continuing work

```sh
tariboy thread list --agent alice
tariboy thread fork ID --prompt 'Check the test failures'
tariboy iteration start alice --expected-thread-id ID --prompt 'Run the suite'
tariboy thread send ID 'Focus on the parser' --run-id RUN --request-id TURN
tariboy agent session reset alice
```

To read older threads, repeat the list command with `--before ID`
using the last ID of each page until the result is empty.

Choose one action after inspecting the list. Fork creates a new native
session and iteration. Start targets the current persistent thread.
Send steers an active session turn. Get its IDs from `thread get ID`.
Reset requires an idle agent and disables scheduling. The next start
creates a clean thread. See [execution modes](../architecture/iteration-loop.mdx#execution-modes).

## Updating an agent

Only the name is required for `agent update`. The daemon applies the supplied
fields together and validates the resulting settings before saving. Omitted
fields keep their values. The same rules apply to `core.agent.update` over RPC
and `Agents.Patch` in Go. The Go method `Agents.Update` replaces the full config.

```sh
tariboy agent update test --effort low
tariboy agent update --interactive 1 --name test
tariboy agent update test --timeout-seconds 0 --prompt ''
tariboy agent update test --capability '[]'
```

Use `--interactive` or `--interactive 1` for tmux and `--interactive 0` for
exec. RPC accepts JSON booleans. When leaving session mode a patch clears
omitted session-only options. Settings apply to the next launch even when
saved during a run. Incompatible persistent settings pause launches.
Inspect `agent get NAME` and restore the previous settings or explicitly
[reset the session](../architecture/iteration-loop.mdx#recovery-and-history).
A supplied capability list replaces all grants. Additions wait for the next launch.
An empty list revokes those capability grants. To remove an image server,
assign a role without it before the next iteration.

## Server releases

Use [the installer](../releases.mdx) for Linux distributions. Local commands
`tariboy update [latest|VERSION] [--cleanup [--keep N]]` and
`tariboy rollback` operate on the next channel under your home directory.
They preserve the previous running or stopped state.

## Discovery

```sh
tariboy rpc methods
tariboy rpc describe core.agent.list
tariboy rpc call core.agent.list '{}'
tariboy rpc watch core.agent.list '{}'
```

Running modules add their own commands dynamically. Discovery also tells
you which reads support `--watch`. After disconnect, restart the watch for
a fresh snapshot. A lost write response leaves the outcome unknown. Check
state before retrying.

Page through agent and iteration lists with `--after` set to the last name
or iteration ID until the next page is empty. Each watch tracks one page.
See [mail](mail.md) and [operator control](../binaries/operator-cli.mdx).

## Background operations

Image builds and module installation and removal run on the daemon.
The CLI normally prints progress on stderr and the result on stdout.
Use `-v` for details or `--debug` for diagnostic events. In JSON mode
a single command prints the final result or a structured error. Use
`--detach` to receive an operation ID as soon as the daemon accepts work.

```sh
tariboy image build ./developer -n developer --detach
tariboy operation list
tariboy operation inspect 42
tariboy operation logs 42 --debug
tariboy operation follow 42
tariboy operation cancel 42
tariboy operation cleanup --older-than 7d --dry-run
```

Replace 42 with the returned ID. Follow observes the existing operation.
Ctrl+C and closing the terminal stop observation. To stop the work, use
cancel. Cancellation is cooperative. A published result can still succeed.
Check inspect and the published state before retrying after a disconnect or
an interrupted operation. The daemon never replays these commands on restart.

Use `tariboy daemon logs --operation 42` to correlate system records. Journal
events can expire before history. A gap marks missing entries. Inspect
reports journal problems. Cleanup applies history and log retention to
completed work. The age override changes only the log cutoff for this run.
Remove `--dry-run` to actually remove eligible records and logs.

## Harness settings

```sh
tariboy harness inspect codex --mode session --model MODEL --cwd .
tariboy harness inspect opencode --mode tmux --model provider/model --refresh
```

List and inspect use the runtime’s launch PATH, including the login shell
PATH when available. Inspect starts the installed CLI for metadata without sending a prompt.
Use a trusted project directory. The CLI defaults to the current directory
and resolves it locally. Supply an absolute `cwd` to `core.harness.inspect`
over RPC or omit it to use the daemon directory. Mode defaults to session.
OpenCode accepts a qualified `provider/model` or the configured default.
Inspection checks the routes without issuing a proxy lease.

Model and effort choices are suggestions. You can enter an alias or another
ID even if the CLI omits it. Check effort again when changing models.
A list of choices cannot establish provider access. Some settings only
become available in a live session. Inspect reports limitations in `Notice`.
When a refresh fails, `Stale: true` marks older choices for the same context.

Each daemon listener keeps up to 64 sets of suggestions in memory for
five minutes of reuse. It checks the CLI path, file size and modification time,
mode, model, directory, environment and standard user and project settings
before reuse. Relative configuration
path overrides disable reuse. Use `--refresh` after
changes outside these files, such as a provider catalog update or a change
behind a CLI wrapper. Restarting
the daemon clears the cache. Launch checks always run independently.

## Iteration logs

`tariboy iteration logs ID` and `core.iteration.logs` without `stream`
return a combined journal with UTC times and source labels. The tail is
limited to 512 KiB and may be shortened to fit the RPC response. Treat it
as private because it can contain process output.

Scripts that previously relied on the default stdout must now use
`tariboy iteration logs ID stdout` or set `stream` to `stdout` in RPC.
An explicit `core`, `shim`, `stdout` or `stderr` selects the original stream.
Session runs support only `core` and `shim`.

## Terminal input

```sh
tariboy iteration screen ID
tariboy iteration send ID 'Enter'
tariboy iteration send-keys ID --items '[{"text":"Enter"},{"key":"Enter"}]'
```

These examples target an active tmux iteration. The last two both type
the word Enter and press Return. Only `send` appends Return automatically.
Use one nonempty `text` or `key` per item in order, up to 256 items and
64 KiB total. Named keys include Enter, Escape, Tab, BTab, Space, BSpace,
Up, Down, Left, Right, Home, End, Insert, Delete, PageUp, PageDown, F1
through F12 and C-a through C-z.
Keep screen output private. It includes bounded scrollback and may be
shortened to fit the RPC response. Use `--json` to preserve control characters.
Resize requires an attached client. Successful writes confirm terminal
input only. On a lost reply check the screen before resending.

## Independent conversations

Standalone threads default to session mode. Use `thread fork ID` without a
prompt to copy an idle native session. For a process harness use, for example,

```sh
tariboy thread create --harness codex --cwd . --execution-mode tmux
tariboy thread start ID --prompt "Run the tests"
tariboy thread attach ID --run-id RUN
tariboy thread output ID --watch
tariboy thread logs ID
```

Start launches a new process in an idle exec or tmux thread. Use the
current run ID for tmux attach, send, resize, screen and send-keys.
Logs refer to the current or last run. For an earlier agent run use
`iteration logs ITERATION_ID`.

Use an installed session harness without an agent, image or module. Check
`tariboy harness list` and `tariboy harness inspect codex` first. Unknown
capabilities require a handshake with the native process. The CLI resolves
relative directories locally. RPC callers supply absolute paths.

```sh
tariboy thread create --harness codex --cwd .
tariboy thread list --cwd .
tariboy thread update ID --model MODEL
tariboy thread send ID "Review this project"
tariboy thread get ID
tariboy thread watch ID --json
tariboy thread attach ID
tariboy thread respond ID REQUEST CHOICE
tariboy thread history ID
tariboy thread cancel ID
tariboy thread unload ID
tariboy thread remove ID
```

Replace ID with the returned thread ID. Creation saves settings. Updates
preserve omitted settings and replace a supplied `--harness-options` JSON
object. Unload before changing active harness settings. A bound session
keeps its original harness and directory.

Pass `--client-request-id` with a fresh ID of up to 128 bytes to match
the JSON acknowledgment to a live user event. The ID only correlates the
two messages. Each explicit send delivers a separate input. See
[thread events](../architecture/index.mdx#thread-events).

The first send starts the harness. A successful send acknowledges delivery
to the adapter. During generation the adapter can steer the current turn
or report busy. Check status and history before deciding whether to resend
after a disconnect. A late rejection appears in the stream and in the
status reason. A lost session requires an explicit new conversation.

Watch observes events and accepts no input. With `--json` it writes JSON
Lines with status, ordered batches and gap recovery records. Attach reads
one message per line, including while a reply streams. Use
`/respond REQUEST CHOICE` with the pending `PermissionID` and an `Options[].id`
from that request in `tariboy --json thread get ID`. The standalone respond
command takes the same values. Only the operator can decide. Attach shows
the choice ID with its English label. Check the [scope](../architecture/index.mdx#thread-permissions)
before choosing. If another client already responded, read the thread again.
Use `/cancel` to interrupt work and `/exit` or EOF to leave it running.

History depends on native support. It may resume a session unless restricted
with `--run-id RUN`. Unload releases a resumable idle process. Remove retires
the registration after work ends and leaves project and native files intact.
