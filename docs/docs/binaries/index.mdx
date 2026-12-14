---
title: Binaries & commands
description: Core binaries, the Tasks, Scripts, Assessments, Stores, Compose and Telegram modules built by make build.
sidebar:
  label: Overview
  icon: terminal
---

`make build` produces fourteen binaries.

| Binary | Role |
| --- | --- |
| `tariboyd` | The [daemon](/docs/architecture) — long-running, owns core state and supervises modules. |
| `tariboy` | The [operator CLI](/docs/binaries/operator-cli) — human/CI client over the socket. |
| `tariboy-tasks` | The Native Tasks client; installers also provide its `ttasks` alias. |
| `tariboy-module-tasks` | The [Tasks module](/docs/plugins/built-in/tasks) runs Native Tasks, Goal and workflows. |
| `tariboy-module-assessments` | The [Assessments module](/architecture/modules#the-assessments-module) stores assessments and computes task and server metrics. |
| `tariboy-module-stores` | The [Stores module](/architecture/modules#the-stores-module) manages sources, automatic builds, runnable image transfers and `image-creator`. |
| `tariboy-module-compose` | The Compose module handles team imports, team exports and first-run setup. |
| `tariboy-mail` | The [mail client](/docs/reference/mail); installers also provide its `tmail` alias. |
| `tariboy-scripts` | The agent client of the [`scripts` plugin](/docs/plugins/built-in/scripts); installers also provide its `tscripts` alias. |
| `tariboy-module-scripts` | The core module [`scripts`](/docs/plugins/built-in/scripts): the daemon starts it from beside `tariboyd`. It has no command link of its own. |
| `tariboy-shim` | Runs [one harness iteration under a watchdog](/docs/architecture/shim). |
| `tariboy-store` | A standalone [image registry](/docs/binaries/store) server. |
| `tariboy-plugin-telegram` | The Telegram module for agent mail and forum commands. |
| `tbox` | A standalone [image runner](/docs/binaries/tbox): builds an image and starts an ordinary Claude Code, Codex or OpenCode session with it, with no daemon. |

All of them carry the same version. A release ships every binary except
`tariboy-store` in the Desktop package and in the server archives, so the
Desktop CLI install, a remote host install and `tariboy update` provide
`tariboy`, `ttasks`, `tmail`, `tbox` and the rest together.
The thirteen programs in a release provide eleven managed command links,
including the aliases `ttasks`, `tmail` and `tscripts`. The five `tariboy-module-*`
executables sit beside `tariboyd` without managed links. The Telegram module keeps
its `tariboy-plugin-telegram` link. The source targets
`make install` and `make server-install` also install `tariboy-store`.
The former copies all fourteen programs directly into `~/.local/bin` and
adds three aliases. The latter installs a versioned set with twelve links.

`make build-core` builds only `tariboyd`, `tariboy`, `tariboy-shim` and
`tariboy-mail`. Use an empty output directory to avoid discovering siblings
from an earlier build. On a fresh installation this set runs agents,
iterations, mail and groups without Tasks, Scripts, Assessments, Stores or
Compose. With the full set, `tariboyd --modules=off` skips all modules and
plugins. The CLI still has offline help for Tasks, workflows, assessments,
metrics, Stores, teams and onboarding. The [`tariboy compose`](/docs/binaries/compose)
commands read and validate files locally. The daemon links no module package.

At startup the daemon installs or refreshes the Telegram plugin and every
`tariboy-module-*` core module from its sibling binaries; see
[Core and modules](/docs/architecture/modules#core-modules-at-daemon-start).
Optional external plugins and modules are built and distributed
independently.

`make build` does not embed agent image sources or skills. On a full
installation, Compose sets up the default Store and starter image through
the daemon. To register the Store manually, choose **Add tariboy Store**
on the Stores page or run
`tariboy store add tariboy https://github.com/alekzonder/tariboy-store.git`.
Build the desired image on each daemon that needs it. The daemon synthesizes only the
reserved empty `bare:latest` image.

## Client/daemon version drift

`tariboy` and the [agent tool scripts](/docs/binaries/agent-tools) read the
`X-Tariboy-Version` header the daemon stamps on
[every response](/docs/architecture#version-reporting). When that version differs
from the client's own build, the client prints a warning naming both versions and
its own path, strictly on **stderr**. It does not
change stdout or the exit code, so output parsing is unaffected. A daemon old
enough to send no header produces no warning.

This matters because packaged skill scripts and the agent `tasks` / `i-am-done`
compatibility shims execute from the active image's `image/skills` directory: without the warning,
a script too old to know a newer flag looks like it simply did nothing.
`scripts/whoami.sh` prints both `client_version` and `daemon_version` for exactly this
reason — it is the first command to run when the tools behave strangely.

The authoritative operator command list is generated from the binary
(`tariboy --help-json`) and documented in the
[command reference](/docs/reference/commands).

Queue agent pools and triggers are configured with the operator `ttasks` client
or operator REST, and pools also through [`tariboy compose`](/docs/binaries/compose).
Workflow images are built and stored with `tariboy workflow`; see
[Workflow images](/docs/workflow-images) and
[Task workflows](/docs/task-workflows).

## The three command surfaces

<CardGroup>
  <Card title="Operator commands" href="/docs/binaries/operator-cli" icon="user-cog">
    `tariboy <group> <command>` — run by a human or CI against the daemon.
  </Card>
  <Card title="Agent capability scripts" href="/docs/binaries/agent-tools" icon="wrench">
    Packaged skill-local scripts — run *inside* an agent over its per-agent socket.
  </Card>
  <Card title="Native Tasks" href="/docs/tasks" icon="list-tree">
    `ttasks <verb>` — Native Tasks for operators and identity-bound agents.
  </Card>
</CardGroup>
