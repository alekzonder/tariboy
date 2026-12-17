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
| agent | create, get, update (replace settings), list, assign, start, stop, remove |
| iteration | start, get, list, status, logs, attach, resize, cancel |
| image | build, inspect, list |
| mail | send, reply, list, read |
| module | preview, install, list, inspect, enable, disable, restart, logs, uninstall |
| daemon usage | Query enabled proxy accounting |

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
