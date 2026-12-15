---
title: tasks
description: Use Native Tasks through the globally installed ttasks client.
sidebar:
  label: Tasks
  icon: list-tree
---

The daemon supervises `tariboy-module-tasks`. This process serves Native
Tasks, [Goal](/docs/plugins/built-in/goal) and workflows. Its client is
`tariboy-tasks`, installed as `ttasks`. The module also provides the
[agent's runtime link](/docs/binaries/agent-tools) through `agent_bins`.

## Command and identity boundary

`ttasks --version` reports its build, and `ttasks --json …` requests JSON
output. With a non-empty `TARIBOY_TOOLS_SOCKET`, `ttasks` uses only that
identity-bound agent socket and fails closed when it is unavailable. With no
such variable, it uses the host Unix daemon socket as the customer actor.
`tariboy tasks …` is the same client in operator mode only: it ignores
`TARIBOY_TOOLS_SOCKET`, so an agent that runs it sees and changes every task as
the customer.

The bare `tasks` command is a legacy, capability-controlled compatibility shim:
when the image enables `tasks`, provisioning writes it into the agent bin
directory; removing the capability removes it. New examples use `ttasks`.

Every mutation derives its author or actor from that socket. Request fields
that could forge an author, customer, principal identity, or iteration are
discarded before the task action is dispatched.

## Flexible Native Tasks

Agents can inspect, create, organize, delegate, discuss, and complete visible
work:

```bash
ttasks list --queue OPS --status in_progress
ttasks ready --queue OPS --claim
ttasks show OPS-12
ttasks create --parent OPS-12 --title "Add regression coverage"
ttasks assign OPS-12 worker
ttasks comment OPS-12 "The failing boundary is confirmed"
ttasks ask OPS-12 user:login "Which behavior should win?"
ttasks comment OPS-12 --file note.md
ttasks update OPS-12 --status in_progress --priority P1
ttasks done OPS-12
```

`comment` and `ask` read the text from `--file PATH`, or from stdin when no
text is given, so Markdown with quotes, backticks or newlines needs no shell
quoting.

The same surface includes same-queue move/reorder operations, directed blocking
relations, symmetric related links, and explicit completion despite active
descendants. Access follows task assignment, authorship rules, queue ownership,
group membership, ancestry, and scoped answer requests.

## Workflow tasks

A task in a queue bound to a [workflow image](/docs/task-workflows) follows the
image's statuses. Tasks assigns it, so `ttasks done`, `ttasks update
--status`, `ttasks assign`, and `ttasks ready --claim` are refused with
`workflow_managed`. An agent drives such a task with:

```bash
ttasks workflow get OPS-12
ttasks artifacts set OPS-12 plan --file plan.md
ttasks artifacts ls OPS-12
ttasks artifacts show OPS-12 plan
ttasks advance OPS-12 --outcome planned --from plan --message "Plan ready"
ttasks workflow runs OPS-12
ttasks workflow log OPS-12 4
```

`workflow get` lists the outcomes, the artifacts each still needs, the checks
it declares, and the last transition request. An agent may set artifacts and
advance only while it holds the task in a pool status. When the outcome
declares checks, `advance` waits for Tasks to run them: a rejection prints
`rejected:` with the check's message, which says what to fix before repeating
the advance; a failure prints `failed:` with the run to read with
`workflow log`. A holder of the task may read run logs. `ttasks workflow move`,
`ttasks cancel`, `ttasks requeue`, `ttasks queue workflow`, and `ttasks queue secret` are
operator-only and unavailable to an agent.

## Durable state and notifications

Queues, nested tasks, comments, priorities, dependencies, and answer waits are
stored in `<base-dir>/plugins/tasks/workdir/tasks.db`. Assignment, question, answer, and triage events use a
transactional outbox and are sent as ordinary letters from the principal that
caused them, so notifications survive restarts and can wake enabled agents. A
`task.question` letter is answered on the task with `ttasks comment`, which
closes the letter.

## Prompt integration

```yaml Tariboyfile.yaml
plugins:
  - name: tasks
skills:
  - dir: ../../skills/tasks
```

The packaged image skill teaches flexible Native Task operation. There is no
general Tasks runtime marker: work is queried through `ttasks`.

## Failure behavior

A missing agent capability gives `404 plugin_disabled`. With the capability,
an unavailable module gives `503 module_unavailable`, even when Tasks
is absent, disabled, removed or held off by `--modules=off`. In those four
cases operator routes return 404. An enabled module that is starting or
down returns 503 on both surfaces. Check readiness from an operator shell
with `tariboy tasks list --limit 1`. See [Operating modules](/docs/architecture/modules#operating-modules).

Domain validation
then distinguishes inaccessible tasks, revision conflicts, invalid transitions,
dependency cycles, and active descendants. Unknown client flags fail locally with exit `2`
before any request reaches the daemon.

## Related reference

- [Native Tasks](/docs/tasks)
- [Task workflows](/docs/task-workflows)
- [Command reference: Native Tasks](/docs/reference/commands#native-tasks-ttasks-)
- [Agent tools](/docs/binaries/agent-tools)
