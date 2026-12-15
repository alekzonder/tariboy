---
title: Support
description: Diagnose alpha issues, export safe diagnostics, roll back, and uninstall.
sidebar:
  label: Support
  icon: life-buoy
---

## First checks

1. Open **Settings → Hosts** and note the daemon version and status of each host.
2. For a remote problem, inspect the host phase and last structured error.
3. Confirm the SSH alias still works in Terminal.
4. Check free disk, writable `~/.local`, `python3`, `flock` (Linux), `tmux`, and the
   selected harness on the remote host.
5. For a daemon older than `0.10.1`, finish active work before updating it.

The app and bundled daemons must report `0.500.0`. Resolve a local mismatch with
the menu-bar **Install/Update CLI** action and a remote mismatch with the host
Update action; do not copy or repoint individual binaries.

The first local update from a daemon older than `0.10.1` is intentionally
fail-closed if active work exists or Desktop cannot check for it. Legacy
daemons never persisted the proxy address and token leases needed for a safe
restart. Let the reported agents or iterations finish (or stop them), confirm
the daemon is healthy, and run **Install/Update CLI** again. No links are
changed before this check passes. Once `0.10.1` or newer is running, live shims
survive subsequent updates and are adopted after the brief proxy outage.
At `0.14.1` and newer, an adopted interactive session remains attachable and
controllable throughout that handoff. A persistent `4404` for an agent that
still reports `running` is not an expected restart state; export a support
bundle rather than restarting the agent or killing its surviving tmux session.

## Plugins and modules

Plugins and modules, including Tasks, Scripts, Assessments, Stores and Telegram,
run as separate processes. If one stops working, follow these steps.

1. Run `tariboy plugin ls`. The state `running` confirms process health. The state `error`
   with a detail `activation: …` means the daemon refused the module's
   commands or routes; `tariboy plugin install` can report success before
   that. Restarting does not help; install a version that does not conflict.
2. Read the plugin's own log with `tariboy plugin logs NAME`, which is
   `<base-dir>/plugins/<name>/logs/plugin.log`, and `tariboyd.log` for
   warnings such as a leftover process that the daemon did not stop.
3. An operator route that answers `503 module_unavailable` belongs to a
   module that is active but not running right now; it usually comes back by
   itself. A `404` from an operator script route means the module is disabled
   or removed, or the daemon runs with `--modules=off`; `tscripts` then gets
   `503 module_unavailable`, and `404 plugin_disabled` when the agent lacks
   the `scripts` capability. `tariboy plugin enable scripts` installs and
   starts the module again.
4. To rule modules out, start an isolated daemon, or restart the daemon, with
   `--modules=off` (or `TARIBOY_MODULES=off`). The core then runs alone; see
   [Core-only mode](/docs/architecture/modules#core-only-mode).

`tariboy daemon stop` waits up to 15 seconds while the modules stop; a daemon
that takes longer is killed. An agent backup fails with `module_unavailable`
while a module that declares the `agent.export` hook is installed but not
running.

Support bundles do not include plugin logs or module data under
`<base-dir>/plugins/`.

## Stores

- If `tariboy store list` returns 404, check for `--modules=off`, a core-only
  installation or a disabled or removed module. `tariboy plugin enable stores`
  reopens a disabled catalog. After removal it creates an empty one.
- For `503 module_unavailable`, check `tariboy plugin logs stores` and
  `tariboyd.log`. Verify that `tariboy-module-stores` beside the real `tariboyd`
  is executable and matches the release. Preserve the installation and
  workdir. After fixing the cause, use `tariboy plugin restart stores` and
  confirm `tariboy store list` succeeds before `tariboy onboarding retry`.
- After a lost reply, check the catalog or destination image before retrying
  a change. Builds from directories and existing images remain available.

## Compose

For a missing team import or first-run route, check
`tariboy plugin logs compose` and the executable `tariboy-module-compose`
beside `tariboyd`. A disabled module can be enabled with
`tariboy plugin enable compose`. After an interrupted import, inspect
`tariboy team import archive status ID` and the group before retrying.
If the module restarted during first-run setup, inspect
`tariboy onboarding status` before using `tariboy onboarding retry`.

## Tasks

Start with an empty installation. On subsequent starts keep the same data
directory. To check a running daemon from an operator shell, run
`tariboy plugin inspect tasks` and `tariboy tasks list --limit 1`. The
child can be healthy while recovery or registration still blocks requests.
In automation retry the read with a deadline.

| Operator result | What to check |
| --- | --- |
| `404` on the Tasks list | Check for `--modules=off`, a core-only build, a disabled module or a previous removal. |
| `503 module_unavailable` | Check `tariboy plugin logs tasks` and `tariboyd.log` for a startup or registration error. Confirm `tariboy-module-tasks` and `tariboy-tasks` are both executable beside the real `tariboyd` and match the installed version. |
| Agent backup returns `409 module_unavailable` | An installed exporter must be enabled and running. Restore service and retry with a fresh output path. |
| Restore reports `skipped_modules` or an import failure after core restore | The agent can exist without the archived Goal choice. After recovery, check the destination before deliberately repeating the restore with `--force`. |

A missing, replaced or unreadable `plugins/tasks/workdir/tasks.db` after
initialization leaves Tasks unavailable. Preserve the installation and
check file ownership, permissions and the logs. The core backup alone
cannot recover tasks. Keep the separate [Tasks snapshot](/docs/architecture/state-model#nightly-backup-and-data-retention)
and task files with the matching installation.

`tariboy plugin disable tasks` keeps data, pool holds, addresses and
limits. `tariboy plugin enable tasks` starts it again with modules on.
**`tariboy plugin rm tasks` deletes the private database.** If deliberate
removal was interrupted, resolve the reported problem and repeat the
[removal command](/docs/architecture/modules#install-enable-disable-and-remove).
Re-enabling after removal starts with empty Tasks data. Keep logs,
databases and secret values out of support requests.

## Assessments and metrics

From an operator shell run `tariboy plugin inspect assessments` and
`tariboy assessment ls --limit 1`. The list can succeed even when Tasks
is down. Check `tariboy plugin logs assessments` and `tariboyd.log` if it fails.

| Symptom | What to check |
| --- | --- |
| The list returns 404 | Check for `--modules=off`, a disabled or removed module, or a fresh installation without `tariboy-module-assessments` beside the real `tariboyd`. |
| The list returns `503 module_unavailable` | An enabled provider can be starting, restarting or unable to launch. Check the executable, installed version and permissions. |
| The list works but `metrics task` or an assessment with a task key returns 503 | Check [Tasks](#tasks). During a Tasks outage `metrics server` can still show usage with empty task totals. |
| Agent writes return `404 plugin_disabled` | The agent needs the `assessments` capability to write. Every agent can read. |

`tariboy plugin restart assessments` restarts just that process.
`tariboy plugin disable assessments` keeps its database for
`tariboy plugin enable assessments`. **Removing the module deletes its
database.** Preserve `plugins/assessments/workdir/assessments.db` and
its [nightly snapshot](/architecture/state-model#nightly-backup-and-data-retention).
Neither an agent archive nor the core backup contains this history.

## Desktop updates

The first updater-enabled version must be installed from its verified DMG.
Later higher stable versions can be checked, downloaded, signature-verified,
and installed from **App settings**. Downloading never installs automatically.
Only a package verified against the public key pinned in the app becomes ready;
the package stays in memory until it is installed or the app fully exits.

Installation needs a writable installed application location. It cannot update
an app running from the read-only mounted DMG and may ask for system
authorization. A download or verification failure can be retried from the
start. An installation failure keeps the verified package ready for another
install attempt and never restarts the app.

If installation or the following launch fails, quit Tariboy and reinstall the
previously verified DMG. The updater does not promise transactional rollback or
recovery when the new application cannot start.

If an interactive harness exits, its tmux PTY reaches EOF and Desktop changes
the terminal to **Session not running or not interactive** without repeatedly
reattaching. Immediately after Start, Desktop allows five seconds for the shim
socket to appear. A persistent `terminal attach` category in `logs/shim.log`
identifies attach setup rather than harness failure without exposing tmux
stderr or environment values. A `no sessions` line in xterm on an older build
is the tmux attach client racing an already-finished iteration, not a command
typed by the agent. Update the app and CLI together, then inspect the iteration
result and `logs/shim.log`.

## Export diagnostics

Open **Settings → Maintenance → Support bundle**, select exactly one local, SSH, or
HTTPS host, and read the disclosure. The save dialog proposes
`tariboy-support-<host>-<timestamp>.zip`, so the archive remains attributable
after it is shared.

By default the export contains only Desktop metadata, the selected host ID and
label, bounded health/platform/prerequisite state, and allowlisted lifecycle
diagnostics from that host's daemon. Those diagnostics come from
`tariboyd.log`; the per-request `tariboyd.access.log` is never included. No other registered host is included. If a
host is unreachable, or still runs a daemon without the diagnostics endpoint,
Desktop still creates a partial ZIP with a stable collection error.

The **Include agent data (sensitive)** checkbox is off by default. Enabling it
adds complete redacted `result.json`, `logs/shim.log`,
`logs/harness.stdout.log`, and `logs/harness.stderr.log` files for the newest
10 iterations of every agent on the selected host. The collector never silently
truncates one of those selected files: agent data above 128 MiB is rejected,
and Desktop bounds a daemon response at 160 MiB.

The collector never includes `PROMPT.md`, model/proxy transcripts,
`audit.jsonl`, secrets, environment configuration or values, `CONTEXT.md`,
workdirs, configured cwd contents, image/plugin state, SSH
aliases/configuration, provisioning replies, or user files, and it does not open
agent environment configuration. It does not export the process environment. A
value of an allowlisted variable (see below) that already appears in collected
text is kept on purpose. The transient tmux exit-status file is also outside the
allowlist. Harness output is still arbitrary, sensitive text; automatic
redaction cannot prove it contains no private business data. Inspect the ZIP
before sending it.

Redaction decides by the name of each environment variable of the daemon
process (policy version 2, shown as `redaction_policy_version` in
`diagnostics.json`). Text that holds a value is cleaned as follows:

- A variable whose name looks like a secret (for example `*_TOKEN`,
  `*_SECRET*`, `*_API_KEY`, or `*PASSWORD*`) has its value removed when the
  value is 4 or more characters long.
- `USER`, `LOGNAME`, and `HOSTNAME` have their value removed when it is 3 or
  more characters long.
- Common harmless variables keep their value so a report stays readable:
  `SHELL`, `TERM`, `LANG`, `LANGUAGE`, `LC_*`, `PATH`, `GOPATH`, `GOROOT`,
  `PWD`, `TMPDIR`, `EDITOR`, `VISUAL`, `COLORTERM`, `TERM_PROGRAM`, and
  `SHLVL`.
- Any other variable has its value removed when it is 8 or more characters
  long.

A secret written as `KEY=value` is removed whatever its length when the key
name looks like a secret. Home directory paths become `$HOME`, also inside
allowlisted values.

No upload is automatic. Send the inspected bundle only to the release owner
through an approved internal channel.
Repository owner and alpha incident lead: GitHub user
[`alekzonder`](https://github.com/alekzonder).

## Roll back the desktop

Rollback switches application files and links only. Keep the installation
intact. Never launch an older daemon against a data directory created by
this version. Use the following procedure only with compatible data.

1. Stop affected agents.
2. Quit Tariboy from its menu-bar item.
3. Move the current app out of Applications without deleting its support data.
4. Reinstall the previously verified DMG.
5. Relaunch, choose **Install/Update CLI** to repoint all eleven local links and
   restart the local daemon, then update remote hosts to the version bundled by
   that app.

Local link switching is preflighted and transactional. Remote activation also
attempts to restore the previous release if verification/restart fails. Do not
manually repoint only one of the local or remote managed symlinks.

## Uninstall

Verify the app identifier and managed CLI link before removing either. This
sequence stops the verified bundled daemon CLI first and refuses unrelated
paths:

```bash
set -eu
app=/Applications/Tariboy.app
identifier=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Contents/Info.plist")
test "$identifier" = app.tariboy.desktop
bundle_bin=$app/Contents/Resources/bin/darwin-arm64
for managed in tariboyd:tariboyd tariboy:tariboy tariboy-tasks:tariboy-tasks ttasks:tariboy-tasks tariboy-mail:tariboy-mail tmail:tariboy-mail tariboy-scripts:tariboy-scripts tscripts:tariboy-scripts tariboy-shim:tariboy-shim tariboy-plugin-telegram:tariboy-plugin-telegram tbox:tbox; do
  name=${managed%%:*}
  source=${managed#*:}
  link="$HOME/.local/bin/$name"
  expected="$bundle_bin/$source"
  test -x "$expected"
  if test -L "$link"; then
    target=$(readlink "$link")
    test "$target" = "$expected" || {
      echo "refusing to remove unrelated link: $link -> $target" >&2
      exit 1
    }
  elif test -e "$link"; then
    echo "refusing to remove non-link: $link" >&2
    exit 1
  fi
done
"$bundle_bin/tariboy" daemon stop || true
for name in tariboyd tariboy tariboy-tasks ttasks tariboy-mail tmail tariboy-scripts tscripts tariboy-shim tariboy-plugin-telegram tbox; do
  link="$HOME/.local/bin/$name"
  test ! -L "$link" || rm -- "$link"
done
rm -rf -- "$app"
```

Agent data intentionally remains.

Deleting `~/.tariboy`, `~/.tariboyd`, or remote equivalents is destructive
and removes durable state/logs. Back up needed data and perform deletion
separately.

## Known alpha constraints

- Apple Silicon macOS desktop only.
- Automatic SSH installation supports 64-bit Linux (x86_64 and aarch64) and
  Apple Silicon macOS (arm64). Intel Macs are not supported.
- Ad-hoc signing requires a one-app Gatekeeper confirmation.
- Desktop updates require a writable installed app; Developer ID signing and
  notarization are not yet available.
- No built-in product analytics; optional OTLP is off by default and requires
  explicit operator configuration.
- Exact `vX.Y.Z` tags publish checked artifacts to GitHub Releases; the tag is
  created only after the release checks and two-person review.
