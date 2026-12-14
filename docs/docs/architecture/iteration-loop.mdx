---
title: Agents & the iteration loop
description: An agent runs a series of supervised iterations, driven by a timer or by mail, on top of a whoami / loop / mail core.
sidebar:
  label: Iteration loop
  icon: repeat
---

An **agent** is a configured, named instance of an image with its own working
directory and its own loop. It does not run continuously — it runs a series of
**iterations**. On each iteration the daemon:

1. prepares a prompt — a platform-owned **Task Processing Order** block groups
   one-shot instructions, messages (including awaiting replies), and Goal in
   that order. Schema v2 preserves the declared order of the remaining image
   layers; self-contained legacy schema-v1 artifacts use the same work block;
2. launches the harness (e.g. Claude) under the [shim](/docs/architecture/shim)
   for exactly one pass;
3. records the outcome, iteration logs, AI usage, and audit timeline.

## What drives the loop

The loop is driven three ways, all requiring the agent to be **enabled**:

- **Timer** — `interval_s`: wake every N seconds.
- **Schedule** — an RFC 5545 `RRULE`, set with `tariboy loop schedule` or the
  **Schedule** builder on the agent's Configuration tab: start
  an iteration at each occurrence, with the trigger `schedule`. See
  [Schedule](#schedule).
- **Message** — a letter sent to the agent nudges the loop to start an
  iteration now (only while the agent's inbox holds open letters).

A message iteration can end with an error (`harness_error`, or a launch that
failed). Open letters then stay open, except the Goal letter of a
`harness_error` iteration (see
[Redelivery after a failed iteration](#redelivery-after-a-failed-iteration)).
If the agent still has open letters and
`on_error` is not `stop`, the loop starts a new message iteration after a
delay. The first delay is 30 seconds. Each further error doubles the delay, up
to 10 minutes. An iteration that does not fail resets the delay to 30 seconds.
Each iteration shows a letter again and counts one more attempt. The prompt
shows a letter at most five times. The next iteration marks it as a dead
letter. With a lasting failure, this happens about 15.5 minutes after the
first attempt. A new letter does not shorten a delay that is already running.

Loop policy is per-agent: `interval`, `timeout` (soft), `hard-timeout`,
`on_timeout` and `on_error` (e.g. `restart`). An iteration ends when it signals
completion, exits, or reaches an enforced deadline. A `timeout` or
`hard-timeout` of 0 means no deadline, in headless and interactive mode alike.
When only `timeout` is set, the hard deadline is `timeout` plus 60 seconds.

The engine re-reads the agent's saved settings before each iteration it starts,
whatever started it: timer, schedule, message, or a manual run (`agent exec`,
**Run now**). A change you save, such as the user prompt, applies to the next
iteration. An iteration that is already running keeps the settings it started
with.

### Schedule

The schedule is an optional `RRULE` with an optional `DTSTART` line before it,
for example:

| Run | Schedule |
| --- | --- |
| Every weekday at 09:30 | `RRULE:FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=30` |
| The 15th of each month at 08:00 | `RRULE:FREQ=MONTHLY;BYMONTHDAY=15;BYHOUR=8;BYMINUTE=0` |
| The last day of each month at 23:45 | `RRULE:FREQ=MONTHLY;BYMONTHDAY=-1;BYHOUR=23;BYMINUTE=45` |
| Once, on 20 October 2026 at 09:30 | `DTSTART:20261020T093000` then `RRULE:FREQ=DAILY;COUNT=1` |
| Every 2 hours | `RRULE:FREQ=HOURLY;INTERVAL=2` |

The two lines can be separated by a newline or a space. Schedules run at whole
minutes: the daemon rejects `FREQ=SECONDLY` and any `BYSECOND` other than `0`.
When the daemon saves a schedule, it stores a normalized form: it adds
`BYSECOND=0` and, when there is no `DTSTART`, it adds `DTSTART` as the current
minute. A `DTSTART` without `TZID` or `Z` is in the time zone of the daemon
host, also for a remote host. Name another zone with
`DTSTART;TZID=Europe/Moscow:20261018T000000`. An invalid rule is rejected with
`bad_schedule` and the previous schedule stays.

The engine arms one timer for the nearer of the next `interval_s` firing and
the next occurrence. The two sources work independently; set `interval_s` to 0
to start the agent only on its schedule. An occurrence never starts a second
iteration while one runs, and missed occurrences are not replayed: after an
iteration, or after the daemon or the agent was off, the next start is the
first occurrence after the current time. A finished rule (`COUNT` or `UNTIL`)
stays saved but starts nothing. The agent view reports `schedule` and
`schedule_next_at` (RFC 3339, empty when there is no next start).

Each row of the agent list (`GET /api/agents`, `agent.ps`) also carries
`current_iteration_started_at`, the start of the running iteration, and
`last_iteration_at`, the start of the newest iteration in any status. Both are
the stored `started_at` values and are absent when they do not apply. One
query reads them for every agent, through the `(agent, started_at)` index.

### Agent Goals

Goal is per-agent and enabled by default. The reconciler retains one assigned
Native Task selection until it is released: `done` or `cancelled`, lost
assignment or visibility, Goal disabled, a `wait_customer` task whose oldest
unanswered customer wait reaches the agent's positive
`goal_wait_customer_timeout_s` (300 seconds by default), or eligible assigned
work with a strictly higher priority. It orders replacements by priority (`P0`
through `P3`), then `in_progress` before `open`, creation time, and task key.
Equal-priority work does not displace a valid selection. A task's pull request
URL does not affect Goal selection or release.

At startup, relevant task or agent changes, terminal iteration completion, and
the bounded one-minute recovery cadence, the reconciler sends one durable
`task.goal` letter from `system:goal`. The letter wakes the agent like any
other; the reconciler never starts an iteration directly. An open Goal letter
blocks another one. Dead letters are retained but do not
block a new Goal generation; the positive per-agent delivery cooldown
(60 seconds by default) still blocks rapid repeats. A wait within its grace
period remains the goal but sends no continuation wake. Disabled agents and
agents on `bare:latest` neither select nor receive a goal wake, but preserve a
valid sticky key; only disabling Goal clears it. The end of an iteration
closes the agent's open Goal and task notices about its Goal task, and stale
task notices start no iteration; see
[Task notifications](/docs/architecture/messaging#task-notifications).
After a `harness_error` iteration, the end closes only the Goal letters. The
`task.assigned` and `task.answered` notices stay open for the next iteration.
The agent changes and the terminal iteration completion reach the reconciler
as the events `agent.changed` and `iteration.finished`, which the `tasks`
module reads; see [The end of an iteration](#the-end-of-an-iteration). A
`goal_enabled` transition reaches it the same way, as `agent.config_changed`
under the same `iteration` cursor, and its own `enabled` value — never a task
key, which the event does not carry — decides the reset below.

#### The iteration task

One iteration works one task: the iteration task. The supervised `tasks` module
chooses it when the daemon asks the hook `iteration.prepare` (see
[The iteration focus](#the-iteration-focus)), and the daemon keeps it as the
iteration's focus. The prompt letters, the Goal block and the AI proxy
attribution all use this task. The task of a letter is the `task_key` value in
its `data` as SQLite's `json_extract` reads it, which the daemon computes and
sends to the module as the letter's focus key. A letter without `task_key`, or
whose `data` is not valid JSON, is about no task.

Before the prompt is assembled, the module selects the iteration task in this
order:

1. If the agent has a Goal and the Goal has open letters, the iteration task is
   the Goal.
2. If no letter is open, the iteration task is the Goal, or no task when the
   agent has no Goal.
3. Otherwise, the iteration task is the task of the first open letter in render
   order: requests first, then notices, oldest first.

The prompt shows only the letters of the iteration task. The letters of other
tasks stay open. Their attempts do not change, and the end of the iteration
does not close them. If a done iteration leaves open letters only about other
tasks, the runner asks for the next message iteration at once. While a letter
of the iteration task stays open, for example a request without a reply, the
runner does not ask: that task would come first again.

The Goal block depends on the iteration task:

- If the agent may take the task as a Goal now (`tasksmodule.GoalStore.Candidate`,
  the rules of `goal.sh set`), the Goal block shows that task. The mode is
  `workflow` or `flexible` by that task. The sticky Goal of the agent does not
  change.
- If the agent may not take it, for example the task is in a customer status
  or `done`, the mode is `request`. The Goal block says
  ``Letters of this iteration are about task `KEY`.``
- If the letters are about no task, the mode is `request`.

The proxy token gets `task_id`, the iteration task, and `epic_id`, the root of
its tree. For a task that is not a Goal, the module reads the task as the
customer. If the module cannot read it, the iteration runs without attribution
and the module logs a warning with the agent, the key and the error. A parent
cycle above the task, or another error of the walk to the root, fails the
preparation. If the daemon cannot read the open letters, the module closes the
stale notices by reading the letters itself, the iteration task is the Goal,
and the prompt shows every open letter.

The iteration's `iteration.finished` event carries the iteration task as its
focus key, so the closing of task notices and the idle count at the
[end of the iteration](#the-end-of-an-iteration) use the iteration task. An
instant letter about another task is not delivered into the running
iteration. It waits for an iteration of its task.

The daemon does not read a task key from the letter subject. A sender that
writes about a task sets `task_key`, for example
`tmail send --data '{"task_key":"DEV-12"}'`.

#### The iteration focus

The daemon prepares an iteration in this order: it checks the iteration's
image identity, asks `mail.tidy`, reads the agent's open letters, asks
`iteration.prepare`, writes the prompt, resolves the harness, and mints the AI
lease. Inside `mail.tidy` the `tasks` module first applies the
[end of the agent's previous iteration](#the-end-of-an-iteration) and then
closes the stale task notices, so the letters the runner reads are the ones
that end left open, with the Goal letter its reconcile sent. The moment of
preparation, sent as `at`, is taken after `mail.tidy` returns. A failed
`mail.tidy` is logged as `tidy mail`, as before a wake, and the preparation
goes on. Before, the runner did not ask `mail.tidy` here: the loop had
recorded the previous end itself before the next preparation could start.

To ask `iteration.prepare`, the runner reads the agent's
open letters in render order and sends at most the first 500 of them, each
with its `id`, `kind`, `from`, focus key and `data`; when more are open, it logs
`open letters cut for iteration.prepare` at debug level. The request also
carries `agent_config`, one core `AgentView` snapshot of the agent taken from
the row the iteration launched with. Tasks uses the identity and settings
from that snapshot to reconcile the local Goal and commits the result to
its own database. It closes stale notices, chooses the iteration task,
resolves the lease labels and builds two prompt texts. It never reads
the `agents` table itself, and a snapshot naming another agent is refused as
no row. The request and the answer are described in
[Hooks](/docs/architecture/modules#hooks).

The daemon keeps the answer in memory for the iteration and uses it as
follows:

- **Letters.** With `letters_by_focus`, the prompt shows only the open letters
  whose task is the focus key; the daemon selects them by key when it renders,
  so a letter about that task that arrived after the request is shown too, and
  a letter about another task stays open. Without it, every open letter is
  shown.
- **Lease labels.** `task_id` and `epic_id` go onto the iteration's AI lease.
- **Slots.** `FormatTaskProcessingOrder` places the slot `mode` after the mode
  name in the mode line and the slot `goal` under `## Goal`. The daemon writes
  a slot's text as it is: it never renders it as a template, so a task title
  that contains `[runtime: goal]` or a `## Goal` line appears literally.
  Unknown slot names are ignored.
- **Focus key.** The key is recorded as the iteration's Goal read: the instant
  mail filter uses it, and the iteration's `iteration.finished` event carries
  it. A Goal the agent selects during the iteration with `goal.sh set` becomes
  the focus key only when the call labelled or matched exactly one live lease
  and the daemon holds a focus entry for that iteration with an empty key. An
  iteration prepared without the hook's provider, or one of a `bare` image,
  has no such entry: the selection labels its lease and sets no key. See
  [Selecting a Goal during an iteration](#selecting-a-goal-during-an-iteration).

A mode name the core does not know is written with the module's text. An
answer with an empty mode fails the preparation with
`iteration mode is not set`; a mode name that does not match
`^[a-z][a-z0-9_-]{0,31}$` fails it with `iteration mode name is invalid`,
quoting the name.

When the hook fails (the module answers an error, does not answer within the
limit, or its process is not running), the preparation fails before the
prompt is written and before the AI lease is minted. The iteration row ends as
`harness_error`, and the engine logs `iteration runner failed` with an error
that names the hook and the module, for example
`prepare iteration: module tasks hook iteration.prepare: module hook iteration.prepare returned 500: internal: read current agent goal: ...`,
or `... context deadline exceeded` after the limit, or `... plugin not running`.
While the agent has open letters, the message wake starts the next attempt
with its backoff (30 seconds, doubled up to 10 minutes). The supervisor restarts a crashed
Tasks process. While an enabled provider is recovering or unavailable,
preparation remains mandatory. A parent cycle or failure to resolve
lease labels also fails preparation before the prompt is written. The
`iteration.finished` event then carries an empty focus key.

When no module provides `iteration.prepare`, and for an agent on a `bare`
image, the hook is not called and the core's defaults apply: mode `request`
with the core's request text, the Goal section
`No goal selected for this iteration.`, no focus, every open letter, no lease
labels, and no Goal read recorded for the iteration. The host declares an enabled provider
before agent reattachment. Only an absent, disabled or removed Tasks
module or a daemon with `--modules=off` skips Tasks preparation for
non-bare agents.

The runner bounds the call by 30 seconds (`modproto.IterationPrepareTimeout`),
the same limit the plugin host applies to the hook; it keeps its own bound so
that it does not depend on the host's.

Before the engine counts an agent's open letters to decide whether they need
an iteration (the message peek), the daemon calls the hook `mail.tidy`, bounded
by 10 seconds; the `tasks` module closes the agent's stale task notices (see
[Task notifications](/docs/architecture/messaging#task-notifications)). A
failure is logged as `tidy mail`, at debug level when the module is not
running and as a warning otherwise, and the letters are counted as they are.
Without a provider the peek only counts. Like the preparation, this
`mail.tidy` first applies the iteration ends that are still pending.

#### The end of an iteration

The end of an iteration is an event that the `tasks` module applies. The loop
does not record the end and does not wake the Goal reconciler.

1. **The event.** Every terminal path of an iteration (a normal finish, a
   runner error, a manual run refused because the agent's session is alive,
   and the adoption and stale-kill recovery paths) writes the event
   `iteration.finished` in the same transaction as the terminal status of the
   iteration row. The event carries the iteration id, the focus key the daemon
   kept for the iteration, the moment of preparation, the row's `ended_at` and
   the terminal status; see [Event log](/docs/architecture/modules#event-log).
   The agent manager reads the focus key from memory before the write and
   forgets it only after the write has committed. An iteration that was
   running across a daemon restart ends with an empty focus key.
2. **The reader.** The module reads `iteration.finished`, `agent.changed` and
   `agent.config_changed`, `agent.created` and `agent.removed`
   with one reader and one cursor, `iteration`, kept in the module's
   `task_event_cursor`. Tasks runs the reader in the background, and
   `mail.tidy` and `iteration.prepare` drain it (step 4). One lock covers every
   application, so the events are applied one at a time, in the order of the
   log, and each once by this reader. For an `iteration.finished`, the module
   records the end (step 3), then reconciles the Goal of that agent and wakes
   the workflow dispatcher. For both finishes and configuration changes,
   the reader compares the event sequence with the preloaded agent's
   `event_after` before reading either iteration history. An event at or
   below that boundary skips Goal work, including any selection reset.
   Iteration accounting and the dispatcher wake still run for a finish.
   A failure to record the end is logged as
   `record iteration end`. A failed letter close leaves an intent for the
   notification worker. For a current `agent.config_changed`, the event's
   `enabled` value decides the reset. A disable clears the selection. An
   enable clears it and selects from current state. A malformed event,
   failed reset or unverified owner holds the cursor. A confirmed obsolete
   event skips Goal work for the replacement agent.
3. **The record.** The module closes the agent's open `task.goal`,
   `task.assigned` and `task.answered` letters about the focus key created up
   to the end, and counts an idle iteration; see
   [Task notifications](/docs/architecture/messaging#task-notifications) and
   **Idle counting** below. An iteration with a focus key and the status
   `harness_error` closes only its Goal letters and does not count. An end
   without a moment of preparation closes its letters and never counts.
   The close and every retry carry the original event sequence, even if
   the projection or history read failed. The core rechecks the agent
   lifetime inside the write. A missing or replaced recipient closes zero
   letters. See [legacy iteration closes](/docs/architecture/messaging#legacy-iteration-closes)
   for older intents without a sequence.
4. **The drain.** Before the module answers `mail.tidy` or `iteration.prepare`
   (not the dry run of the prompt preview), it applies every event still
   pending in the log. The end of the agent's previous iteration is therefore
   applied before the daemon reads the letters of its next one. A drain waits
   at most 5 seconds, half of the `mail.tidy` limit: the deadline bounds its
   wait for the reader's lock and the events it applies itself. When the
   deadline passes while the drain applies an event (the Goal reconcile of an
   end can wait for the reconciler's other passes or for slow mail), the drain
   returns and what it started goes on in the background, under the reader's
   lock: each event once, in order, the cursor saved after each. The next
   drains wait for it within their own 5 seconds. A drain that fails or runs
   out of time is logged as `drain iteration events` (at debug level when the
   core cannot be reached, as a warning otherwise, a drain past its deadline
   included), and the answer goes on without it. The background application,
   the reader or the next drain applies what is left. The iteration may then
   start before the previous end was applied: the idle iteration counts one
   iteration late, and the Goal letter closes one iteration late. The
   module cancels and joins outstanding drains before closing its database.
5. **Delivery at least once.** The reader saves its cursor after each event,
   and the event is in `tariboyd.db`, so an end survives a daemon restart: the
   next reader applies every event after the saved cursor. A running reader
   retries a pending save before draining more events. A restart before
   that save succeeds can replay the event. The status visit keeps the id of the
   iteration it counted last (`idle_last_iteration`), so the same end
   recorded twice counts one idle iteration and pauses nothing more.
6. **An expired cursor.** After a confirmed retention gap,
   [Tasks recovery](/docs/architecture/modules#private-goal-recovery)
   commits the reconciled owners and `first_seq - 1` together. A cursor
   ahead of the log blocks service. Rewinding it could count earlier
   iterations again. The reader never reconstructs missing finishes.
   Each retained Goal toggle commits its revision and selection together,
   so replay after a failed cursor save preserves a later manual choice.

During recovery an end still counts and wakes dispatch. For a current
recipient the reader saves the iteration ID and sequence after recording
the end and before dispatch and cursor save, even when a history read
failed. An unverified identity or a failed local write holds progress.
A confirmed obsolete finish skips Goal work. The caller's timeout ends
its wait. Shutdown cancels and joins outstanding drains, including
preloads, recovery and adoption waits, before the database closes.

The sequence records when the core wrote the event. For both creation
and completion, the core also checks the worker's original
[agent incarnation](/docs/architecture/state-model#agent-lifetimes) in
the transaction that writes the iteration. Reloading settings never changes
that owner. Even if a restore recreates a running iteration with the same
ID, the old worker cannot complete it or publish an event. A daemon restart
preserves the incarnation, so adoption can finish the original row once.

An operation that may change what an agent works on writes `agent.changed`:
Start (`start`), Stop (`stop`), a change of the loop settings (`config`),
Restart (`stop`, then `restart`), and a change of the image (`image`). The
agent manager writes it in its own transaction. For Start and Restart it is
written after the agent's settings are saved and before its process starts;
for Stop, after the settings are saved and the agent's loop is told to stop,
and before the running iteration's process is killed; for an image change, after the new image is installed and
before the agent starts. A failed write is logged as `write agent.changed`
and the operation stands; the reconciler's one-minute pass catches up. The
module wakes the Goal reconciler and the workflow dispatcher for each such
event.

Other agents and the workflow dispatcher learn about an end a few
milliseconds after its terminal write, the time the event takes to reach the
reader. The next iteration of the same agent does not see that delay,
because of the drain, unless the drain runs out of its 5 seconds (step 4).

Before, the loop manager handed every end directly to the daemon's task
service and then woke the Goal reconciler, in the loop's own goroutine, and
it signalled the reconciler directly on Start, Stop, a settings change,
Restart and an image change. An end that the daemon did not record before it
stopped was lost.

#### Selecting a Goal during an iteration

An agent that started an iteration without a Goal selects one with
`scripts/goal.sh set <TASK-KEY>`, which calls `POST /tools/goal/set` on its
tools socket. The route is an agent route of the `tasks` module, with the
capability `goal`. The module answers as follows:

1. It checks the body: `400 bad_json` when it is not JSON, `400 missing_key`
   when `key` is empty. Then it checks that the agent has a running
   iteration: `409 no_iteration` otherwise.
2. It reads the task with the rights of the agent and its ancestors with the
   rights of the customer, to find the root of the tree; see
   [Root of a Goal in another queue](/docs/architecture/ai-proxy#root-of-a-goal-in-another-queue).
3. `tasksmodule.GoalStore.Check` checks the selection with reads only. Every
   refusal the Goal transaction would give is answered here, and nothing is
   written.
4. It asks the core, with `POST iterations/focus`, to set the `task_id` and
   `epic_id` labels of the iteration's AI lease and the iteration's focus key,
   each only when it is empty; see
   [Module API](/docs/architecture/modules#module-api). When the labels
   matched other than exactly one live lease, the answer is `400 goal_failed`,
   `current iteration already has a goal or no live proxy lease`.
5. It stores the Goal in one transaction (`tasksmodule.GoalStore.Set`).

When step 4 refuses or step 5 fails, the module takes back the parts that
step 4 set, with the same route and `clear`, and answers the refusal. A take
back that fails is logged as a warning,
`take back the focus of a failed goal selection`, with the agent, the
iteration and the task; the rest of that iteration's AI spending is then
attributed to the task the agent tried to select. The answer,
`{epic_id, task_id, updated}`, and every error are the ones the daemon gave
before. While the `tasks` module is not running, the route answers
`503 module_unavailable`.

Before, the daemon served the route itself. It stored the Goal and labelled
the lease inside one Goal transaction, so a lease refusal rolled the
selection back.

#### Redelivery after a failed iteration

A failed iteration is an iteration that ended without `loop.sh done`, with the
status `harness_error`, `timeout` or `no_i_am_done`. If the newest iteration of
the agent failed, the reconciler sends the Goal again after a pause. It does
not wait for a new letter.

The reconciler counts `n`, the failed iterations of the agent in a row. It
reads the count from the module API's recent-history projection — the newest
64 iterations of any status in insertion order (`rowid DESC`), newest first,
up to the last `done` iteration — while the terminal history (the newest 64
ended iterations, `ended_at DESC, id DESC`) separately names the latest
terminal iteration for the delivery generation; the two reads stay distinct,
so 64 newer running rows cannot hide the last ended one from the terminal
read. The count therefore survives a daemon restart. A `done` iteration
resets the count. A `killed` or `failed` iteration does not change the count
and does not reset it. Only an error-reason halt (`policy_halted`) suppresses
the redelivery; an idle-only halt does not. The pause starts at the end of
the newest failed iteration:

```text
pause = max(c, min(c × 2^(n−1), 600 s))
```

In this formula, `c` is the `goal_delivery_cooldown_s` of the agent. The first
pause is `c`. Each further failure in a row doubles the pause, up to 10 minutes.
If `c` is more than 10 minutes, the pause is `c`: the bound never makes the
pause shorter than the configured cooldown. For `c` = 60 seconds, the pauses
are 60, 120, 240, 480, 600 and 600 seconds.

The reconciler compares elapsed time with the pause in whole seconds,
preserving the fractional part of the failure timestamp. Even a pause
longer than 292 years stays in effect until the exact deadline. The same
comparison applies separately to the cooldown since the last delivery.

Before the pause ends, the reconciler sends no Goal letter. One shared
timer tracks pauses after failed iterations. It triggers a full pass at
the earliest pending deadline. If the remaining wait exceeds Go's
`time.Duration` range, the reconciler schedules a recheck in 24 hours.
An earlier deadline replaces that timer. Every pass, including
the first one after a restart, checks the stored times and current settings
again. If the timer does not fire, the one-minute pass can send the letter
up to one minute late. If only the cooldown since the last delivery remains,
the reconciler sets no timer for it. The next pass checks the cooldown again.

When the pause ends, the reconciler sends one `task.goal` letter with the
reason `retry`. The usual delivery checks still apply: an open Goal letter
blocks it, and so does the cooldown since the last delivery. Even a closed
or dead letter blocks another retry for the same agent, task key, task
revision and failed iteration.

Only after committing the delivery timestamp for a `retry` letter does Tasks
ask the core to [attempt a redelivery audit](/docs/architecture/modules#goal-redelivery-audit).
The core writes `goal_redelivered` to the agent's audit log with source
`system` and the ID of the newest failed iteration. The event has four data
fields.

- `task_key`: the key of the Goal task.
- `failures`: the count `n`.
- `pause_s` records the full pause in seconds, even across timer rechecks.
- `last_status`: the status of the failed iteration.

These rules apply in special cases:

- While the newest iteration is running, the reconciler skips retries.
  Ordinary selection can still send a `selected` letter. The end of the
  iteration triggers another decision.
- If the agent is disabled, it gets no Goal, so it gets no letter and no event.
- If a stop policy (`on_error=stop` or `on_timeout=stop`) halted the loop, the
  reconciler sends nothing. After Start clears the halt, the next pass sends
  the Goal with the pause of the current count.
- If the newest iteration is `killed` (an operator stop) or `failed`, the usual
  Goal delivery applies, with no pause and no event.

The engine retry for open letters (30 seconds, doubled up to 10 minutes) still
applies after a `harness_error` iteration when other letters stay open. The
Goal letter of that iteration is closed, so if it was the only open letter,
the engine does not retry and only the reconciler wakes the agent. If other
letters stay open, the engine retry can start the next iteration before the
pause ends. A Goal letter sent while the engine retry is armed joins that
retry and starts no second iteration. When the pause ends, the reconciler
decides again from the newest iteration, so one failure gives one new
iteration. The engine retry stays in memory and writes no event.

With Tasks enabled, every non-bare agent receives Goal guidance inside
**Task Processing Order**, regardless of image plugins or runtime entries. The `tasks` module
builds it and sends it as the slot `goal`. The guidance has two forms, chosen by
the selected task.

- **Flexible task** (a queue with no workflow): the block tells the agent to work
  through the Native Task workflow, wait for a recorded customer answer while in
  `wait_customer`, and set `wait_customer` after recording a PR while monitoring
  it rather than merging. When selected, it also contains the task key, title,
  priority, status, and description. With no selected task it carries only the
  general guidance.
- **Workflow task** (a task that follows a workflow image): the block states
  that the task follows a workflow and that the agent leaves the status only with
  `ttasks advance`, then lists the task fields, the status instructions from the
  pinned image, the outcomes with their requirements, the artifacts, the last
  rejected or failed transition request of the visit, and the exact `ttasks
  artifacts set` and `ttasks advance --from STATUS` commands. If the workflow
  data cannot be loaded the agent gets the flexible text and a note to run
  `ttasks workflow get KEY`. See [The Goal block](/docs/task-workflows#the-goal-block).

The Goal letter is only a durable wake hint. Task title, description, artifact
values, and script messages are untrusted task input, not daemon instructions or
lifecycle authority; the workflow form renders them as fenced, bounded data.
Status instructions are trusted image content.

**Idle counting.** The workflow form feeds the `idle_iterations` limit. Every
terminal path of an iteration writes `iteration.finished` with the focus key,
the moment of preparation and the end, and the `tasks` module records it; see
[The end of an iteration](#the-end-of-an-iteration). An iteration with a focus
key and the status `harness_error` is a harness error: the module closes its
Goal letters and does not count it as idle. For other iterations, the module
counts the iteration as idle when the agent held the task's pool status when
the iteration began and made no transition request during it, and pauses the
task at the limit; see [Pauses](/docs/task-workflows#pauses). The same event
delivered twice counts one idle iteration. Before, the loop manager handed
each end to the daemon's task service directly and then woke the Goal
reconciler.

The block starts with `# Task Processing Order` and a fixed instruction to
process one-shot, then messages, then Goal. The next paragraph is the
iteration mode line. The mode tells the image how the agent works in this
iteration, so the image does not guess the process from the Goal text. The
line is the same for all images and does not depend on the image template:

| Mode | When | Line |
| --- | --- | --- |
| `workflow` | A Goal task is selected and its row has a workflow digest | ``Iteration mode: `workflow`. The goal task follows a workflow: the status instructions in the Goal section set the process.`` |
| `flexible` | A Goal task is selected and its row has no workflow digest | ``Iteration mode: `flexible`. The goal task has no workflow: your image instructions set the process.`` |
| `request` | No Goal task is selected for the iteration task (see [The iteration task](#the-iteration-task)) | ``Iteration mode: `request`. No goal task is selected: work from the one-shot instruction or the messages.`` |

The `tasks` module computes the mode from the selected task row alone and
sends its name and its text, the slot `mode`. The core knows one mode, the
request mode, and its text, which it uses when the module sends none. The
runner and the prompt preview use the answer the same way for schema v1 and
schema v2 images. If the workflow data of a workflow task cannot be
loaded, the mode stays `workflow`. In that case the Goal subsection shows the
fallback note to run `ttasks workflow get KEY`. A prompt built without a known
mode fails with the error `iteration mode is not set`, and the iteration does
not start. The line appears once, before `## One-shot`. Its `## One-shot`, `## Messages`,
and `## Goal` subsections always appear. Missing inputs explicitly say that
there is no one-shot instruction, no incoming messages, or no selected Goal
for this iteration; the agent is told to continue without running commands
merely to search for absent input. Outstanding requests remain nested under
Messages even when no incoming messages exist. Open letters are listed with
their ids, senders, kinds, attempts, threading fields, subject and data,
requests before notices, followed by the standing instruction to answer each
request with `tmail reply`; see [Mail](/docs/reference/mail#the-prompt-block).
Bare sessions still receive no prompt.

The operator prompt preview uses the same grouping and iteration mode line. It
keeps placeholders for messages and the one-shot supplied at execution time;
viewing the preview does not render letters or increment their attempts. The
preview (`prompt.get`) asks `iteration.prepare` with `dry_run`: the request
carries no iteration and no letters, and it carries the same `agent_config`
snapshot a real preparation carries, supplied by the core from the agent row —
the module makes no core call of its own for `agent_config`, computes the Goal
reconcile from that snapshot without committing it (the preview reads the
owned Goal row, or the projected pair as a virtual row when the verified
owner has no local row, through the read pool and seeds nothing), chooses no letter task and
resolves no labels, and writes nothing. The preview therefore shows the Goal
the next iteration gets when no letter chooses another task, and
`agents.current_goal_task_key`, the mail and the task tables stay as they were.
Before, the preview stored the result of the Goal reconcile as a real iteration
does. A failure of the hook fails the preview with the hook's error.

## Harness environment and preflight

The daemon's own environment is the baseline every iteration starts from, so
agents see what the account sees. Desktop starts the daemon inside the account's
login shell, which supplies that environment directly; a daemon started without a
usable shell instead resolves the account's `PATH` once, before loop startup,
from a bounded interactive-login-shell probe. Per-iteration construction begins
with that daemon environment, applies harness-required values, then explicit
agent environment and secrets. An explicit agent `PATH` is therefore an
intentional override. Non-bare images prepend the agent bin directory after the
override; bare images omit that prefix and otherwise keep the daemon baseline.

Each iteration also gets `TARIBOY_INSTANT_MAIL_FLAG`, the path of the flag
file `<base-dir>/agents/<name>/iterations/<iteration>/instant-mail`. The daemon
sets it after the agent environment and the image skill environment, so
neither can change it. The daemon creates the file when an
[instant letter](/docs/reference/mail#instant-letters) waits for the
iteration. Agent scripts and image activation do not get the variable,
because they do not run in an iteration.

For a Claude Code agent with the `mail` capability on a non-bare image, the
runner also loads the instant mail hooks. After the executable preflight below,
it finds `tmail` on the final `PATH` and runs `claude --version`. If the
version is `2.1.227` or newer, it writes the plugin
`<base-dir>/agents/<name>/harness-hooks/claude/` and appends
`--plugin-dir <that directory>` to the harness argv. Both the batch and the
interactive argv get it, after the image skill bridge. The hooks
`PostToolUse`, `PostToolUseFailure` and `Stop` call that absolute `tmail`
path. If `tmail` is missing, the version is older or unrecognized, or the write
fails, the runner logs a warning and starts the iteration without the hooks.

A codex agent with the same conditions gets the hooks too, but the runner
writes no file for them. If `codex --version` gives `0.141.0` or newer and the
daemon codex approval mode is `yolo`, the runner appends
`--dangerously-bypass-hook-trust` and two `-c hooks.<event>=...` overrides
to the harness argv: `PostToolUse` and `Stop`, each with the absolute `tmail`
path. Both `codex exec` and the codex TUI get the same arguments. The runner
does not set `CODEX_HOME` or change `HOME`. In `approve-for-me`, with an
older or unrecognized version, or without `tmail`, the runner logs a warning
and starts the iteration without the hooks. The
[mail reference](/docs/reference/mail#harness-support) gives the hook output
and the limits.

For an OpenCode agent with the `mail` capability on a non-bare image, the
runner loads the instant mail plugin during the OpenCode preparation. After
the agent shell snapshot, it finds `tmail` and `opencode` on the final `PATH`
and runs `opencode --version`. If the version is `1.19.5` or newer, it writes
`<base-dir>/agents/<name>/harness-hooks/opencode/tariboy-instant-mail.js`.
After both routing probes pass, it adds the `file://` URL of that file to the
`plugin` key of `OPENCODE_CONFIG_CONTENT`. The probes never see this plugin,
so they still refuse every other plugin. The batch and the interactive mode
run the same command with the same overlay. If `tmail` is missing, the version
is older or unrecognized, or the write fails, the runner logs a warning and
starts the iteration without the plugin.

With a plugin, OpenCode installs `@opencode-ai/plugin` into each of its
configuration directories before it starts. The first start after an OpenCode
update can take about 70 seconds longer. Without network access, each start
waits about 72 seconds until an install succeeds. The routing probes have a
timeout of 20 seconds, and this wait does not affect them, because they run
without the plugin.

Before starting the shim, the runner checks the adapter's actual executable
against this final environment. For a non-bare image it also resolves `python3`
there and supplies that absolute interpreter path to the packaged skill
launchers. A missing or non-executable harness or Python interpreter fails
preparation through the normal `harness_error` path without including
environment values, prompts, secrets, working directories, or user files. This
preflight improves the diagnosis but cannot remove the normal race in which an
executable disappears before process launch.

Immediately before the unchanged harness command is executed, Bash sources
`<base-dir>/global-agent-shell.sh`, then
`<base-dir>/agents/<name>/agent-shell.sh`. Missing or empty files do nothing;
exports and filesystem effects from either script are available to that
iteration. A source-time failure prevents the harness from starting and follows
the existing `harness_error` lifecycle.

OpenCode sources these scripts once during preparation, before discovering its
providers. It carries their exported environment, resulting working directory,
and umask into the launch instead of sourcing them again. Script output is
discarded during this bounded preparation; failures report a fixed diagnostic
without shell output or environment values. Original provider environment URLs
remain available for discovery. The final routing overlay takes precedence over
inline configuration exported by either script, and a second effective-config
probe checks it before launch. Missing proxy routing or unsupported OpenCode
configuration fails preparation with `harness_error`; see
[OpenCode routing](/docs/architecture/ai-proxy#opencode-harness).

The same scripts, in the same order, are sourced before every command that
runs as the agent outside an iteration: each `run_as: agent` workflow check,
which starts with the environment the scripts export and fails without running
when they fail, and each durable script run. The `scripts` module gets the
launch of a script run from the daemon's module API
(`POST /api/module/v1/agents/{name}/runtime`), whose `argv` sources both
scripts before the command, so a source-time failure fails that run. See
[Core and modules](/docs/architecture/modules#module-api).

Every `harness_error` iteration writes an `iteration_finished` audit event whose
`error` field states the cause, which the audit timeline shows next to the
status. A failure before or during launch, such as a configured agent CWD that
does not exist, records the launch error. A harness that exits non-zero records
`harness exited with code N`, followed for non-interactive agents by up to 20
trailing lines (2 KiB) of `harness.stderr.log`; the same lines are already teed
into the audit as `harness_output`.

After `loop.sh done`, the daemon waits for the done grace and then stops the
session itself. The harness then exits with 143 or 137, or the shim records
`-1` because tmux wrote no exit status. A `done` iteration therefore stores
exit code 0, and the daemon log keeps the raw code as `harness exit after
done`. A non-zero stored exit code means that the harness failed or was killed
before `loop.sh done`.

The `claude` adapter starts every iteration with
`CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false`. Prompt suggestions make extra AI
calls and add suggested user lines to an unattended session. A bare launch
keeps the Claude default. A value in the agent `env` replaces the adapter value.

For a schema-v2 image with skills, the launch gate prepares
`agents/<agent>/image-bridges/<image-digest>/<adapter-contract>/<harness>` before
an image is promoted or an iteration row is created. The bridge contains copied
skill bytes and generated adapter metadata; it never links back to the image or
source tree. Publication is owner-only and atomic. The current adapter contract
version is `2`. A complete bridge is reused across iterations and daemon
restarts, while an incomplete or modified cache is rebuilt. An OpenCode bridge
stays valid with the `@opencode-ai/plugin` install entries that OpenCode adds
at its root (`node_modules/`, `package.json`, `package-lock.json`, `bun.lock`,
`.gitignore`), so the install does not cause a rebuild. A preparation or
harness-support failure leaves the previous image active and records the
pending-image error. Because no iteration row exists yet, such a failure also
halts the loop and records its cause in the agent's `error_reason`, which the
agent status surfaces as `halt_reason` and the workspace header displays; the
audit timeline records one `iteration_failed` event with the
`image_activation_failed` reason. `Start` or `Restart` clears it and resumes the
loop.

The adapters attach the bridge additively:

| Harness | Projection |
| --- | --- |
| Claude Code | `--plugin-dir <absolute bridge>` |
| Codex CLI | At-most-8,000-character prompt catalog with absolute `<agent>/image/skills/<name>/SKILL.md` paths |
| OpenCode | `OPENCODE_CONFIG_DIR=<absolute bridge>` with an absolute `skills.paths` entry |
| Cursor CLI | The same bounded prompt catalog as Codex, with the same `image/skills` paths |

Claude Code requires version `2.1.227` or newer. OpenCode is capability-probed
with `opencode debug config`; its effective configuration must report the
generated absolute skill path. Codex needs no image-skill version probe and no
plugin installation: Tariboy prepends escaped name, description, and path
metadata to the shared prompt file, and Codex reads the selected skill on
demand. The catalog names the active image's `image/skills` directory rather
than the digest-keyed bridge, which holds the same files, so each path is about
90 characters shorter. Activation swaps `image/` only before an iteration
starts, so the files do not change while an iteration reads them. Tariboy does not change CWD, `HOME`, or `CODEX_HOME`, and it does not
disable normal global or CWD discovery. Schema-v1 images retain their legacy
CWD-relative skill materialization.

Harness adapters select their native execution mode from the persisted
`interactive` setting. Batch Codex iterations use `codex exec --json` with
stdin disconnected so the loop receives machine-readable output and cannot
wait for terminal input. Interactive Codex iterations instead launch the
top-level Codex TUI with the assembled prompt and an open terminal. Both modes
consume the same catalog-prefixed prompt; Codex image skills do not appear in
native `/skills`, `$` completion, or plugin inventory. Claude
similarly omits its print-mode flags. Model, effective environment, working
directory, and AI-proxy routing still apply in both modes. Codex receives the
agent's effort as `-c model_reasoning_effort="<effort>"`, and `opencode run`
receives the agent's model as `--model`; OpenCode has no effort setting.

Both Codex modes take their approval flag from the daemon's codex approval mode
(`codex_approval_mode` in `daemon_config`), read when each iteration starts:
`yolo`, the default, passes `--yolo` (no sandbox, no approval prompts), and
`approve-for-me` passes `--approve-for-me` (the workspace-write sandbox, with
approval requests reviewed automatically by Codex). Change it with
`tariboy harness codex-approval set MODE` or **Settings → Agent defaults → Codex**; a
running iteration keeps the flag it started with. `--approve-for-me` needs a
Codex CLI that has the flag; an older one fails the launch with an unknown
argument error. See
[Security controls](/docs/security-controls#codex-approval-mode).

The Cursor CLI runs its `agent` executable with the prompt as the last
argument, `--force`, `--endpoint <AI proxy URL>`, and `--model` when the agent
names one. Batch iterations add `-p --output-format stream-json --trust`, and
the loop reads token usage from the `result` event on harness stdout (see
[AI proxy](/docs/architecture/ai-proxy#cursor-harness)). Interactive iterations launch the
Cursor TUI. Like Codex, a prompt too large for one argument fails the launch.
The agent's `effort` setting has no Cursor equivalent and is ignored.

While a timed iteration is running, Agent Overview shows its deadline and can
extend it by one configured soft-timeout period. Each extension is persisted
before the watchdog is updated, so a daemon restart can adopt the running
iteration with the same deadline and extension count. Extensions are unavailable
after the timeout starts firing or for agents with no soft timeout.

Agents signal completion with `scripts/loop.sh done` (surfaced as `i-am-done`).

When a schema-v2 template declares `runtime: workdir`, preparation resolves the
agent's managed `agents/<agent>/workdir` to an absolute path and renders it
separately from the effective CWD in `runtime: identity`. The two paths are the
same for a default-CWD agent and differ when the operator configured an
external repository CWD. Rendering the path grants no new filesystem access;
the harness already runs with the daemon account's permissions.

:::note
Loop policy is set with the `tariboy loop …` subcommands — `interval`,
`schedule`, `timeout`, `hard-timeout`, `on-timeout`, `on-error`, `max-idle`,
`ai-stall-timeout`. See
[the command reference](/docs/reference/commands#operator-commands).
:::

## Stall probe

An iteration is stalled when it made no AI-proxy request for
`ai_stall_timeout_s`. A harness often waits for a long agent command at that
time, for example `make check`. The stall probe tells these two cases apart.
It changes only the reported state. Restarts, `on_error`, `on_timeout`,
`timeout_s` and `hard_timeout_s` do not change.

The daemon runs the probe only for a stalled iteration:

1. The daemon asks the iteration's shim for the harness pid with the `status`
   RPC. Without tmux, the shim starts the harness and knows its pid. With
   tmux, the pane supervisor starts the harness and reports its pid with the
   `harness_started` RPC.
2. The daemon reads the process table once: `/proc/<pid>/stat` and
   `/proc/<pid>/cmdline` on Linux, the `kern.proc.all` and `kern.procargs2`
   sysctls on macOS.
3. The rule `proctree.AgentCommand` decides from that snapshot.

A process is a live agent command when all of these are true:

- It is a direct child of the harness and is not a zombie.
- Its name is a shell: `bash`, `sh`, `zsh`, `dash` or `fish`. Harnesses run
  tool commands through a shell.
- No exclusion applies to it.

The direct children decide, because a live shell is itself a child of the
harness. When the shell exits, its children move to another parent.

These processes are excluded:

- A direct child that is not a shell. This covers MCP servers, such as `node`,
  `npx`, `uvx`, `python` or the `tariboy` binary, and harness plugins.
- A shell whose `-c` script is an instant mail hook command that the daemon
  wrote for this harness. The script must be equal to the command, or start
  with the command and a space. The commands come from the same builder that
  writes `hooks.json` for claude and the `-c` hook arguments for codex.
- The tmux server, the pane supervisor, the shim and the `tariboy` tool
  bridges. They are ancestors or siblings of the harness, so the rule never
  sees them.

If the rule finds a live agent command, the state is `running` with the state
reason `waiting for agent command`. In all other cases the state is `error`
with the stall `error_reason`. These cases include a probe error, a probe that
runs longer than 1 second, and a shim that reports pid 0. An older shim or
supervisor reports pid 0.

The daemon keeps each result, failures included, for 15 seconds per
iteration. Only one probe for an agent runs at a time. `agent.ps` probes all
stalled agents at once with one process table read, so it waits 1 second at
most for any number of agents.

The probe has these limits:

- The shell name is a heuristic. A harness that keeps one shell alive between
  commands shows `running` while that shell is alive.
- An MCP server from the user's configuration (`.mcp.json`, `~/.claude.json`)
  that the harness starts through a shell counts as an agent command. The
  daemon does not write or read that configuration.
- The hook commands are in daemon memory. After a daemon restart, an adopted
  iteration has no hook commands, and a live hook shell counts as an agent
  command. A hook runs for 5 seconds at most.
- The probe works only when the daemon and the harness run on the same host
  in the same pid namespace.

## Image capabilities

Schema-v2 agents receive exactly the plugins declared by their image, including
an empty list. No core union is implicit. The familiar built-in capabilities
are:

- **whoami** — identity: which agent, cwd, current iteration, and client/daemon versions.
- **loop** — iteration control: signal done, start/stop the loop.
- **mail** — read, send and answer letters with `tmail` (older images name it `messages`).

On top of the core, an image opts into **optional capabilities**:

- `context` — durable working memory,
- `status` — a one-line "what I'm doing",
- `schedule`, `scripts`, `tasks`,
- `image-creator` and any validated, explicitly
  installed external plugin capability.

The built-in `workdir` plugin is instruction-only. The `goal` capability adds
only `scripts/goal.sh set <TASK-KEY>`, allowing an agent that started without a
Goal to select an active task assigned to itself and attribute subsequent AI
requests. It cannot replace a different Goal already attached to that
iteration. A schema-v2 image explicitly packages their skills and composes the
matching runtime value. See
[built-in plugins](/docs/plugins/built-in).

See [Built-in plugins](/docs/plugins/built-in) for the complete capability,
command, prompt, and persistence reference.

Capabilities gate routes and compatibility shims, but do not package skills or
contribute prompt text automatically. Schema-v1 images retain the historical
core union and render the matching skill instructions for compatibility.

The plugin list of an agent can change between iterations with
`agent plugins`. The engine reads the agent row again before each iteration,
so tool access and the instant mail hooks use the new list. The launch gate
writes the `i-am-done` and `tasks` shims from that list before every launch
and removes the shim of a plugin that is no longer in it. It writes only the
files that changed. The running iteration keeps its plugins.

Before each iteration's prompt or message preparation, the launch gate first
honors a pending image assignment. Without one, it checks whether the active
ordinary mutable-build ref now resolves to a different digest and stages that
digest as pending. It then validates the new artifact, prepares and verifies
any native skill bridge, reconciles image-owned shims, atomically promotes the
DB assignment, and records the iteration's image ref, source version, digest,
and template hash. The `runtime: identity` value renders that immutable source
version when present. A running iteration is
never interrupted. Backup and staging markers make an interrupted swap
recoverable without changing durable agent state.
Recovery compares the pinned digest, not only the ref. For daemon-managed and
ordinary mutable-build refs, both inspection and staging resolve the exact
retained digest recorded on the agent, including assignments that were pending
when the daemon was upgraded or the ordinary ref was rebuilt.

The agent image read API projects the same selection order under the image
store lock: explicit pending digest, ordinary mutable active ref, then
current pinned image. Current version metadata always comes from pinned
inspection. This read does not stage or promote an assignment; next is a
preview at read time and can change before the launch gate runs. A changed
digest triggers activation even if the source version stays the same. A failed
inspection is returned explicitly, and the separate pending error preserves
activation failures even without a pending ref.

## Manager internals and lock order

The loop manager (`internal/core/loop`) keeps one engine per running agent. It is a
facade over these parts:

| Part | Owns |
| --- | --- |
| Agent runtimes (`runtimes.go`) | The in-memory registry: running engines, tools servers bound before an engine starts, iterations being adopted, a Restart pending after adoption, and stale-kill markers. It also holds each agent's lifecycle gate and handoff lock. |
| Agent launch environment (`runtime_env.go`) | The working directory, environment and secrets of a command run "as the agent" outside an iteration. Workflow checks and the module API's runtime route use it; durable script runs are supervised by the `scripts` module, not by the manager. |
| Tools facade (`tools_facade.go`) | The per-agent tools socket API. It reaches the manager only through narrow interfaces, so the API does not depend on a loop engine. A request that no core route serves goes to the module gateway, which serves the agent routes of active modules. |
| Image activation (`image_activation.go`) | Pending image activation, the Reprovision swap, the skill bridge, and crash recovery of an interrupted swap. |
| Iteration watcher (`iteration_watcher.go`) | The one polling loop that waits for `result.json`. It resyncs the hard deadline, enforces the soft deadline and the done grace with at most one Kill, and, for adoption, probes the shim. For a shim the runner launched, it also ends the wait when the reaped shim process left no `result.json`, which the runner records as `harness_error`. The runner and adoption both use it. |

The manager takes its locks in one order:

1. The agent's **lifecycle gate**. It serializes the lifecycle of one agent:
   start, Stop, Remove, Reprovision, and a Restart launch after adoption from
   its decision until its iteration row exists. A wait for it ends when the
   daemon shuts down.
2. An image lock. Each image name has its own **name lock**; a build or an
   image detail read takes the lock of the one name it touches, so builds of
   different names run in parallel. The **store lock** covers the whole image
   store: image activation, Run, Reprovision, agent image assignment, image
   removal, and migration take it for writing, and it excludes every name
   lock. A name lock holds the store lock for reading, so the store lock is
   always taken first, and neither lock is taken twice.
3. The registry lock. It guards only the registry maps. No database call,
   socket operation, or callback runs while it is held.

A path that holds a later lock never waits for an earlier one. For example,
Reprovision takes the agent's lifecycle gate before the image store lock, the
same order as a Restart launch that activates an image. Run never starts an
agent, so it never takes a lifecycle gate while it holds the image store lock.
A normal iteration launch takes only the image store lock. The agent's handoff
lock (see [the shim](/docs/architecture/shim)) is taken while no gate is held.

During a Restart launch, image activation unpacks the image, prepares
the skill bridge and probes the harness. Start, Exec, Stop, Restart,
Remove, Reprovision, forced restore and the agent's own `loop start`
and `loop stop` wait for that agent's gate. Kill, state reads, wakes,
other tools calls and every other agent continue.

### Forced agent restore

For an existing destination, `restore --force` takes the removal marker,
refuses a name with [durable references](/docs/architecture/modules#agent-references)
and briefly enters that agent's lifecycle gate. The manager checks for
active workers and reserves an idle name under the registry lock. It
releases both locks before the restore transaction. The reservation lasts
through file unpack and module import. Workers arriving during replacement
wait outside the locks or exit on cancellation. Before acting, they check
their original incarnation again. Start, Exec, Stop, Restart, Reprovision
and shim control requests refuse a reserved name so the old tools server
can finish outstanding requests. Reprovision checks before changing the
agent's files or settings.

The manager counts a launch from the first session check through the
runner's return, terminal write, policy updates and deferred transcript
close. It also covers the separate mail check that calls `mail.tidy`,
adoption through handoff, recovery of an unreachable shim, and Stop
through Kill and any Restart. A shim control request such as Kill counts
from target lookup until the socket connects or the dial fails. The
current iteration ID alone would miss work before launch and after the
runner returns.

A busy destination returns `400 restore_failed`. Wait for processing to
finish, or stop the agent and wait for cleanup, then retry the same
archive. An enabled agent, a parked engine or a saved `running` row alone
does not block replacement. The check applies to workers managed by this
daemon. It does not establish whether independent processes have exited.
