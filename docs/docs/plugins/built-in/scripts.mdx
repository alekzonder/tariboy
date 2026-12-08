---
title: scripts
description: Run asynchronous one-shot or fixed-interval local commands with durable per-run logs.
sidebar:
  label: scripts
  icon: scroll-text
---

`scripts` runs local shell commands without keeping the current agent iteration
open. It is included in the official Store's `basic` source. It does not
send arbitrary letters; the separate [`schedule`](/docs/plugins/built-in/schedule)
plugin owns timed letters.

The capability is provided by the **core module** `scripts`: the executable
`tariboy-module-scripts`, which ships beside `tariboyd`, runs as its own
supervised process and keeps its own database. The daemon installs and starts
it at each start. See [Core and modules](/docs/architecture/modules) for what a
module is.

## Capability surface

The agent uses `tscripts`, the managed alias of the `tariboy-scripts` binary.
While the module runs, the daemon links the module's copy as
`<runtime-dir>/bin/tscripts`, on the agent `PATH`. It calls
`/tools/script/<action>` on the identity-bound agent socket, and the daemon
forwards those routes to the module. The skill launcher
`scripts/scripts.sh` stays a thin launcher, `exec tscripts "$@"`, like
`tasks.sh` and `mail.sh`.

When the module is not running, the routes answer as follows:

| Situation | Agent routes (`tscripts`) | Operator routes (CLI, Desktop **Scripts** tab) |
| --- | --- | --- |
| The agent's plugin list lacks `scripts` | `404 plugin_disabled` | — |
| The module crashed or is restarting | `503 module_unavailable` | `503 module_unavailable` |
| The module is disabled or removed, or the daemon runs with `--modules=off` | `503 module_unavailable`, and no `tscripts` link | `404 not_found` |

Run exactly once:

```bash
tscripts run health --description "Check service health" -- curl -fsS http://localhost:8080/health
```

Run immediately and then 60 seconds after each completion:

```bash
tscripts schedule poll --every 60 --description "Poll the queue" -- ./bin/poll-queue
```

Runs of one recurring script never overlap. The fixed delay starts at the
previous run's actual finish time.

A recurring script keeps running only while it stays quiet. As soon as a run
sends a `script.result` letter, the definition stops: its state becomes
`completed`, no next run is scheduled, and the agent is notified once instead of
repeatedly. Resume it deliberately with `rerun` after handling that letter. A
run stays quiet by exiting with the quiet exit code `111` (see
[Results and exit codes](#results-and-exit-codes)).

Inspect and control definitions and runs separately:

```bash
tscripts ls
tscripts runs scr-agent-...
tscripts logs srun-agent-...
tscripts rerun scr-agent-...        # run now, or resume a stopped recurring definition
tscripts cancel scr-agent-...       # stop a definition and its active run
tscripts cancel srun-agent-...      # stop only this run
tscripts rm scr-agent-...           # inactive definitions only
```

Both creation commands require `--`. Everything after it is preserved as the
`sh -c` command, including tokens that look like flags. Commands run in the
agent's effective working directory. An absolute file path from the
[`workdir`](/docs/plugins/built-in/workdir) prompt can be used after `--` when
the effective CWD is elsewhere.

## Manage scripts from Desktop

Open the agent's **Scripts** tab to create and inspect that agent's local
scripts.

1. Choose **Run once** for one queued command, or **Schedule** for a recurring
   command. Enter a name, description, and command. A scheduled script also
   needs a positive interval in seconds.
2. Submit **Run once** or **Schedule**. A scheduled script starts immediately,
   then waits for its interval after each run finishes. Runs for one definition
   do not overlap.
3. The **Scripts** list shows each definition's complete launch command. Expand
   a script to see its runs. Expand a run to
   inspect its status, exit code, timestamps, duration, log path, and inline
   log. Use **Copy path** to copy the log's absolute path or **Download log**
   to save the complete log.
4. Use **Exec** to queue an immediate attempt for a completed definition,
   including a recurring one that stopped after publishing its result, or for
   an active recurring definition with no pending or running attempt. An active
   recurring definition starts its next fixed delay when that manual run
   finishes quietly. Use **Cancel** on an active definition to stop future runs
   and request cancellation of its active run. Use **Cancel run** on an active
   run when only that attempt should stop; that run still publishes a result,
   so it stops the definition as well.
5. Remove only an inactive definition. Desktop asks for confirmation because
   removal permanently deletes the definition and all of its run history.

If a command has begun but is not terminal yet, wait for its final run status
before removing the definition. A cancellation request remains in progress
until the command's process exits.

## Results and exit codes

Every run has its own durable status, timestamps, exit code, and owner-only log
file. Combined stdout and stderr remain in that file. The concise
`script.result` letter from `system:scripts` contains the script ID, run ID, name, mode,
status, optional exit code, and absolute log path; it never embeds command
output.

Exit codes:

- exit `0` records `succeeded` and publishes a result;
- exit `111` from a recurring script is the quiet exit code: the run is stored
  with its exit code and log, but sends no letter, does not wake the agent,
  and leaves the schedule running;
- every other nonzero exit, including `2`, records `failed` and publishes a
  result;
- cancellation and interruption have their own statuses, `cancelled` and
  `interrupted`, without invented exit codes. A run has no time limit; the
  `timed_out` status appears only on runs recorded by earlier versions.

Every published result stops a recurring definition until it is resumed. A
one-shot run that exits `111` is an ordinary failure and publishes its result.

The quiet exit code is fixed. Each run receives it as `TARIBOY_QUIET_EXIT`, so a
script reports "nothing changed" without a magic number:

```bash
tscripts schedule poll --every 60 -- ./bin/poll-queue
```

where `bin/poll-queue` is:

```sh
#!/bin/sh
new_items=$(queue-client count) || exit 1
[ "$new_items" -eq 0 ] && exit "$TARIBOY_QUIET_EXIT"
echo "$new_items new items"
```

`111` was chosen because nothing else uses it. Code `2`, the earlier
convention, is also what a shell reports for a usage error and what `grep`,
`diff`, and Go's `flag` package report for their own failures, so a broken
command would have stayed quiet forever. Exit `112` is reserved by the same
protocol and is an ordinary failure for agent scripts.

The former `--quiet-exit CODE` flag, and the `quiet_exit` request parameter
behind it, are deprecated. The official Store skills do not send it; the
module accepts it. A code other than `111` wraps the stored command in a nested `sh -c`
that reports that code as `111`; the definition then shows the wrapped command.
Schedules created before this change were rewritten the same way when the
daemon was upgraded.

## Data, logs and results

The module keeps definitions, runs and the result outbox in its own SQLite
database, `<base-dir>/plugins/scripts/workdir/scripts.db`, not in
`tariboyd.db`. Each run's log is `<agent-dir>/scripts/<run id>.log`, owner
only, beside a `.state` file of the run wrapper. The module's own log is
`<base-dir>/plugins/scripts/logs/plugin.log` (`tariboy plugin logs scripts`).

The module asks the daemon for the agent's launch (working directory,
environment, secrets and shell scripts) through the module API and starts the
command as `tariboy-module-scripts __script-run -- …` in its own process
group. When the daemon cannot build the launch, for example because the
agent's secrets cannot be read, the run fails with the cause in its log.

A terminal run writes its result to the module's outbox in the same
transaction. The module sends it through the daemon as a `script.result`
request from `system:scripts` with the idempotency key
`script-result:<run id>`, so a result is delivered once even when it is sent
again. When the daemon is unreachable, the result waits in the outbox; a send
the daemon refuses is retried with a growing delay. A result for a full inbox
is stored dead by the mailbox and counts as sent.

When the module reads the `agent.removed` event of an agent removed with
`remove` or `purge`, it cancels the agent's runs and deletes its definitions,
runs and outbox rows. With `keep` (`compose down`) the module keeps the
agent's script data. An agent backup includes the agent's script data,
and a restore gives it back through the module; see
[Backup and restore](/docs/architecture/modules#backup-and-restore). A
restore with `--force` over an existing agent stops that agent's running
scripts and replaces its script data.

## Restart and lifecycle

Pending runs remain claimable after a restart.

**Module restart.** A run that is running keeps running when the module process
is restarted: after a crash, after failed health checks, by
`tariboy plugin restart scripts`, by a new module version, and by a daemon
restart with `tariboy update` or `tariboy daemon restart`. The run's process
does not belong to the module. The wrapper writes the exit code of the command
to the state file next to the run log. The next module process finds the run,
waits for its end, and publishes `script.result` with the original exit code
and status `succeeded` or `failed`. The log continues in the same file, and
`cancel` works on it. A run that was `cancelling` before the restart is
stopped by the new process and becomes `cancelled`. Runs whose wrapper is
`tariboy-shim __script-run` are adopted the same way.

In these cases the run becomes `interrupted`:

- `tariboy daemon stop` stops the daemon, or `tariboy plugin disable scripts`
  or `tariboy plugin rm scripts` stops the module. These end every running run
  with `SIGTERM`, and `SIGKILL` two seconds later.
- The run's process is gone without an exit code at the next module start, for
  example after a host reboot.
- The run was started by a daemon version without the wrapper.

The module publishes these results when it starts. An interrupted run is
not repeated, because the command may have completed an external side effect
before it stopped. A recurring definition stops after the interrupted result,
as it does after any other published result. An interrupted one-shot becomes
completed as well. You resume both with `rerun`.

If the daemon stops without the stop sequence, for example after a crash, the
run continues. The next module process finds it and publishes its real exit
code. A restart from the Desktop app is a plain stop and start, so its runs
become `interrupted`.

While the module is down, nothing starts and no result is published; due
schedules and finished runs are handled when it is back. With
`tariboy plugin disable scripts`, or a daemon started with `--modules=off`,
scripts do not run at all, and the data stays in the module's database for
the next start.

Cancellation is durable and idempotent. A running attempt is shown as
`cancelling` until its process group actually exits, and it continues to occupy
the script's active slot during that window. A restart preserves the
request. If the process is gone at the restart, the attempt becomes
`cancelled`, not `interrupted`.

**Upgrade.** An installation whose `tariboyd.db` still holds script rows that
no module has taken over gets them taken over by the module at its first
start, with the same ids and result keys. A run whose script is missing is
skipped with a warning in the plugin log. When the import fails, the module
does not serve scripts and starts again until it succeeds; the plugin log
names the table and row. See [Upgrading an installation with agent
scripts](/docs/architecture/modules#upgrading-an-installation-with-agent-scripts)
for what `tariboy plugin ls` shows and how to get past a failure.

Removing an active definition, or one whose cancelled process has not exited
yet, returns `409 script_active`; cancel it first and wait for its run to become
terminal.
Removal deletes its run metadata and log files. A terminal result already
committed to the durable outbox remains deliverable even if its inactive
definition is removed before publication. Purging an agent removes all of its
script data.

## Prompt integration

```yaml Tariboyfile.yaml
plugins:
  - name: scripts
  - name: workdir
skills:
  - dir: ../../skills/scripts
  - dir: ../../skills/workdir
prompts:
  - runtime: workdir
```

The Scripts skill tells agents to queue a durable run once, finish the current
iteration, and inspect the later result instead of invoking the creation
command repeatedly.

## Security boundary

Scripts execute with the agent's environment and filesystem permissions. The
capability does not create a sandbox, elevate privileges, or make an unsafe
shell command safe. Treat command bodies as executable input and avoid placing
credentials directly in them. Log reads and downloads are owner-scoped and
confined to the agent's scripts directory. The module opens the recorded file
relative to a pinned directory descriptor and refuses symlinks, hard links,
and non-regular files. The module holds the core-only `agents.runtime`
permission, which gives it the launch environment of any agent; see
[Security and controls](/docs/security-controls#modules).

## Related reference

- [Core and modules](/docs/architecture/modules)

- [Agent tools: durable scripts](/docs/binaries/agent-tools#durable-scripts)
- [Mail: schedules and scripts](/docs/reference/mail#schedules-and-scripts)
- [Security and controls](/docs/security-controls)
