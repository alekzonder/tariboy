---
title: The shim
description: tariboy-shim runs a single harness iteration under a watchdog, so a runaway iteration can be killed without touching the daemon.
sidebar:
  label: The shim
  icon: shield
---

The shim (`cmd/tariboy-shim`, `internal/core/shim`) runs a **single harness
iteration under a watchdog**. The daemon hands it:

- the iteration directory,
- the agent and iteration ids,
- a hard timeout,
- and a tmux session for interactive harnesses.

Everything after `--` is the harness command it supervises.

The harness gets the environment of its iteration through the shim unchanged,
including `TARIBOY_INSTANT_MAIL_FLAG`. A harness hook uses it to run
`tmail instant` after each tool call. Claude Code 2.1.227 or newer gets these
hooks in both modes: `PostToolUse`, `PostToolUseFailure` and `Stop`, in a
plugin under `<base-dir>/agents/<name>/harness-hooks/claude/`. Codex 0.141.0
or newer in the `yolo` approval mode gets `PostToolUse` and `Stop` in both
modes, as `-c` overrides with `--dangerously-bypass-hook-trust` in its argv.
OpenCode 1.19.5 or newer gets one plugin in both modes,
`<base-dir>/agents/<name>/harness-hooks/opencode/tariboy-instant-mail.js`,
from the configuration overlay. Its hook `tool.execute.after` runs after each
successful tool call. The hooks run inside the harness, so the shim does not
change for them, and it never types a letter into the tmux session. An older
Claude Code, an older codex, an older OpenCode and codex in `approve-for-me`
get an
[instant letter](/docs/reference/mail#harness-support) in the next iteration.
A long tool call holds the letter until the call ends, and the hooks do not
stop model output that has no tool call.

The shim binds its RPC socket before it starts the harness or creates the tmux
session. A bind failure is fatal: the shim writes the error to `shim.log` and
exits without `result.json`. The daemon reaps the shim process it launched;
when the shim exits and no `result.json` exists, the daemon ends the iteration
as `harness_error` with the reason `shim exited before writing result (see
shim.log)`. A shim launched by a previous daemon is not watched this way. Until
the harness process or harness window exists, a `Kill` RPC answers
`harness not started yet` instead of reporting a stop that did not happen, so
the caller can retry.

For tmux-backed interactive iterations, the pane command is a hidden supervisor
mode of the same shim binary. The pane shell uses `exec` to replace itself with
the supervisor so that tmux sends `SIGHUP` directly to the supervisor.
That supervisor starts one directly owned harness
process group and places it in the pane terminal's foreground before exec, so
stdin and terminal-generated signals go to the harness rather than the
supervisor. A native observer reports only the direct leader's real exit:
Linux uses `waitid(P_PID, pid, WEXITED|WNOWAIT)` and macOS uses kqueue
`EVFILT_PROC|NOTE_EXIT`. Stop, continue, unrelated, and forged `SIGCHLD`
notifications do not end supervision. The observer does not reap the leader;
the supervisor remains its sole reaper. This is a mode of the existing shim
process: it does not poll tmux, start a helper process, or reap arbitrary
descendants.

The supervisor also catches the `SIGHUP` tmux sends when a pane is destroyed.
On `SIGHUP`, it sends `SIGTERM` to the owned group and waits up to two seconds
for confirmed leader exit, then escalates to `SIGKILL` and waits at most two
more seconds. Once exit is confirmed, both natural and HUP teardown send a
final `SIGKILL` to the still-pinned group before the sole blocking `Wait4`, so
lingering descendants are removed without risking a reused process-group id.
`ESRCH` means the group is already empty and is not an error. A cooperative
leader keeps its exit status; forced termination records `137`. Observer,
signal, reap, and wait-deadline failures return promptly after a best-effort
final group kill and leave the transient status absent, preserving the outer
shim's fail-closed unknown result (`-1`). The supervisor never discovers a pane
PID from tmux or signals a process after reaping its leader. It does not restore
terminal foreground ownership because it performs no further terminal I/O and
exits immediately after recording the result.

After it starts the harness, the supervisor reports the harness pid to the
outer shim with the `harness_started` RPC on the same socket. The shim then
reports that pid in `status` until the `harness_exited` report, and pid 0
before and after. The daemon stall probe uses this pid. The supervisor keeps
the harness unreaped until it exits, so the pid is not reused meanwhile. The
report is best-effort and bounded to one second. A shim without the method
answers with an unknown-method error, and the supervisor ignores it.

After successful observation, group cleanup, and the exact leader reap, the
supervisor captures the harness's real numeric status, writes it to an
owner-private temporary file, and atomically renames it within the iteration's
private logs directory. It then reports the exit to the outer shim with the
`harness_exited` RPC on the shim socket. The shim passes that socket path only
to the harness window, and the supervisor removes it from the harness
environment. The report is best-effort and bounded to one second.

The socket path belongs to the agent, not to one iteration. A supervisor can
outlive its shim: the shim writes `result.json` and exits, and the daemon
starts the next iteration on the same socket. The old supervisor then reports
to the new shim. For this reason, each shim run creates a random token of 16
bytes and gives it to its own harness window in
`TARIBOY_SHIM_SUPERVISOR_TOKEN`, next to the socket path. The supervisor
removes the token from the harness environment and sends it with
`harness_started` and `harness_exited`. The shim accepts a report only with its
own token. It rejects any other report with an error and writes
`WARN ignore harness_exited from another supervisor` (or `harness_started`) to
`shim.log`. A supervisor from an older shim build sends no token, so the new
shim rejects its reports. The shim then ends its wait with the `has-session`
fallback.

The outer shim waits for the first of three events: the supervisor's exit
report, its own cancellation, or a fallback `tmux has-session` check every ten
seconds that finds the session gone. The fallback covers a session killed from
outside before the supervisor could report, and a supervisor from an older shim
build that does not send the report; a newer supervisor that reaches an older
shim gets an unknown-method error and ignores it. `SIGTERM`, `SIGINT`, and the
hard-deadline watchdog cancel the wait. After a report, the shim lets tmux
close the pane on its own for up to one second, which keeps the end of the
pane log, and then removes the exact session if it is still there. After a
cancellation it removes the session at once. The session never outlives
`result.json`. A cancelled shim writes no termination reason other than the
existing `hard_timeout`; without a recorded status the exit code is `-1`.
The outer shim then validates and removes the transient status file before
writing `result.json`. A non-zero harness status is preserved; a missing, malformed, or
unreadable status becomes unknown failure (`-1`), never success. Timeout and
explicit termination reasons still take precedence. The status file is not in
the support-bundle allowlist.

A second hidden mode, `tariboy-shim __script-run -- ARGV`, owns one script
run. The daemon starts it as the leader of a new process group, with the run
log as stdout and stderr and the locked run state file as fd 3. The wrapper
sets close-on-exec on fd 3, so the script cannot hold the lock. It catches
`SIGTERM`, `SIGINT`, and `SIGHUP` and does not act on them. A signal to the
group ends the script, and the wrapper still records how the script ended. It
runs ARGV with stdin from `/dev/null`, waits for it, and writes `exit_code`,
`signal`, or `start_error` as JSON to the state file. Then it exits and the
lock is released. The wrapper does not depend on the daemon, so a run outlives
a daemon restart. See [Restart handoff](/docs/architecture/state-model#restart-handoff).

The tmux session wraps the harness's native interactive command, not its batch
renderer. In particular, interactive Codex agents run the top-level Codex TUI
with stdin attached, while non-interactive Codex iterations continue to use
`codex exec --json` outside tmux. The Desktop only attaches another tmux client;
disconnecting it does not replace or terminate the harness TUI.

All agent tmux targets match the full session name exactly: session commands
use `=name`, and window or pane commands use `=name:`. tmux otherwise accepts
prefix and pattern matches, so a missing `image-creator` could resolve to
`image-creator-sam`. Existence checks, terminal attach, screen capture, input,
exit waiting, and cleanup therefore cannot select another agent by prefix.

When Tariboy creates an interactive tmux session, it disables tmux mouse
capture for that exact managed session. This leaves browser and OS text
selection available in the agent Terminal tab without changing global tmux
options, user tmux configuration, or unrelated sessions.

Separating the watchdog from the daemon means a runaway or hung iteration can be
killed (`tariboy agent kill`) without touching the daemon or other agents. The
outer shim matches the managed session's full name before using tmux's exact
session target. An absent server or session is already stopped; other tmux
operational errors remain visible to the caller. The shim isn't a subcommand
CLI — it has exactly one job.

It also makes daemon upgrades non-destructive. `tariboyd` cancellation does
not signal the shim or its harness. The old loop observer detaches while the
iteration row stays `running`; the new daemon probes the same per-agent shim
socket, restores the absolute hard deadline, and waits for the existing
`result.json`. Harness calls may see a brief local AI-proxy outage during the
restart, but supported harnesses retry the stable proxy URL and carried token.
While that wait is active, the replacement daemon keeps the adopted iteration
as a current shim target: terminal clients and operator control RPCs reach the
same socket, and Start or Exec cannot create a second engine or tmux session.
An `i-am-done` call also survives the handoff: after the same two-second grace
used by the original runner, adoption sends at most one cooperative Kill if no
`result.json` has appeared, then finalizes the original row from that result.
Each control request connects while the agent's handoff lock is held for
reading, and adoption takes it for writing before it ends. Later reuse of the
stable per-agent socket pathname therefore cannot redirect a request to a
replacement iteration. The connection attempt has a finite timeout, so a wedged
Unix accept queue cannot hold the end of adoption indefinitely; other agents and
other lifecycle operations do not wait for it. When adoption finishes, the
daemon reloads the current Enabled value before starting the normal loop
engine. Restart also carries one explicit interactive-run intent across the
handoff. The launch uses the agent's lifecycle gate, which Stop also takes. The
launch acquires it only after tmux collision checks, holds it through image
activation and the durable launch or manual-collision outcome, and releases it
before runner preparation. See
[Manager internals and lock order](/docs/architecture/iteration-loop#manager-internals-and-lock-order). If Stop races the final detached
process creation after winning stale-shim recovery, the runner briefly retries
the shim socket and requests cooperative Kill so the shim terminates its owned
harness process group or tmux session. If no shim becomes reachable, it kills
the interactive tmux session explicitly. Its final managed fallback sends
SIGTERM to the spawned shim group; a non-interactive shim handles that signal
by force-killing its separately owned harness group, even when the harness
ignores SIGTERM. The launcher SIGKILLs the outer group after a short bounded
cleanup window. Daemon handoff continues to preserve a shim whose durable
iteration remains `running`.

For an interactive iteration, each Desktop terminal connection asks the shim
to start a separate `tmux attach-session` client inside a PTY. The shim checks
`tmux has-session` first and keeps the attach client's own stderr outside the
PTY, so an iteration that already ended — including one that disappears during
attach startup — cannot leak tmux's `no sessions` diagnostic into xterm. The
browser side is always xterm.js, so only this attach client receives the fixed
outer terminal type `TERM=xterm-256color`. The shim invokes that client as
`tmux -u attach-session`: tmux therefore preserves Unicode output even when a
GUI launcher supplied no UTF-8 locale. Tariboy does not synthesize or
replace `LANG`, `LC_ALL`, or `LC_CTYPE`; the daemon, harness, agent, and tmux
session environments are unchanged. A failed attach writes only a stable
failure category and session identifier to `shim.log`; tmux stderr and
environment values remain excluded. Closing a browser connection tears down
only that attach client; it never kills the tmux session or harness.

The daemon distinguishes terminal lifecycle from transport lifecycle. A PTY
EOF is closed as WebSocket `1000/eof`. Desktop stops reconnecting immediately
and shows the stopped-session panel. WebSocket `4404` means no current
iteration exists or the shim does not support an interactive terminal.
Start can return before the loop publishes its current iteration, so Desktop
retries `4404` for at most five seconds with capped exponential delay.
After that grace, it shows the same panel. A shim connection failure or a
non-EOF stream failure closes with `1011`, not `4404` or `1000/eof`.
These failures and other abnormal WebSocket closes reconnect indefinitely
with capped delay. A live terminal can thus recover across a brief daemon
or network interruption without reporting that the session ended.
