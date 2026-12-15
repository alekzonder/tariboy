---
title: The mailbox
description: Every message is a letter from one principal to another, stored as one row of the mail table; an agent's inbox wakes its loop until each letter is answered or read.
sidebar:
  label: Mailbox
  icon: mail
---

Every message in Tariboy is a **letter** from one principal to another, stored
in one SQLite table, `mail` (service in `internal/core/mail`, schema in
`internal/core/store/migrations/0072_mail.sql`). An agent has an inbox; a letter in
it wakes the agent's loop; the agent answers it. This page is the architectural
summary; the [mail reference](/docs/reference/mail) covers `tmail`,
`tariboy mail`, the routes and debugging.

## One table, three views

A letter has a sender, a recipient, a subject, a body, a `kind` (`message`
unless the producer names another, such as `task.question` or
`script.result`), a JSON `data` object and its state. A send to several
recipients writes **one row per recipient**, each with its own id and state, so
a broadcast shows one row per recipient in the sender's Sent view.

Every mailbox is a filter over that table:

| View | Rows of principal P |
| --- | --- |
| Inbox | `recipient = P`, still open (`answered_at` and `dead_at` empty), oldest first |
| Sent | `sender = P`, newest first |
| Archive | `recipient = P`, closed or dead, newest first; dead letters are tagged |

So an operator reads exactly what an agent saw, sent and answered, and nothing
is stored beside the table "for the transport": per-recipient state lives on
the letter row. Answering never deletes a letter.

## Principals

| Principal | Who | As a recipient |
| --- | --- | --- |
| `agent:<name>` | an agent | must exist; its inbox wakes its loop |
| `user:<login>` | the customer | must be the customer login; read in the Desktop or with `tariboy mail` |
| `plugin:<name>` | a plugin | must be installed, enabled and declare `mail.receive` (type `mail-sink`), because only such a plugin has a drainer; the plugin host delivers the letter to the plugin's `/deliver` |
| `system:<component>` | a daemon component | always accepted; stored closed, because nothing reads a system inbox |
| `queue:<prefix>` | a task queue: an address the tasks module registered | must be registered; stored closed; delivered to the tasks module for [queue triggers](#queue-triggers) |
| `group:<name>` | an alias | expands to every group member except the sender |
| `<scheme>:<name>` | an address of a module that declares the scheme, such as `queue` | must be registered by that module; stored closed; delivered to the module's `/deliver` (see [Letters to a module address](/docs/architecture/modules#letters-to-a-module-address)) |

Any other recipient is refused with `unknown_recipient`, and a group whose only
member is the sender with `empty_group`. A sender must be an existing agent,
the customer, an installed plugin or a `system:*` component.

The daemon uses the configured `customer_login` for customer mail and
defaults to `user:customer` regardless of the operating system account.
A login change takes effect on the next daemon start. Existing letters
keep their original sender and recipients, and tasks keep their authors
even after the event log is pruned.
See [Customer identity](/docs/architecture/state-model#customer-identity-and-read-state).

## Requests and notices

Every letter is a **request** or a **notice**, chosen by its sender:

- A request needs an answer. It leaves the inbox when its recipient replies.
- A notice needs no answer. It leaves an agent's inbox when the agent has read it,
  and the customer's inbox when the customer archives it.

A reply goes to the original sender with subject `Re: <subject>` and
`in_reply_to` set, and closes the original in the same transaction. A reply is
a notice unless the sender marks it as a request (`tmail reply --ask`).
A subject is one line: send replaces line breaks and other control characters
with spaces, and the prompt renders a subject the same way.
Without this split every answer would be a new obligation: two agents would
answer each other until the attempt limit, and every answer to the customer
would wait in the customer's inbox.

A reply to a closed letter is recorded and reopens nothing. A reply to a
letter whose sender no longer exists (a deleted agent, an uninstalled or
disabled plugin) is stored closed, like a letter to `system:*`, and still
closes the original, so the recipient can finish the request. A reply to a
`task.question` letter is refused with `answer_on_task`: the answer belongs on
the task, and the tasks service closes the letter. The rule is not core code:
the tasks module declares it for the kind it owns in its manifest
(`mail.kinds`), with the code, the message and the `answer:` line of the
prompt, and the core applies it to every reply. See
[Letter kinds](/docs/architecture/modules#letter-kinds).

## When a letter closes

Closing sets `answered_at`. A reply also sets `answer_id`; any other close
leaves it empty and records a `close_note`.

| Recipient | A request closes when | A notice closes when |
| --- | --- | --- |
| `agent:*` | the agent replies | it was rendered into an iteration that finished successfully (`close_note = read`) |
| `user:*` | the customer replies or archives it | the customer archives it; opening it or `tariboy mail read` only marks it read |
| `plugin:*` | the plugin's `/deliver` accepts it (`delivered`) | the same |
| `system:*`, a module address such as `queue:*` | at once: stored closed | at once |
| any, `task.question` | the question is answered on the task (`task-comment:<id>`), a workflow outcome resolves it (`task-outcome:<status>`), or the customer dismisses it (`task-wait-dismissed`) | — |

An operator can archive any letter without a reply (`tariboy mail close`,
with an optional note). **Archive all** in the customer's Inbox archives every
open letter of the customer at once (`POST /api/mail/close-all`). The agent
tool has no archive: an agent answers.

A notice rendered into an iteration that ends in an error, a timeout or a kill
stays open and is rendered again next iteration, like a request.

## Attempts and dead letters

- Rendering a letter into a prompt adds one to its `attempts` in the same
  transaction that reads it. A letter whose next render would be its sixth is
  marked dead with reason `attempts` instead of being rendered.
- A letter to an agent whose open inbox already holds `messages_max_queue`
  letters (default 100) is stored dead with reason `queue_limit` and wakes
  nothing. So the limit bounds runnable work, not mail storage.
- A row whose `data` does not decode is marked dead with reason
  `decode_error`; the other letters are still rendered.
- A dead letter sits in the recipient's Archive. **Requeue** clears its dead
  state, attempts and close fields and puts it back in the inbox. Requeue is
  refused with `409 queue_limit` while the agent's inbox is at its cap; close
  letters first. A requeued request whose deadline is still ahead gets its
  deadline armed again; a passed deadline is cleared.
- Repeating an idempotency key for the same recipient returns the
  existing letter and writes nothing, provided any send condition passes.
  Native Tasks' notification outbox, schedules, the Goal reconciler,
  script results and plugins use this behavior.
- **Clear** deletes every open letter of one agent (`tariboy mail clear --as
  agent:NAME` or `POST /api/agents/{name}/mail/clear`); closed and dead
  letters stay.

Maintenance purges closed letters older than the more recent of the retention
period and `chat_retention_days` (the field kept its name), and never a letter
to a module address, such as a queue, still awaiting acknowledgement.

## Wake path

```text
Send ─▶ one row per recipient (one transaction)
     └▶ after commit: wake hook ─▶ Manager.WakeAgents(agent recipients)
                      event hook ─▶ one /api/mail/ws hint per row
                      plugin wake ─▶ drain plugin:<name> inboxes
```

The loop starts a message-triggered iteration only for a started agent whose
open inbox count is above zero; a positive `interval_s` is not needed. A
stopped agent keeps its letters open until it is started. Without Tasks,
the runner renders ordinary batches without a task filter. With Tasks
enabled, the module
selects the iteration task, the one task that the iteration works (see
[The iteration task](/docs/architecture/iteration-loop#the-iteration-task)).
The task of a letter is the `task_key` value in its `data`. The runner reads
the oldest open letters about the iteration task, requests first and notices
after them, up to `messages_batch` (default 10), and renders them into the `## Messages`
section of the prompt with the standing instruction that names
`tmail reply`. Requests the agent sent with a deadline and no answer are listed
under `### Awaiting replies`. See the [mail reference](/docs/reference/mail#the-prompt-block)
for the exact text. Letters about other tasks stay open and keep their
attempts. When a done iteration leaves open letters only about other tasks,
the loop starts the next message iteration for them. An instant letter about
another task than the iteration task waits for an iteration of its task.

## Instant delivery

An instant letter has the flag `instant`. It reaches the running iteration of
its recipient at the next end of a tool call, through a harness hook that runs
`tmail instant`. Without a running iteration it wakes the agent like any
letter. The flag uses the same `Send` path with these additions:

- Only the customer, `plugin:telegram`, and an agent that the recipient
  allows may set it. The recipient setting `mail_instant_senders` lists the
  allowed agents. When it is not set, the lead of the recipient's group may
  send. Every recipient must be an agent.
- Mail reads the loop state through the `InstantRuntime` seam, which the loop
  manager implements. A letter to an agent with a running iteration starts
  `waiting`, and the manager creates the flag file of that iteration. A letter
  to an agent that starts iterations on its own starts `queued`. Any other
  letter starts `stopped`. One function, `agentIterates`, decides whether an
  agent starts iterations on its own.
- `POST /tools/mail/instant` takes the waiting letters once. It adds one
  attempt to each, with the same limit of five as the prompt render. The
  prompt render marks an instant letter `read`, and a dead one becomes
  `not_delivered`. After `loop.sh done` it takes nothing and keeps the flag
  file, so a `Stop` hook cannot continue a finished iteration.
- Claude Code 2.1.227 or newer runs `tmail instant` from the hooks
  `PostToolUse`, `PostToolUseFailure` and `Stop` in both modes. `tmail` prints
  the hook JSON itself (`--format claude-post-tool-use`,
  `claude-post-tool-use-failure`, `claude-stop`). The letter text reaches the
  model only as hook output. A long tool call holds the letter, and model
  output without a tool call is not stopped.
- Codex 0.141.0 or newer in the `yolo` approval mode runs `tmail instant` from
  the hooks `PostToolUse` and `Stop` in both modes (`--format
  codex-post-tool-use`, `codex-stop`). The runner passes the hooks as `-c`
  overrides with `--dangerously-bypass-hook-trust`, so no file goes into
  `CODEX_HOME`, `~/.codex` or the repository.
- OpenCode 1.19.5 or newer runs `tmail instant --format opencode-tool-after`
  from a Tariboy plugin with the hook `tool.execute.after`, in both modes. The
  plugin adds the printed text to the result of each successful tool call.
  OpenCode does not call the hook after a failed tool call, and it has no hook
  at the end of a turn. In these cases the letter stays `waiting` for the next
  successful call or the next prompt.
- An older Claude Code, an older codex, an older OpenCode and codex in
  `approve-for-me` read the letter in the next iteration.
- At `done`, the runner closes the notices that a hook delivered in the
  iteration, as it closes the rendered notices.

The web UI and Desktop render one mailbox. Its form sets the flag with the
**Deliver to the current iteration** switch when the customer writes to an
agent. The list tags an instant letter `instant`, and the letter card shows a
**Delivery** field with the `instant_state` of the letter. The
[Web UI mailbox](/docs/architecture/web-ui#mailbox) section describes them.

The [mail reference](/docs/reference/mail#instant-letters) gives the rules,
the states, the hook command, the block format and the harness table.

## Producers

Every producer writes through the one `Send` operation, so the Inbox and Sent
views never miss a letter. The producers of Native Tasks, the task
notifications and the Goal letters, are part of the supervised Tasks module:
they send through the module API (`POST mail/send`), which calls the same
operation.

| Producer | Sender → recipient | Kind | Request or notice |
| --- | --- | --- | --- |
| Native Tasks notifications | the principal that caused it (the asker, the assigner, `system:workflow`; `system:tasks` when the core answers `unknown_sender` because that principal no longer exists) → the agent or the customer | `task.assigned`, `task.question`, `task.answered`, `task.triage` | `task.question` is a request closed by the answer on the task; the others are notices |
| Goal reconciler | `system:goal` → the agent | `task.goal` | request: the reply is the agent's report on its Goal |
| Script results | `system:scripts` → the owning agent | `script.result` | request |
| Schedules | `system:schedule` → the schedule's recipient (default the owning agent) | `schedule.fire` unless the template names another | request unless the template sets `notice` |
| Request deadlines | `system:schedule` → the requester | `deadline`, `data.request_id` | notice |
| AI proxy budget | `system:proxy` → the agent | `budget.warn` | notice |
| Operator or Desktop | the customer, or `--as` another principal → anyone | `message` unless given | request unless `notice` |
| Agents | the calling agent → anyone, through `tmail` | sender's choice | sender's choice |
| Telegram | `plugin:telegram` → the mapped agent | `message` | request |
| Plugin workflow event | `plugin:<name>` → `queue:<prefix>` | plugin's choice | stored closed |

A request with a deadline sent by an agent arms a one-shot schedule keyed on
the request letter's id; the reply or archive that closes the request cancels
it in the same transaction. When the deadline passes first, the requesting
agent receives the `deadline` notice. A deadline on a request from any other
principal is stored but arms nothing.

### Goal delivery

The per-agent Goal reconciler sends `task.goal` with the selected task key and
the reason `selected`, `iteration_completed` or `retry`. The
`iteration_completed` pass runs when Tasks applies `iteration.finished`,
right after it records the end. Its idempotency key includes
the agent, task key, task revision and terminal iteration identity, so recovery
and repeated scans do not duplicate a generation. An open Goal letter
suppresses another one. A dead one allows a new generation. A positive
per-agent cooldown (60 seconds by default) still suppresses rapid repeats.
The letter wakes the agent. Disabled agents or disabled loops receive no
new Goal letter.

If the newest iteration in the recent history ended in `harness_error`,
`timeout` or `no_i_am_done`, the reconciler uses `retry` after the failure
pause. It uses that iteration's ID even when processing an older event.
A policy halt suppresses the retry. An existing letter with the same
idempotency key, even closed or dead, also suppresses it.

Every Goal send, including a retry, carries the agent incarnation and
Goal configuration revision from the view that prompted it. The core
[checks both values](/docs/architecture/modules#routes) before it can
return a duplicate or insert a letter. Tasks requires confirmation of
one matching letter. A conflict or a lost reply leaves the delivery
timestamp untouched and requests no audit. A later pass can use the
same idempotency key.

Only a retry requests a [redelivery audit](/docs/architecture/modules#goal-redelivery-audit).
A letter stored dead because the inbox is full counts as sent. Tasks
commits the delivery timestamp before requesting the audit. If that
commit fails, the letter can exist without an audit entry.

During [Tasks recovery](/docs/architecture/modules#private-goal-recovery),
replay queues sequenced iteration closes locally. Only a matching lifetime
can suppress notices still awaiting publication. The supervised child waits
for [both registrations](/docs/architecture/modules#supervised-tasks-startup)
before sending mail or receiving queue letters. The publisher sends due
notifications and finishes a pass over due closes before the first Goal
send. A successful delayed close wakes the reconciler again.

Private Goal scans use the saved completion ID ahead of terminal history.
Cooldowns, lost replies and transient errors leave the completion pending.
A matching delivery or an ineligible Goal retires it. If the exact key
already names a matching letter, the reconciler can restore its original
creation time without moving the delivery timestamp backwards or issuing
another audit. A retry for a different failed iteration keeps its own
key and leaves the pending completion intact.

### Task notifications

Task notifications are letters, and the task stays the source of truth:
mentions, waits and answers live on the task. A `task.question` letter is
answered on the task (`ttasks comment`, or the task drawer in the Desktop);
when the wait resolves, the tasks service closes the matching open question
letters with `close_note = task-comment:<id>`, for an agent recipient and the
customer alike. Tasks identifies the asker by `data.from`, so a question
sent as `system:tasks` closes too. The transaction that resolves the wait
records the exact close request in `task_mail_close_outbox`. Just after
commit, the command tries to close published letters by ID through
`POST mail/close`. For a send still in flight, the request names the task
and the `tn-` notification ID in `data.notification_id`. The publisher sends
due notifications before running those closes and retrying failed closes.

A failed close leaves the command successful. The worker retries with
backoff. If the reply is lost or Tasks stops before deleting the intent,
the publisher retries the same filters after restart. An explicit
`closed: 0` confirms a retry when the first call already closed the letter.
Tasks deletes only the confirmed intent. A malformed confirmation leaves
it pending. The original close note stays intact and a later question by
the same asker stays open.

When a recipient no longer exists, Tasks marks the notification failed in
the outbox with `last_error` and stops retrying it. A workflow outcome
that resolves the customer's open wait closes its question letters with
`task-outcome:<status>`. When the customer
dismisses a question without an answer (`tasks.waits.dismiss`), its letters
close with `task-wait-dismissed`, and each asker gets a `task.answered`
letter that says no answer is needed.

A `task.question` goes only to a principal that exists: a registered agent, or
the customer login. Tasks loads `GET agents` and `GET groups` through the
authenticated module API before the transaction. If either projection is
unavailable or malformed, the operation fails before writing anything.
A mention ends at the last letter or digit of the name,
so punctuation after it is not part of the principal. A comment that mentions
a missing principal sends no letter, and `ttasks ask` on a missing principal
fails with `principal_not_found`. See
[Questions and notifications](/docs/tasks#questions-and-notifications).

A task letter names its task in the subject, the key and then the title, for
example `Question on DEV-1: Ship the release`. Its `data` carries `task_key`
and `task_title`. The title is the one the task had when the letter was sent.
The body of a `task.question` or `task.answered` letter starts with one line,
for example `agent:dev asked for an answer on DEV-1`, then an empty line, then
the full text of the comment. The comment is Markdown, and the Mailbox shows it
as Markdown. A `task.question` from a workflow customer status carries the
workflow's comment. The `task.assigned` and `task.triage` bodies are one line
with the key and the title.

When an iteration with focus key `T` ends, the core writes
`iteration.finished`. Tasks uses its sequence in `if_recipient.source_seq`
to close open `task.goal`, `task.assigned` and `task.answered` letters about
`T` created up to the end, with `close_note = iteration-end:<iteration>`.
A harness error closes only Goal letters. The core closes nothing if the
target has gone or the event predates the current agent, even when a
restore preserved the letter ID, task key and creation time.

The module applies the event in the background and before it answers
the next `mail.tidy` or `iteration.prepare`. If that drain fails or runs
out of its 5 seconds, work already started continues in the background.
See
[The end of an iteration](/docs/architecture/iteration-loop#the-end-of-an-iteration).
Tasks calls the module API to close letters before the Goal reconciler
runs. If the call fails, the notification worker retries it with the original
event sequence, including after a restart. Idle accounting still runs.
A successful zero count completes the close. Tasks suppresses unpublished
assignment and answer notifications only if the agent view captured
before applying the event places it after the agent's lifetime boundary.
A harness error leaves those notifications pending.
The Goal reconciler sends a fresh `task.goal` only when `T` still needs
the agent.

Before counting open letters for a wake or rendering them in a prompt,
the daemon also closes those three kinds when their task is `done` or
`cancelled`, is assigned to another principal, is paused, or is in a
workflow status that no pool owns, with
`close_note = task-not-assigned-work`; a `task.answered` closes this way only
when its recipient is the task's assignee. Neither rule closes a
`task.question`. The tasks module makes both checks: before a wake through the
hook `mail.tidy`, and before a prompt inside `iteration.prepare`, over the
open letters the daemon sends with the request (see
[The iteration focus](/docs/architecture/iteration-loop#the-iteration-focus)).
The check before a wake reads at most 500 open notices, the oldest, and
the 500 newest too when more are open. The rest wait for a later check.
The private module API listens before agents resume. Until the first
successful read, a check retries an unreachable core for up to 5 seconds.
A refusal returns immediately. After the first success, unreachable reads
also return immediately. The check reads the notices with `GET mail/letters`,
identifies stale ones from the task tables and closes them by id with one
`POST mail/close`. An unreachable core leaves all notices open and produces
a debug log entry. The next peek checks again.

### Legacy iteration closes

Older iteration-end requests in `task_mail_close_outbox` lack a source
sequence. Tasks produced the same requests before and after the core
started recording `iteration.finished`. Even a single exact
match in the entire event log could belong to a replacement. Recovery
never infers the sequence from history or advances the iteration cursor.

For each due batch with these requests, Tasks reads the complete agent
registry, including disabled agents, over the authenticated module API.

- If the recipient is absent, including from an explicit empty list,
  Tasks sends the original filters with a temporary `source_seq: 0`.
  Even if an agent appears before the write, this cannot close its mail.
  Only an explicit `closed: 0` confirms the intent.
- If the recipient exists, even with `event_after: 0`, or the registry
  cannot establish absence, the intent stays pending with `last_error`
  set to `iteration close recipient lifetime unknown`. The warning names
  only the intent ID. The worker backs off that row and continues. An
  affected notice may remain open indefinitely.
- An unreachable core stops the pass without counting an attempt.
  Malformed requests, including a zero sequence on disk, retain the
  ordinary per-row error and backoff. Other closes, including by ID,
  keep their own filters.

Retries preserve the original request bytes, ID and creation time.
Each retry checks absence again, including after restart. A missing
reply or a failed call leaves the intent pending.

## Groups

Group membership is the data `group:<name>` expands over; groups create no
mailboxes of their own. `tmail send --to group:dev-team` writes one letter to
each member except the sender, and a lead asks one member with
`tmail send --to agent:<member>`, with `--deadline` for a timed request. The
group tools that are not sends (`info`, `status`, `observe`, `loop`) are
unchanged.

## Queue triggers

A plugin that wants a workflow event to create a task sends a letter to
`queue:<prefix>`. Each task queue is an address of the tasks module: the
module registers every queue during startup and a new queue just after
its creation commits. The daemon waits up to ten seconds for the first
registration attempt when Tasks is enabled. A letter to an address that
has never been registered returns `unknown_recipient` until registration
succeeds. The core keeps registered addresses while Tasks is down.

The letter is stored closed, and the core [delivers it to the
module](/docs/architecture/modules#letters-to-a-module-address) at
`POST /deliver`, in the commit order of `mail.seq`, past the module's cursor.
A trigger of queue `<prefix>` fires for a letter whose recipient is
`queue:<prefix>`, whose sender matches the trigger's `pattern` (a principal
glob such as `plugin:*` or `plugin:telegram`), and whose
`data.correlation_key` equals the trigger's correlation key when one is set.
A letter to an agent never trips a trigger.

- A letter that matches no trigger, or a queue without triggers, is answered
  as delivered and creates nothing.
- All queues share one core delivery cursor. If any trigger fails,
  even after another succeeds, the core offers the **whole letter** again.
  The same happens after a lost reply or a failed cursor write. Later
  letters wait, even in another queue, until the cursor advances.
- A new trigger starts after the letters already written: it stores the mail
  position (`GET mail/position`) that the command reads just before its
  transaction. A letter committed while the trigger is being created may or
  may not fire it.
- While the tasks module is down, its queue letters wait and are delivered
  in order once the current child confirms its registrations.

In addition to the `workflow-trigger:<trigger ID>:<letter ID>` command
key, each successful trigger records its own
[last applied sequence](/docs/architecture/state-model#native-task-state).
If two triggers match and only the first commits, retry runs just the
second, even after key cleanup and restart.

See [Task workflows](/docs/task-workflows#queue-triggers).

## Plugins

A plugin declares `mail: {send, receive}` in its manifest with the types
`mail-source` and `mail-sink`. It sends letters as `plugin:<name>` through
`POST /api/plugin/mail`, which answers `409 inbox_full` when the recipient's
inbox is at its cap. The plugin host drains the inbox of `plugin:<name>` like a
prompt drain, with the same attempt and dead-letter rules, calls the plugin's
`/deliver` with each letter, and closes it as `delivered` on success. The
drainer is woken after a committed send; a 5-second fallback timer retries
failed deliveries. A plugin receives only the letters addressed to it. See
[Plugins](/docs/plugins#mail).

The bundled Telegram module authorizes forum updates and sends topic text
through `POST /api/module/v1/mail/send` on the private socket. It sends a
request from `plugin:telegram` to the agent mapped to the topic. An
agent answers with `tmail reply`, which addresses `plugin:telegram`, and the
plugin's `/deliver` posts the reply to the topic of the sending agent.

## Live hints and the event hub

`GET /api/mail/ws` streams one frame per written letter, `{id, from, to, kind,
ts}`, and one frame per change of the `instant_state` of a letter. A frame is only a refetch hint: the HTTP responses stay authoritative.
Nothing is replayed, because a client refetches on connect and on every
reconnect.

`GET /api/agent-states/ws` uses the same hint loop for agent state. It sends
`{agent, type, ts}` for every `iteration` and `state` event of any agent on
the host, so the UI refetches the agents list and the agent status. The loop
manager emits `state` when an agent is started or stopped, when its status line
changes, and when its loop halts or stops for idleness. The route
is not under `/api/agents/` because an agent may be named `ws`.

These sockets and the agent SSE stream `GET /api/agents/{name}/events` read
from one in-memory event hub. The hub never blocks a publisher: each
subscriber has a buffer of 64 events, and an event for a full buffer is
dropped. The hub gives every event a rising sequence number `seq` and counts
each drop in the OpenTelemetry counter `tariboy.events.dropped`. When a
subscriber that lost events has room again, the hub first sends it a `reset`
event with `data.dropped` set to the number of lost events. The SSE stream
writes each event as `id: <seq>` and `event: <type>`, so it forwards
`event: reset`. A hint socket closes with status 1013 (try again later) on a
reset; the client reconnects and refetches, which recovers what it missed.
The hub keeps no history, so neither stream replays the lost events.

## Audit

Mail writes the audit events `mail_sent`, `mail_answered`, `mail_closed`,
`mail_dead`, `mail_requeued` and `mail_cleared` to the agent's audit log.
A hook delivery writes `mail_instant_shown` with the letter and the iteration
to the audit log of the recipient agent.
