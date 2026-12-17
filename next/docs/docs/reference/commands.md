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
tariboy image build . --name basic --tag trial --tag latest
tariboy image build --source . -n basic -t trial
```

| Group | Operations |
| --- | --- |
| Local | paths, doctor, config show/validate, daemon start/stop/status/restart/logs |
| agent | create, get, update (replace settings), list, assign, start, stop, session reset, remove |
| harness | list, inspect |
| thread | create, list, get, update, send, watch, attach, respond, history, cancel, unload, remove |
| iteration | start, get, list, status, logs, attach, resize, send, history, cancel |
| image | build, inspect, list |
| mail | send, reply, list, read |
| module | preview, install, list, inspect, enable, disable, restart, logs, uninstall |
| daemon usage | Query enabled proxy accounting |
| transcript | [Read proxy calls by owner](../architecture/ai-proxy.mdx) |
| daemon reindex | Rebuild the proxy request index |
| operation | list, inspect, logs, follow, cancel, cleanup |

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

## Independent conversations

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

The first send starts the harness. A successful send acknowledges delivery
to the adapter. During generation the adapter can steer the current turn
or report busy. Check status and history before deciding whether to resend
after a disconnect. A late rejection appears in the stream and in the
status reason. A lost session requires an explicit new conversation.

Watch observes events and accepts no input. With `--json` it writes JSON
Lines with status, ordered batches and gap recovery records. Attach reads
one message per line, including while a reply streams. Use
`/respond REQUEST CHOICE` with the exact pending ID and an offered choice,
or use the standalone respond command. Only the operator can decide.
Use `/cancel` to interrupt work and `/exit` or EOF to leave it running.

History depends on native support. It may resume a session unless restricted
with `--run-id RUN`. Unload releases a resumable idle process. Remove retires
the registration after work ends and leaves project and native files intact.
