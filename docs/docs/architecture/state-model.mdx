---
title: State model — the DB is the source of truth
description: The SQLite DB is the single source of configuration; live state is computed, not stored, which is why test daemons must be isolated.
sidebar:
  label: State model
  icon: database
---

The **core SQLite database** (`tariboyd.db`) owns agent configuration. There is no
`config.json` per agent and no stored `state` column; an agent's **live state**
(`running` / `idle` / `stopped` / `error`) is **computed** from the DB config
plus what is actually running, not persisted.

A running iteration also has persisted AI-proxy liveness evidence. Its
`started_at` time is the initial activity point, and every authenticated request
for that exact agent and iteration updates `last_ai_request_at` before upstream
work begins. When the newest point is at least the agent's positive
`ai_stall_timeout_s` old (1800 seconds, 30 minutes, by default), live state is derived as
`error` with an informational `error_reason`; the loop and iteration continue.
The next attributed request updates the timestamp and live state derives as
`running` again. Stale requests for older or completed iterations are ignored.

Before the daemon reports such a stall, it runs the stall probe. The probe
looks for a live agent command under the harness process, such as a long
`make check`. If it finds one, live state is `running` and the agent readers
(`agent.inspect`, `agent.ps`, `agent.status.show`) report
`state_reason: "waiting for agent command"` with no `error_reason`. The
`state_reason` key is absent when the state has no reason. See
[the stall probe](/docs/architecture/iteration-loop#stall-probe).

Reconciliation and reaping are therefore flag-independent: the daemon derives
what *should* be running from the DB and converges to it.

The loop schedule is the `agents.schedule_rrule` column: the normalized
`DTSTART` and `RRULE` lines, empty when unset (migration
`0065_agent_schedule.sql`). Only `loop schedule` writes it. The next start is
computed from it on demand and is not stored, so the daemon does not replay
occurrences missed while it was off.

## Stored times

Every time in the database uses one text format: UTC with exactly nine
fractional digits, for example `2026-10-19T06:33:58.123000000Z`. This is
`store.TimeLayout` in `internal/core/store/timefmt.go`. All values have the same
width and the same zone, so SQLite sorts the text in time order. Queries
compare time columns directly (`ts >= ?`), and the indexes on those columns
serve range filters such as the Usage `since` and `until` bounds.

The core uses these `store` helpers.

- `store.FormatTime` writes a time.
- `store.ParseTime` reads a stored time and rejects every other format.
- `store.ParseInputTime` reads a time from outside the database, such as an
  API or CLI parameter, a worker report or a manifest. It accepts any RFC 3339
  value with any offset and converts it to UTC.
- `store.SQLNow` is the SQL expression for the current time. SQL column
  defaults use it. SQLite has millisecond precision, so the last six digits of
  a default value are zero.

Tasks, Scripts, Assessments and Stores use `internal/modkit` for the same format.
`FormatTime` writes it, `ParseStoredTime` reads it and `ParseInputTime` accepts RFC 3339
offsets. `NormalizeTimeValue` preserves an invalid input and returns `false`.
Tests check nanosecond precision against the core.

Migration `0067_canonical_timestamps.sql` rewrites every registered time
column to this format and changes the old millisecond SQL defaults. A value
that is not a time stays as it is, and the migration logs its table and
column. The registry of time columns is `timeColumns` in
`internal/core/store/timefmt.go`; a test fails when a new time column is missing
from it. Backup restore also converts old-format values in those columns, so
an old backup does not bring old formats back. The Store service database
has the same format and its own migration.

API responses return stored times as they are, so they have nine fractional
digits. Examples are the Usage request `ts` and the task usage
`first_ts`/`last_ts`, which earlier had three digits or a variable number.
These are valid RFC 3339 values.

## Mail table, indexes and letter ids

Every letter is one row of `mail` (migration `0072_mail.sql`), one row per
recipient. A letter is open while `answered_at` and `dead_at` are empty; a
closed letter keeps its row. `idx_mail_inbox` on `(recipient, answered_at,
created_at)` serves the inbox, the open count that wakes the loop and the
queue-depth gauge; `idx_mail_sent` on `(sender, created_at)` serves Sent;
`idx_mail_thread` on `in_reply_to` finds the reply of a letter; and the partial
unique index `idx_mail_idempotency` on `(idempotency_key, recipient)` makes a
producer retry return the existing letter.

A letter id is `m-<yyyymmddThhmmssZ>-<seq>`, where `seq` is the row's
`INTEGER PRIMARY KEY AUTOINCREMENT`, zero-padded to six digits. `seq` is also
the commit order in which the core delivers letters to module addresses, such
as task queues. The migration dropped
the channel bus and chat tables without moving their rows: mail started empty.

## Schema migrations

The daemon database and the Store service database use one migration runner,
`internal/migrate`. It applies each `*.sql` file once, in name order, in its
own transaction, and records the file name in `schema_migrations`. A file
sets flags with header lines at its very top:

- `-- tariboy: foreign_keys=off` turns off foreign key enforcement for the
  migration, for example to rebuild a referenced table. The runner checks
  `pragma_foreign_key_check` before commit and rolls back on a violation.
- `-- tariboy: skip_if_column=TABLE.COLUMN` skips the body when the column
  exists and still records the file as applied.
- `-- tariboy: step=NAME` runs the named Go step after the body, in the same
  transaction, such as `canonical_timestamps` for the stored-time migration.

An unknown key or step name stops the migration with an error.

## Background operations

The `operations` table (migration `0073_operations.sql`) has one row for each
image or workflow build that the daemon runs in the background:

- `kind` is `image.build` or `workflow.build`;
- `status` is `running`, `succeeded`, `failed` or `interrupted`;
- `title`, `initiator` (a display label such as `ui`, `cli`, `compose`, `auto` or `onboarding`) and `params`,
  a JSON object of the request arguments;
- `result`, the JSON build result of a succeeded operation;
- `error_code` and `error_message` of a failed or interrupted operation;
- `created_at` and `finished_at`.

The runner writes the owner-only file `<base-dir>/operations/<id>.log`.
A line can take the file past 10 MiB. The runner replaces the next line
with a truncation marker and skips further lines.

[Module workflow builds](/docs/architecture/modules#workflow-build-operations)
use the same rows and files. Only the live daemon tracks which token lifetime
owns an open operation. No lease survives a restart. The runner releases the
SQLite writer while it waits for the module. A finish request succeeds only
after the core reads back the matching terminal row, including the workflow
result or failure. If the write fails, the request returns a server error.
At startup `MarkInterrupted` marks every remaining `running` row
`interrupted`, including a row left by a failed finish write.

## Agent lifetimes

Migration `0091_agent_identities.sql` creates one local `agent_identities`
row per agent, including disabled agents. The row holds a random 16-byte
`incarnation` and an `event_after` sequence. An insert trigger creates it in
the same transaction as the agent. Updates, reprovisioning and `keep`
preserve it. Deleting the agent cascades to its identity. Recreating the
same name, cloning or restoring an agent (including with `--force`) assigns a
new identity. A rollback undoes both changes. A file unpack or module import
failure after the core commit leaves the new identity in place.

For a new row, `event_after` is the last sequence allocated anywhere in
`module_events` before insertion, or zero if none was allocated. SQLite
keeps this counter through retention and compaction. Events at or below
that number predate the new row. The migration sets it to zero for all
existing agents because the log cannot establish every earlier restore.
This preserves pending work at the saved cursors.

The iteration writer checks its captured incarnation against
`agent_identities` in the same transaction as the insert or terminal
update. Only the first successful finish of a running row writes
`iteration.finished`. An event committed before a restore stays in the log.

A [forced restore](/docs/architecture/iteration-loop#forced-agent-restore)
of a busy destination rolls back with `400 restore_failed` before unpacking
files. A foreign-key constraint on a held agent still takes precedence.
Rollback keeps the current runtime. Once the core commit succeeds, the
manager retires the parked engine, pending restart and tools server, even
if unpacking or module import later fails. The next Start or Exec uses
the new identity.

A full core database snapshot preserves these identities. The local table
stays outside `store.AgentTables`, portable agent archives and removal
reports. Restore requires a destination schema at least as recent as the
one recorded in the archive. Use archives from this installation.

For [Goal recovery](/docs/architecture/modules#private-goal-recovery),
`tasks.db` stores each agent's name, incarnation, event boundary and last
applied Goal configuration revision in `goal_owners`. A pending wake also
records the latest applicable finish sequence and iteration ID there.
The optional `task_agent_goals` row holds the selected key and delivery
time. An empty local key wins. Only a verified owner with no local row
can use the projected pair from the core.

A change of ownership advances the singleton `goal_owner_epoch` generation.
Replacement drops the superseded pair and pending wake. The owner check
keeps both for stopped agents. Operations capture the generation before
remote reads and check it with the owner in the local transaction.
Workflow assignment also rechecks the effective Goal and pool membership
before writing a holder.

On [Goal restore](/docs/architecture/modules#private-goal-archives),
the core restores the agent and its projection first. An in-memory
reservation links the new incarnation to the archived Goal revision.
Tasks then commits the new owner and optional pair together.
If import fails, the restored agent stays in place. After interruption,
reconciliation discards any previous incarnation's selection and keeps
a committed selection for the restored incarnation, including a cleared
key. Without a local row, the restored projection can be stale. Restart
does not retry the import. Once the module works, an explicit
`restore --force` creates a fresh destination incarnation.

## Agent-owned tables

The tables whose rows belong to one agent are listed once, in
`store.AgentTables` in `internal/core/store/agent_tables.go`. Each row gives the
table's scoping condition, the removal step that deletes it, and its place in
an agent backup. `KeepOnRemove` marks the agent history: `iterations` and
`ai_requests`. Agent backup and restore use the rows with a backup position.
Iteration retention deletes the tables in `store.IterationTables`.

An agent backup checks the source incarnation and Goal configuration
revision before reading the tables and again after writing the archive.
A missing or changed source fails the backup. Restore requires exactly
one agent row matching the manifest before it can replace a destination.

The `modules` section of `meta.json` holds each module's `agent.export`
reply. For Tasks, `modules.tasks` holds the selected key and
`last_delivery_at`. An empty object means there was no local row. A
`current_task_key` of `""` preserves a deliberate clear. The core tables
contain no `task_agent_goals` entry. Tables marked `Legacy` in
`store.AgentTables` stay outside the core archive. The
[Scripts handover](#legacy-script-tables) is unchanged.

A disabled or unavailable exporter, including one held off by `--modules=off`,
blocks backup with `409 module_unavailable`. An export error gives
`400 backup_failed`. Neither failure publishes an archive. Restore commits
the core rows, unpacks files, then calls `agent.import`. An absent, disabled
or unavailable module appears in `skipped_modules`. An import error returns
`400 restore_failed` after the core commit. See
[backup and restore](/docs/architecture/modules#backup-and-restore).

`store.RemoveMode` selects what `Manager.Remove` deletes:

| Mode | Caller | Rows | Agent directory |
| --- | --- | --- | --- |
| `remove` | `agent rm NAME`, `compose rm` | `agent.Store.Remove` deletes every registry row without `KeepOnRemove`, in one transaction | deletes `image/`, `bin/`, `workdir/` |
| `keep` | `compose down` | keeps all rows, sets `enabled=false` on the agent row | deletes `image/`, `bin/`, `workdir/` |
| `purge` | `agent rm NAME --purge`, the UI, `compose down --volumes` | `agent.Store.Delete` deletes the core rows, then `PurgeAgentData` deletes the side-table rows | deletes the whole directory |

`iteration_tags` and `script_runs` go with their parent rows by
`ON DELETE CASCADE`. `store.CascadeParent` names them. `assessments` reference
the agent by value, and no mode deletes them. The `mail` row deletes only the
letters to the agent, so the letters that the agent sent stay with their
recipients. `store.RemovalReport` builds the `deleted` and `kept` lists of the
`agent rm` answer from the same registry, then adds the `agent_data` names of
the installed and enabled modules, in module-name order: deleted by `remove`
and `purge`, kept by `keep`. A module deletes its rows on the `agent.removed`
event. For example, `task_agent_goals` comes solely from the Tasks manifest.
It appears once under `deleted` for `remove` or `purge`, or under `kept`
for `keep`. The report describes the requested action. It does not wait for
the module to consume the event.

A `purge` remove also works without an agent row. It then deletes what an
earlier `remove` kept: the registry rows and the agent directory. A valid
agent name is required, because the name becomes a path.

Iteration retention reads only the agents in the `agents` table. It does not
prune the kept iterations of a removed agent. After a `remove`,
`iteration ls` still reads the iterations, but `iteration tag` commands answer
not found, because they need the agent row.

Before any teardown (and after the agent row is read), a `remove` or `purge`
asks every enabled module that declares the shipped-only hook
`agent.remove.check`, in module-name order; see
[Hooks](/docs/architecture/modules#agentremovecheck). The `tasks` module
answers from the pool memberships it owns: an agent in a task queue agent
pool is refused before the daemon stops the agent, with a message naming each
queue and pool (`agent <name> is a member of agent pool <pool> in queue
<queue>, …; remove it from the pool in the queue settings, then delete the
agent`). Every provider is still called after a refusal, the first refusal
wins, and a provider that is down or fails refuses the removal fail-closed
with `503 module_unavailable`. Mode `keep` is never checked, because it keeps
the agent row, and a purge of leftovers with no agent row makes no call.
The [core reference](#module-agent-references) still blocks deletion and
forced replacement of a held name, even if the module is disabled, missing
or held off by `--modules=off`. Remove the agent from every pool first.

A new table with an `agent`, `agent_name` or `produced_by_agent` column, or a
foreign key to a registry table without `ON DELETE CASCADE`, needs a registry
row or an exemption with a reason in `agentKeyedExempt`. Otherwise the schema
test in `internal/core/store` fails.

## Modules

Protocol 2 module processes (see [Core and modules](/docs/architecture/modules))
keep their data outside `tariboyd.db`. The core tracks their registrations
and the state needed to coordinate work.

| Table | Holds |
| --- | --- |
| `module_events` | The event log modules read with a cursor: `seq`, `type`, `agent`, `ts`, `data`. A row is written in the same transaction as its change. It is not deleted with an agent, because `agent.removed` lives there; nightly maintenance deletes rows older than the retention period. |
| `module_handover` | One row per legacy table that a module took over: `table_name`, `module`, `done_at`. |
| `plugin_tombstones` | Core modules the operator removed, so the next start does not install them again. `plugin enable` clears the row. |
| `plugins.bundled` | Marks a plugin installed from beside the daemon executable. |
| `plugins.installation_id` | A random ID for each supervised installation of Tasks, Assessments, Stores or Compose (migration `0093`). Other records default to an empty string. |
| `mail_addresses` | The [module addresses](/docs/architecture/modules#letters-to-a-module-address): `address` (`<scheme>:<name>`), the owning `module`, `created_at` (migration `0083`). Tasks registers `queue:<prefix>` for each queue. |
| `mail_address_cursors` | Per module, `delivered_seq` is the highest letter `seq` acknowledged across its addresses. Core initialization seeds no queue addresses or Tasks cursor. |
| `ai_limits` | The [AI spending limits](/docs/architecture/modules#routes) modules register (migration `0086`): per `module` and `id`, the `label` (`task_id` or `epic_id`), `limit_usd`, the refusal `message`, the audit `scope`, `n_values` (the check takes the limit with the fewest values first) and `digest`, the hash of the sorted values, so an unchanged limit is not rewritten. Only `PUT ai/limits` of the owning module writes it; `plugin rm` and the start-up sweep of modules that are gone delete a module's rows, and `plugin disable` keeps them. The tasks module keeps one row for each task with a budget. |
| `ai_limit_values` | The values of each limit: `module`, `limit_id`, `value` (a task key or old key for the tasks module), with an index on `value` for the check of the AI proxy (migration `0086`). Written and deleted with `ai_limits`. |

The enabled state of a plugin or module stays in `plugins.enabled`; the file
`<base-dir>/plugins/<name>/disabled` mirrors it, and a start with modules on
rewrites the marker to match the database.

On [Tasks startup](/docs/architecture/modules#supervised-tasks-startup),
`plugins/tasks/workdir/tasks.db` records the same ID in `installation` before
the first pool reconciliation. The SDK holds its working directory lock
from before open until after close. The child can initialize a fresh database
only while the core reference version is zero. Even an empty reconciliation
advances that version. A lost reply then requires reopening the original
database. A missing, mismatched or unverifiable installation keeps Tasks
unavailable and preserves the files and core references.

### Module agent references

The core tracks references to pool members in two tables.

- `module_agent_references` has one row per `(module, agent)`, indexed
  also by `(agent, module)`. The agent name references `agents(name)` with
  `ON DELETE RESTRICT`. An agent cannot be deleted and recreated while
  held, so the [reference API](/docs/architecture/modules#agent-references)
  reads its current incarnation from `agent_identities`. A forced restore
  of a held name rolls back the entire overwrite with `restore_failed`
  before file unpack or module import.
- `module_agent_reference_versions` holds the last version per module.
  The initial version is the string `"0"`. Every successful patch assigns
  a fresh random 128-bit version encoded as 32 lowercase hexadecimal
  digits, even for an empty patch, repeated hold or absent release.
  Releasing the last name retains the version, so a delayed release
  cannot erase a newer hold after a restart.

Both tables belong to the core database snapshot. They stay outside
portable agent archives, removal reports and the agent's deletion list.
Disabling or forgetting a plugin record cannot cascade to its references.

For [pool recovery](/docs/architecture/modules#private-tasks-pool-recovery),
`tasks.db` holds one `pool_member_identities` row per distinct member.
Two queues using the same agent share one identity and one core reference.
An edit commits the ordered membership, identities, holder changes, event
and idempotency result in one private transaction. A crash can leave extra
core references or lose the wake after commit. Replaying a committed key
returns the original result, even for a different request body, without
another reservation, event or wake.

Begin with an empty installation. On an ordinary restart Tasks reopens
`tasks.db` with queues, tasks, event cursors and pool identities intact.
The core retains references across restarts, outages, disable and
`--modules=off`. Explicit module removal releases them only after the
working directory is confirmed gone.

### Legacy script tables

`scripts`, `script_runs` and `script_result_outbox` in `tariboyd.db` are the
legacy tables of the module `scripts` (`store.LegacyModuleTables`):

| State | Meaning |
| --- | --- |
| Before the handover | The rows were written by a daemon version without the module. The module reads them once, page by page in `rowid` order, through `GET /api/module/v1/handover/{table}`. A compaction of `tariboyd.db` or a daemon restart between two pages makes the core refuse the next page with `409 handover_restarted`, and the module reads the table again from the first page. |
| After the handover | `module_handover` has a row for the table. The core does not read, run, show or back up these rows. It deletes an agent's rows when the agent is removed with `remove` or `purge` (they are marked `Legacy` in `store.AgentTables`) and keeps them with `keep`. An agent restore hands an archive's rows of these tables to the module as `legacy_tables`. |

The tables and their rows stay in `tariboyd.db`.

### The module database

A module's data lives in its working directory,
`<base-dir>/plugins/<name>/workdir/`, which `tariboy plugin rm` deletes and
`tariboy plugin disable` keeps. The `scripts` module keeps
`<base-dir>/plugins/scripts/workdir/scripts.db`, a SQLite database with WAL,
a 5-second busy timeout and foreign keys on, and its own migrations:

| Table | Holds |
| --- | --- |
| `scripts` | Script definitions per agent |
| `script_runs` | Runs, with their status, exit code, log path and the pid of the run wrapper |
| `script_result_outbox` | Results waiting to be sent as `script.result` letters, keyed by `script-result:<run id>` |
| `meta` | `events:cursor` (the last handled `module_events` seq), `handover:<table>` (the module's mark that it took a legacy table over) and `restored:<agent>` (the time of the last restore of an agent) |

Its times are stored in the same canonical UTC form as the core's. The nightly
maintenance run asks the module for a copy through `data.snapshot`; see
[Nightly backup](#nightly-backup-and-data-retention).

## Filesystem-backed shell scripts

The global pre-iteration script at `<base-dir>/global-agent-shell.sh` and an
agent script at `<base-dir>/agents/<name>/agent-shell.sh` are intentionally not
SQLite fields. The daemon validates a complete submitted value with `bash -n`
before atomically replacing an owner-only file. A rejected value leaves the
previous file unchanged; a missing or empty file is a no-op at launch.

## Pricing and Usage snapshots

Model-price state has three layers with distinct ownership. Operator-managed
and LiteLLM-managed rows live in `ai_pricing`; built-in prices are runtime
fallbacks rather than persisted manual overrides. The resolved in-memory map is
derived with `manual` rows first, then `litellm` rows, then the built-in
fallback. `model-prices-litellm.json` is a rebuildable cache of the external
source, not a second editable configuration store. A valid cache is reconciled
into the managed database rows during startup before its complete generation is
published to the proxy.

Each `ai_requests` row is historical evidence, not a projection of current
configuration. The proxy calculates `cost_usd` once from one complete price
generation and persists that value with mutually exclusive input, output,
cache-write, and cache-read token buckets. Later price refreshes do not
recalculate Usage or budget history.

The same row stores nullable request-time `group_id` and `group_name` snapshots.
Moving an agent, renaming or deleting a group, or changing current membership
does not rewrite those columns. Rows created before snapshots existed remain
null and appear as Ungrouped; reindexing an old transcript does not guess a
group from current state. See [AI proxy and audit](/docs/architecture/ai-proxy#group-snapshots-and-usage)
for the recording and filtering flow and [Images and groups](/docs/images-and-groups#historical-group-usage)
for the operator-visible consequences.

## Recorded halt reasons

The loop can be turned off automatically as well as by hand: a stop policy
(`on_error` or `on_timeout` set to `stop`) halts it after a failed or timed-out
iteration, and the idle limit halts it after enough consecutive self-declared
idle iterations. An agent has one on/off column, `enabled`; migration
`0064_agent_drop_loop_enabled.sql` removed the former `loop_enabled` column and
turned off every agent that was enabled with that loop flag off, unless it was
halted or used `bare:latest`. A policy halt leaves `enabled` set: the non-empty
`error_reason` alone keeps the engine from launching iterations, and Start
clears it. An idle stop clears `enabled`. The reason is already persisted in two existing columns — a
policy halt in `error_reason`, an idle stop as a `status_message` carrying the
shared `idle_limit` prefix — so no new column and no migration stand behind it.
A derived accessor computes a halt kind and reason from those two fields,
because both can be populated at once; an error halt wins over an idle stop,
being the more urgent explanation. All three agent read surfaces — `agent
inspect`, the `agent ps` rows, and the agent status endpoint — report it as
`halt_kind` (`error` or `idle_limit`) and `halt_reason`, and only when there is
a reason: with none, both keys are omitted entirely rather than emitted empty.
An agent-authored status line is never reported as a halt reason, since only
the idle prefix qualifies.

## Iteration tags

An iteration row is immutable evidence of an execution, so tags are not a column
on it. They are rows in `iteration_tags`, keyed by `(iteration_id, tag)`, with an
`ON DELETE CASCADE` reference to `iterations`. Retention pruning and agent
deletion therefore retire an iteration's tags with the iteration itself, and no
tag write can touch the iteration row.

A batch of tag changes over several iterations of one agent commits in one
transaction, and an id belonging to another agent fails the whole batch rather
than writing part of it. Tags are a property of the iteration, not of the agent
that applied them: who tagged an iteration is not recorded.

## Assessments

An assessment is a record of how well an agent did the work of one iteration
or one task. Another agent, the assessor, writes it. Later reports use
assessments to compare image versions and workflow versions. The
[Assessments module](/architecture/modules#the-assessments-module)
opens `<base-dir>/plugins/assessments/workdir/assessments.db` under the SDK
lock. The core database contains no assessment tables. The module owns
three tables.

- `assessments`: one row for each assessment. The `id` is
  `as-<yyyymmddThhmmssZ>-<seq>`, where `seq` is the row's
  `INTEGER PRIMARY KEY AUTOINCREMENT`, zero-padded to six digits. The row
  holds `created_at`, the assessor (`assessor_agent`, `assessor_image_ref`,
  `assessor_image_version`, `assessor_image_digest`), `rubric_version`, the
  subject (`iteration_id`, `task_key`, or both), the snapshots and `summary`.
- `assessment_axes`: exactly three rows for each assessment, one for each axis.
  The axes are `image_process` (the agent followed the process of its image),
  `role` (the agent followed `ROLE.md`) and `task_fit` (the result fits the
  task and what the customer expected). The `verdict` is `scored`, with a
  `score` from 0 to 100, or `not_applicable`, without a score. An image
  without an approved `ROLE.md` gets `not_applicable` on `role`.
- `assessment_violations`: zero or more rows for each assessment. Each row has
  an axis, a `description`, a `quote` and its evidence. The evidence kind is
  `transcript` (an iteration id and a locator in its transcript),
  `task_event` (a task key and a `task_events.sequence`) or `script_run` (a
  `srun-...` run id). The module does not check that the evidence still
  exists, because retention deletes transcripts, events and runs.

The module records the assessor and snapshots. The request cannot set them.
The assessor is the agent of the tools socket, and its image fields come from
the `iterations` row of its current iteration. If the row is absent, the
assessor image fields stay empty. Without a current iteration ID the write
fails with `409 no_iteration`. The subject snapshots are
`subject_agent`, `image_ref`, `image_version` and `image_digest` from the
`iterations` row of the subject iteration. For a task that follows a workflow,
the snapshots also include `workflow_digest` and `workflow_version`, the tag
of the workflow image.

The module first calls `IterationImages` on the core with the assessor's
iteration ID and any distinct subject iteration ID. The core closes the
read transaction before replying. For a task key the module then calls
`assessment.subject`, which reads the canonical key and workflow metadata
and checks the agent link in one Tasks snapshot. Tasks matches the exact
trimmed key and checks current keys before aliases. The task can change or
disappear before the insert, and the assessment keeps the validated task
snapshot. An iteration-only add needs only the earlier core snapshot.

The write fails with `400 invalid_assessment` in these cases:

- The request has no `iteration_id` and no `task_key`.
- The iteration or the task does not exist.
- The request has both, and they are not linked.
- `rubric_version` or `summary` is empty.
- The axes are not exactly the three axes, each one time.
- A `scored` axis has no score or a score outside 0..100, or a
  `not_applicable` axis has a score.
- A violation has no description, no quote, an unknown axis or evidence that
  does not match its kind.

An iteration and a task are linked when the agent of the iteration is the
assignee of the task, or when `task_events` of the task has an event with
`actor = agent:<agent of the iteration>`. The second condition is necessary
for a task that follows a workflow. After the agent leaves its status, the
task goes to the customer or to another pool, but the events of the agent
stay.

A task-bearing write returns `503 module_unavailable` if Tasks is
unavailable. Other service errors propagate and a malformed result fails
validation before the write transaction opens.

An assessment is immutable. No command changes or deletes one. A second
assessment of the same iteration or task is a new row with a new id. The
row, its axes and its violations are written in one transaction, so a failed
write leaves no part of an assessment.

Metrics and `assessment.ls` without `history` read only the latest row of
each assessed object. The object of a row with an `iteration_id` is that
iteration. The object of a row with an empty `iteration_id` is its
`task_key`. The latest row of an object is the first row in this order:

1. `created_at`, newest first.
2. At an equal `created_at`, `rubric_version`, latest first.
3. At an equal `rubric_version`, `seq`, highest first.

A `rubric_version` of the form `name/N` has a name and a number. `N` is one
or more digits at the end, after a `/`, and `name` is not empty. The module
compares the names as strings, then the numbers as numbers. Thus
`iteration-review/10` is later than `iteration-review/2`, and
`iteration-review/1` is later than `iteration-review`. A value of another
form is a name without a number.

The choice happens at read time and changes no row. The SQL condition is
`assessment.IsLatest`. It checks each row against the other rows of its
object. An iteration row uses `idx_assessments_iteration_created`
(`iteration_id`, `created_at`). A task row uses
`idx_assessments_task_iteration_created` (`task_key`, `iteration_id`,
`created_at`). The check reads only the rows of the object from the
`created_at` of the row on, and it skips the row itself. The same two indexes
serve the `--iteration` and `--task` filters of `assessment ls` and the task
filter of the metrics report. On a test database with 10,000 assessments,
`assessment ls` takes about 4 to 9 ms. A metrics report over 1,000 tasks
takes about 155 ms.

The axes and the violations reference `assessments(seq)` with
`ON DELETE CASCADE`. The tables have no foreign key to `iterations`, `tasks`
or `agents`. An assessment stays after iteration retention deletes its
iteration and after agent removal, even with `--purge`. The snapshots keep
the image and workflow of the subject. Assessments declares no `agent_data`
or per-agent export or import hooks. Its history belongs to the installation.

## Nightly backup and data retention

Maintenance settings are one JSON value under `maintenance` in `daemon_config`;
a missing value means the defaults: enabled, 03:00 daemon-host local time, 7
backups, 90 days of retention, 7 days of mail history (`chat_retention_days`,
which kept its name), compaction on at 10% free pages. A field missing from a
stored value takes its default. The last run's
result (times, trigger, backup path, rows deleted per category, logical size
before and after, compaction, error) is stored under `maintenance_last_run`.
Operators change both with **Settings → Agent defaults → Backup & data retention**,
`tariboy maintenance get|set|run`, or `/api/maintenance`.

A run, scheduled or manual, is serialized and always starts with a backup:
`VACUUM INTO` on its own short-lived connection writes a consistent copy
while the daemon keeps serving and writing, to
`<base-dir>/backups/db/tariboyd-<UTC time>.db`, and only the newest configured
number of those exact names are kept; other files in the directory are never
rotated. **If the backup fails, nothing is deleted.** After the copy, each
enabled module that declares `data.snapshot` writes its own copy into
`<base-dir>/backups/db/modules/<module>-<UTC time>/`, with the time of the
core copy; the newest configured number of these directories is kept per
module. Tasks writes `tasks.db` in its directory. Stores writes only
`stores.db`, excluding managed clones, local sources and staged files.
Assessments uses
`VACUUM INTO` to write a fresh
`<base-dir>/backups/db/modules/assessments-<UTC time>/assessments.db`.
These copies can represent different instants. A failed or unavailable
module snapshot logs a warning and leaves the last complete copy in place. The run continues with
[iteration pruning](#iteration-retention).

The core computes both cutoffs from the same UTC instant. The general
cutoff is that instant minus `retention_days` days. Mail uses the same
cutoff unless a positive `chat_retention_days` gives a more recent one.
With general retention at `0`, the core skips module cleanup and expires
only mail, and only if `chat_retention_days` is positive.

With general retention enabled, the core sends the same cutoff to every
[`maintenance.nightly` provider](/docs/architecture/modules#maintenancenightly)
before cleaning up its own categories. With `--modules=off` it skips module
work. The Assessments module deletes records with `created_at` strictly
before the general cutoff. Axes and violations cascade. The count under
`assessments` includes only the parent records, including zero on a successful
run with no deletions. A retention of `0` keeps every assessment.

Tasks runs two independent transactions in its private database.

1. **`tasks`** counts individual tasks deleted in whole trees. Every task must
   be `done` or `cancelled` with a nonempty `completed_at` strictly before
   the cutoff. A task completed exactly at the cutoff keeps its whole tree.
   Tasks also keeps trees linked by any chain of relations to a retained tree.
   A `running` script run keeps its entire tree, even after task cancellation,
   until the worker records the result.
   Cleanup deletes waits, comments, notification outbox rows, events and relations,
   then removes tasks from the leaves up. Only after commit does it remove
   each deleted task's `<base-dir>/tasks/<KEY>/` directory. It logs and skips
   a key that is not a single local path element.
   A rollback leaves files untouched. A file removal error leaves the
   committed count intact.
2. **`task_idempotency`** counts task mutation idempotency records with
   `created_at` strictly before the same cutoff. This step runs even if
   tree or file cleanup failed.

The core continues with its own categories in order, each in a separate
transaction.

- **AI proxy Usage** — `ai_requests` rows. Retention is `0` (keep everything)
  or at least 31 days, so the calendar-month budget window never loses rows,
  and rows inside the longest rolling `budgets` period are kept even when it
  exceeds the retention period. `tariboy daemon reindex` can restore deleted
  rows from retained transcripts; the next run deletes them again.
- **Mail** — closed letters: answered, archived, read or dead. Open letters,
  and letters to a module address (such as a task queue) still awaiting
  acknowledgement, are never deleted. The mail cutoff covers every mailbox.
- **Operations** — `operations` rows of builds that finished before the
  cutoff. A `running` operation is never deleted. After the deletion commits,
  the log file `<base-dir>/operations/<id>.log` of each deleted operation is
  removed.
- **Daemon events** (`events`).
- **Module events** — `module_events` rows older than the cutoff. This is the
  event log modules read with a cursor, not the `events` audit table. A row
  is written in the same transaction as the state change it describes
  (`agent.created`, `agent.removed` with mode `remove`, `keep` or `purge`).
  The table is not deleted with an agent, because `agent.removed` lives
  there. A cursor older than the oldest kept row, or greater than the last
  `seq` the log issued (after a restore of an older `tariboyd.db`), is
  answered `410 cursor_expired`.

Cleanup errors do not stop later providers, core categories or optional
compaction. The core saves the errors with the reported counts in
`maintenance_last_run`. For a run that started, `POST /api/maintenance/run`
returns HTTP 200 even on a partial failure. Check `result.error` alongside
`result.deleted`. A successful Tasks category reports zero when it deleted
nothing. A failed transaction has no count.

When compaction is on and at least the threshold share of pages is free, a
full `VACUUM` plus `wal_checkpoint(TRUNCATE)` returns the space to the file
system. `VACUUM` holds the daemon's single writer connection, so every write
waits for the few seconds this takes; the read-only pool that serves the polled
API reads continues. The disk needs free space about the size of the database. A failed `VACUUM` is rolled back by SQLite and recorded in
the run result. The store counts each compaction in memory; a module that
pages a legacy table across one is refused with `409 handover_restarted` and
reads the table again (see
[Legacy table handover](/docs/architecture/modules#legacy-table-handover)).
The scheduler checks the wall clock every minute, so the slot
holds across system sleep; a slot noticed more than 15 minutes late — the
daemon was down or the machine asleep — is skipped, not caught up.

Restoring `tariboyd.db` alone does not restore Tasks, workflow files or
the module databases. Keep the matching installation and private state
together. Tasks blocks service if its iteration cursor is ahead of the
restored log. Rewinding it could count completed iterations twice.

### Iteration retention

The nightly run prunes every agent's iterations after the backup and records
the count as `iterations` in the run's deleted counts; `tariboy prune
<agent|all>` and **Prune now** in an agent's settings run the same pruning on
demand. The limits are `keep_iterations`, `keep_days` and `max_bytes`. The
server-wide default is one JSON value under `retention_default` in
`daemon_config`, where `0` means unlimited. A row in `retention_policies`
overrides it per agent field by field: each non-zero field replaces the
default's, and `0` inherits it, so an agent cannot be unlimited where the
default sets a limit. Operators set the default with **Settings → Agent defaults →
Backup & data retention** or `tariboy retention set default`, and an agent's
override in its settings or with `tariboy retention set <agent>`. The newest
iteration and any running one are never pruned.

Every pruned iteration is backed up first to
`<agents-dir>/<agent>/archive/<iteration>.tar.gz` (mode `0600`): the iteration
directory plus `db-rows.json`, which holds its `iterations` row and its
`ai_requests` rows as column-to-value objects. Only after the archive is
written and synced are those rows and the directory deleted; an iteration
whose archive fails stays untouched. Archives are not rotated. The legacy
`archive` column of `retention_policies` is ignored.

## Customer identity and read state

The daemon reads `customer_login` from `daemon_config` once at startup.
It saves `customer` when the setting is absent or blank. It strips surrounding
whitespace and accepts a `user:` prefix. Mail, commands and Tasks share
the resolved login and its `user:<login>` principal for this daemon run.
A change applies to new work after the next daemon start. It leaves existing
mail senders and recipients, task ownership, assignments, comment authors,
wait principals, notification recipients and event history intact, even
after the event log is pruned. There is no customer event cursor.

At [startup](/docs/architecture/modules#tasks-startup), Tasks reads the agent
and group projections over the private module API. A failed read skips
orphan cleanup. A valid empty registry allows it. Tasks closes waits on
missing principals, keeps waits on the configured customer and registered
agents (including disabled agents) and records question-letter close intents
for the notification worker.

Opening a letter in the Desktop or running `tariboy mail read` sets its
`read_at`. A read notice to an agent closes. A read notice to the customer
stays in the inbox until the customer archives it.

## Inbox state

Inbox saturation is derived rather than persisted. The agent status endpoint
counts the agent's open letters and returns `messages_pending`, the configured
`messages_max_queue`, and `messages_queue_full`. The flag is true when the
open count is at or above the limit. The send-time cap, status, the loop wake
and inbox clearing use the same open-letter predicate, so the UI never
maintains a second estimate.

## Native task state

Each agent row persists `goal_enabled` (default true), a positive
`goal_wait_customer_timeout_s` (default 300), a positive
`goal_delivery_cooldown_s` (default 60), and `goal_config_revision`, which
starts at 0 and increments only on a `goal_enabled` transition, in the same
transaction that clears the projected key on disable and writes the
`agent.config_changed` event (which never carries a task key). The
authoritative Goal selection and delivery time are Tasks-owned, in
`task_agent_goals` (`agent`, `current_task_key`, `last_delivery_at`), one row
per agent. The agent row's `current_goal_task_key` and `last_goal_delivery_at`
are its projection: the two are written together only through
`PUT agents/{name}/fields/current_goal_task_key`, guarded by the
`incarnation` and `goal_config_revision` that Tasks read together.
A stale identity or revision gives `409 projection_conflict`. A non-empty
key while Goal is disabled gives `409 goal_disabled`. Tasks enqueues a
repair after every Goal commit. The worker drops a deleted agent and retries
other failures after 1 second for an unreachable core or 1 minute otherwise.
Disabling Goal clears the selected key. Re-enabling it selects from
current task state. The Goal reconciler normally owns selection. During
a live iteration an agent can select an active task assigned to it. Manually
blocked tasks and tasks with an active incoming `blocks` relation are not
eligible; a selected task is released if it becomes blocked. Only the
reconciler writes the delivery timestamp, and it writes it to the owned row;
the projection follows it.

Workflow availability uses the same [owner check](#agent-lifetimes) and
prefers a local row, including a cleared key, over the core projection.
Ordinary task visibility is independent of Goal. An operation that needs an
agent or group snapshot loads it once before its transaction. A missing
source or failed read stops the operation before it writes anything.

Tasks owns queues, the parent tree, comments, waits, relations, events,
notifications and mutation keys in `<base-dir>/plugins/tasks/workdir/tasks.db`.
The core schema has no Tasks tables. Tasks creates the default `TASK` queue
when missing. A task key combines the queue prefix and four random
characters (`TEST-fkt3`), minted against a unique constraint. Keys remain
stable on reparenting and restart, including all-digit suffixes.
`task_key_aliases` maps aliases to tasks. Recursive CTEs derive descendants,
inherited access, blocking cycles and active descendants without a configured
depth limit.

`visibleCTE` in `internal/modules/tasks/tasks/repo.go` is the one visibility rule for an
agent. A parent can have a child in another queue. The recursive step that
gives write access to descendants follows only a child with the same
`queue_prefix` as its parent. The read-only ancestor chain also stops at a
parent in another queue. The author of a child in another queue gets rank 0
(`context`) for that child only. Authorship gives write access only to a child
in its parent's queue.

Priority is persisted as a constrained `P0` through `P3` value and defaults to
`P2`. Every root or nested sibling set has canonical order `(priority,
position, task key)`. Positions are kept per `(queue_prefix, parent_id,
priority)`, so the children of one parent that are in different queues have
separate orders. Manual positions are normalized within a priority bucket,
so reparenting preserves priority without disturbing other buckets.

`started_at` records the first time a task's status became `in_progress` and
never moves afterward: a task paused in `wait_customer`, reopened, or started
again keeps it. The `tasks_started_at` trigger stamps it on every status write
path — update, claim, and a resolved customer wait — with
that write's `updated_at`. Export and import carry the field.

Every task mutation, its event, and any notification intent commit in one
SQLite transaction. The notification publisher sends the letters afterward
from the durable outbox with a stable idempotency key. The WebSocket is only a delivery
optimization: `task_events.sequence` is the resume authority and HTTP queries
remain authoritative. See [Native Tasks](/docs/tasks).

A task budget is not checked against the task tables: the `tasks` module
registers each budget as a row of `ai_limits` with the keys and old keys of
the subtree in `ai_limit_values`, and the AI proxy checks those (see
[Task budgets](/docs/architecture/ai-proxy#task-budgets)). The
`task_event_cursor` table in `tasks.db`
holds `name` and `seq`: where each follower of the module event log stands,
the last event it handled. The follower `budget` reads `ai.limit.exhausted`.

Queues also own agent pools and queue triggers. Each queue is an address
`queue:<prefix>` of Tasks. One core cursor in `mail_address_cursors` orders
delivery by `mail.seq` across all queues. The core retains unacknowledged
letters independently of [command key cleanup](#nightly-backup-and-data-retention).
Tasks uses `trigger_delivery` in `tasks.db` for durable
[trigger deduplication](/docs/architecture/messaging#queue-triggers).
Each successful trigger has one row keyed by `trigger_id`. Its positive
`last_applied_seq` advances in the same transaction as task creation,
including the event, notifications and command key. A valid cached command
result commits just the advance. A failed transaction leaves that trigger
eligible for retry. Equal or earlier sequences have no effect. This mark
survives snapshots, restart, key expiry and task tree cleanup. Deleting the
trigger removes its mark by cascade.

A task transaction records outgoing letter closes in `task_mail_close_outbox`.
Tasks runs them through the module API after commit, independently of
the incoming delivery cursor.

`tasks.workflow_digest` pins
the image a task follows, set in the transaction that creates the task from the
queue's binding. A tag change leaves existing tasks pinned. Only an explicit
upgrade changes a task's digest. A queue binding or a task pin, including a
closed task's pin, prevents removal of the image row (`task_workflow_images`).
`tasks.workflow_status` holds the workflow status
(and `tasks.workflow_paused_reason`, the pause reason, empty unless the task
is paused), while `tasks.status` keeps holding the category for every task.
`tasks.workflow_owner_kind` stores the owner kind of the current status from
the pinned manifest. `tasks.open_blockers` counts open tasks that block the
task. Triggers keep both current on every write path: the owner
kind when `workflow_status`, `workflow_digest`, or the image manifest changes,
and the blocker count when a `blocks` relation is added or removed or a
blocker moves into or out of `done` or `cancelled`. Task visibility is a
recursive CTE that queries join, so no query binds a variable per visible
task.
Task JSON shows the
workflow status as `status` and the stored value as `category`; for a task
without a workflow both are the stored status. `task_queue_workflows` holds one binding per
queue with a revision and an `ON DELETE RESTRICT` reference to the image.
`workflow_tag` is the tag the binding follows, empty for a pinned binding.
Other tables include `task_workflow_holders` (the last holder per task and pool),
`task_status_visits`, `task_transition_requests` (at most one `pending` per
task), and `task_artifacts`. Workflow mutations append `workflow.transitioned`,
`workflow.transition_requested`, `workflow.moved`, `workflow.cancelled`, and
`artifact.set` task events, and queue bindings append `queue.workflow_bound` and
`queue.workflow_cleared`, in the same transaction as the change. See
[Task workflows](/docs/task-workflows).

`task_queue_secrets` holds per-queue secret values for workflow scripts in
plaintext, deleted with their queue. No read route returns a secret value.
Setting and removing a key append `queue.secret_set` and `queue.secret_removed`
with the key only. A row with `secret = 0` is a plain queue env var whose
value the env routes return, with `queue.env_set` and `queue.env_removed` events.

`task_script_runs` records every check and watch run
(kind, script, mode, state, verdict, exit code, message, process id, times, and
log path), with a unique partial index that allows one `pending` or `running`
run per task. `task_status_visits.next_watch_at` schedules the next watch
of an open script visit. `task_script_runs.holder` identifies the agent
a `run_as: agent` check ran as, which decides who may read its log.
A check moves its transition request to `applied`,
`rejected`, or `failed` in the transaction that records the run; rejections and
failures increment the visit's `rejected_requests` and `script_failures`
counters. Script runs append `workflow.script_run`,
`workflow.transition_rejected`, `workflow.transition_failed`, and
`workflow.script_failed` events; a quiet watch run appends none, and only the
newest 20 quiet runs of a visit are kept. Closing a visit by any route cancels
its pending transition request. See [Workflow run recovery](#workflow-run-recovery).

A customer's `release` decision sets `task_workflow_holders.released`
(default `0`) on the holder's row, which makes that
agent neither the previous holder nor free for the task in that pool, with
either value of `sticky_holder`, until another agent replaces the row or an
operator move deletes it. `task_workflow_holders.unavailable_since`
records when the holder was first seen unable to work. Each dispatch clears
it. Tasks compares it with the `unavailable_grace` limit. A
pause writes one of `idle_iterations`, `rejected_requests`, `script_failures`,
or `holder_unavailable`, together with category `wait_customer`, an open
customer wait authored by `system:workflow`, and a `workflow.paused` event; a
resume decision, an operator move, or a cancel clears it, and a decision or move
appends `workflow.resumed`. Both are written in the transaction that changes the
task. A resume decision writes `task_status_visits.resumed_at` on the
open visit. An iteration that started before that time does not count
as idle. See [Task workflows](/docs/task-workflows#pauses).

`task_status_visits.workflow_digest` records the digest the task was
pinned to when it entered the status. An operator upgrade changes
`tasks.workflow_digest` to the queue's current binding and enters the new
version's initial status in one transaction, with a `workflow.upgraded` event;
the visits of the earlier version stay as history. See
[Task workflows](/docs/task-workflows#upgrading-a-task-to-the-queue-version).

`task_status_visits.owner_pool` (default empty) records the
pool that owns a customer status in the customer's place, copied from the
queue env var `CUSTOMER_AGENT_POOL` when the task enters the status.
Triggers keep `tasks.workflow_owner_kind` at `pool`
while such a visit is open. See
[Task workflows](/docs/task-workflows#a-pool-in-place-of-the-customer).

`task_queue_source_runs` stores a durable record of every run
of a workflow source (queue, source, script, image digest, state, verdict, exit
code, message, number of tasks created, process id, times, and log path), with a
unique partial index that allows one `running` run per queue and source.
`task_queue_source_items` records every item key a source turned into a task, keyed by
queue, source, and key. A source run creates its tasks, their artifacts, and
their keys in the transaction that records it, so a crash never repeats a task;
keys are never deleted, so a removed task is not created again. A quiet run
leaves no event and only the newest 20 quiet runs of a source are kept; a failed
run appends the queue event `queue.source_failed`. See
[Task workflows](/docs/task-workflows#sources).

### Workflow run recovery

The worker enumerates `running` rows of both run tables before scheduling.
A directory alone cannot create a run. It derives the [run directory](/docs/task-workflows#stored-state)
from the owner and ID even if the PID or log path is missing. The owner-only
`run.state` holds a versioned identity (kind, task key or queue and source,
ID and stored start time), the script PID if launched, and a final record
with the finish time, exit information and sanitized result.

- A held lock means the worker must wait. A `run.stop` marker requests
  cancellation or service shutdown. The first request wins.
- A released lock and complete, matching record let the worker apply the
  original result. It rechecks task cancellation or source binding inside
  the transaction. If the write fails it retries, even across another restart.
- Missing, incomplete or incompatible evidence after lock release means
  interruption. The worker signals a leftover script only after proving
  ownership from its environment. A PID or `result.json` alone proves
  neither liveness nor completion.
- A database listing or file inspection error blocks new claims until the
  worker can account for the outstanding work.

The Tasks snapshot contains the rows. It does not copy recorder files or
live processes. See [Restarts and upgrades](/docs/task-workflows#restarts-and-upgrades).

## Team imports

[Compose](/architecture/modules#the-compose-module) holds the SDK workdir
lock and stages each import in
`<base-dir>/plugins/compose/workdir/team-imports/<id>/`. The operation
file records progress, edited YAML, resolved image references and the
update decision. A running import renews a lease once a minute. A status
read marks it interrupted if both the lease and progress are older than
five minutes. Group membership and agents remain in the core database.

## Image assignment state

Only [Stores](/architecture/modules#the-stores-module) opens
`<base-dir>/plugins/stores/workdir/stores.db`. The core database has no
`image_stores` table. Each `image_stores` row in the module database holds
the unique name and source, automatic build policy (`auto_interval_minutes`,
`auto_images`, `auto_last_run_at`) and `auto_results`, a JSON array with the last automatic
build attempt of each selected image (`image`, `selector`, `at`,
`image_version`, `error`). A cycle replaces the entry of the image it built,
and `store auto` drops the entries of deselected images. The `ref`
column selects the branch, tag or commit of a Git Store
(`''` is the default branch of the remote). The checked-out commit is read
from the clone, not stored. Git clones live under
`<base-dir>/plugins/stores/workdir/stores/<name>/`. Local absolute sources
stay in place. Stores reads names, versions and diagnostics from `images/`
on disk for every view. Store refresh and build preparation are
serialized so a pull cannot race source freezing. Store builds then use the
ordinary image snapshot and publication path below.

Workflow images live on disk under `<base-dir>/workflows/<name>/`. Content is
addressed by SHA-256 digest in `refs/<digest>/`, and tags are pointer files in
`tags/` that hold a digest. The `task_workflow_images` table records the
manifest of each published digest, so a manifest can be read from SQLite
without touching the filesystem; a unique index on name and version keeps one
digest per published version. At startup Tasks restores missing rows from disk
and removes rows for missing content unless a queue or task still needs
them. It then installs a local tag resolver for queue transactions and
checks tag bindings once the [authenticated client](/docs/architecture/modules#tasks-startup)
is ready. The commands, prompt preparer and script worker share this registry.

If recording new content fails, the registry restores the previous tags
before deleting the new content. If restoration fails it keeps the content.
After every successful build or import, including repeats, the registry
releases its lock and notifies Tasks to check queues following that image's
tags. Tasks logs any failure. Startup reconciliation catches missed moves.
See [Workflow images](/docs/workflow-images).

The `sticky_holder` setting of a workflow and of its pool statuses lives only
in that manifest JSON, in the parsed definition. No migration adds a column for
it. A manifest without the field, such as one built before the setting
existed, reads as `false`. Dispatch reads the value from the manifest of the
digest that the task pins. See
[Dispatch](/docs/task-workflows#dispatch).

Directories left under `<base-dir>/store/versions/` by an older release are
untouched legacy data. Current daemons neither read nor refresh them.

Each agent row owns an active image ref/digest and a separate pending
ref/digest/error. Selecting another image changes only the pending fields. The
iteration launch gate validates and stages that artifact, reconciles image
capabilities, and promotes active plus pending state in one guarded transaction.
Every new iteration snapshots its image ref, source `image_version` when
present, digest, and prompt-template hash, so later switches cannot rewrite
historical execution identity. Historical iterations and legacy images keep an
empty version instead of inheriting the ref's current value.

The agent row remains authoritative during crash recovery. An incomplete local
image swap is either rolled back to the DB-active backup or completed when the
already-promoted image digest matches the row. Each unpacked image records the
ref it was materialized for and a daemon-owned id marker, so two generations of
one ref cannot be confused. Provisioning unpacks an image atomically: it writes
a staging directory next to the agent's `image/`, syncs it, and renames it into
place, so a failed unpack leaves no partial `image/` and a repeated provision
keeps no stale files. A crash while the staging directory is written, or
between the two renames, can leave `.unpack-*` staging or backup directories
under the agent root; the next provisioning of that agent removes them. Generations are kept by id under
`images/<name>/refs/`, so active and pending assignments survive a moved tag.
Harness, model, effort, environment, CWD, context, workdir, mail, history,
and group are not image assignment fields.

Image content is addressed by ref id, the digest of its content (see "Refs,
tags and identity" in [Images](/docs/images#refs-tags-and-identity)). A tag is a pointer file
naming that id. Archives from earlier releases keep their id: either
`sha256(name + "\n" + image_version)` or the archive file digest. One build
publishes one ref and moves every requested tag onto it, so a versioned tag and
`latest` always agree. Content stored under an id is never rewritten. A build
of an `image_version` that is already stored with other content fails with
`image_version_conflict` unless it is forced. The build records where those
tags pointed, then commits every source snapshot and provenance row in one
SQLite transaction. A failure restores the tags and deletes only content the
build introduced, never a generation an agent may be pinned to. There is no
publication journal. A store written before this model is migrated once at
daemon startup, keeping each archive's digest as its ref id so pinned digests
keep resolving.
Image locks keep every reader off an uncommitted generation. Ordinary,
editable-source, agent-authored, compose, and import publication take the lock
of the one image name they write, so publications of different names run in
parallel and publications of one name run one at a time. Assignment,
activation, provisioning, reprovisioning, removal, and migration read or
change several names, so they take the store-wide lock, which excludes every
name lock. The locks are in-process: `tariboyd` is the one process that writes
the image store. Compose publishes through the daemon rather than writing its
image store from the client process.

## Restart handoff

A running iteration is owned by `tariboy-shim`, not by the lifetime of the
daemon process. During a graceful daemon restart, cancellation detaches the old
engine observer without changing the durable iteration row from `running`.
Before any of that, the replacement daemon reconciles each stored agent's bin
shims against its active image (see
[Agent bin shims](/docs/architecture#agent-bin-shims)), so adopted work
continues with the launchers pinned by that image.
The replacement daemon enumerates live shim sockets before starting loop
engines, adopts each matching iteration, and finalizes the existing row when
`result.json` appears. It never launches a duplicate shim while adoption is in
progress.

Pending adoptions are also registered as current live iterations inside the
replacement manager. Terminal attach, resize, input, screen, and Kill RPCs
therefore continue to reach the original shim before the normal loop engine is
created. Start remains idempotent during this window, direct Exec cannot bypass
the adoption barrier, and post-adoption startup reloads the current persisted
Enabled value instead of using a pre-restart snapshot. Restart records one
replacement interactive-run intent until handoff completes, even for an agent
that runs no autonomous iterations; the engine consumes that intent through a launch gate
shared with Stop, so a later Stop can cancel work that has not started. The gate
is acquired after external tmux checks and covers the durable launch or
manual-collision outcome. If Stop then races detached process creation, the
runner uses bounded cooperative shim Kill so the shim stops its owned harness
process group or tmux session. An unreachable interactive shim receives an
explicit tmux kill. The final managed fallback signals the spawned shim to
force-kill its separately owned non-interactive harness group, then escalates
against the outer shim group after a short bound. This cleanup is skipped when
the row is still `running` for daemon handoff. Shim connections are acquired
under the handoff lock with a finite dial timeout, preventing a pending control
operation from crossing into a replacement iteration when the stable socket
pathname is reused without allowing a wedged listener to block lifecycle
operations indefinitely.

The durable completion flag follows the same lifecycle on both sides of a
restart. Once an adopted iteration calls `i-am-done`, the replacement manager
allows the harness a two-second grace period to exit naturally, then sends the
shim exactly one cooperative Kill request if no `result.json` has appeared.
The shim writes the result and adoption finalizes the original row, preserving
the productive or `--idle` declaration recorded with the completion flag.

The AI-proxy endpoint and active per-iteration leases are carried through the
same restart, so harness retries reconnect after the short listener outage.
If the old shim is no longer reachable, adoption is the component that
terminally classifies the stale row as `harness_error`.

Script runs follow the same handoff, owned by the `scripts` module. The
module starts each run as `tariboy-module-scripts __script-run -- ARGV`; runs
that an earlier daemon started as `tariboy-shim __script-run -- ARGV` follow
the same protocol. This wrapper leads the run's process
group, and its pid is `script_runs.pid` in the module database. The module
creates the state file
`agents/NAME/scripts/RUN.state` next to the run log, takes an exclusive
`flock` on it, and passes it to the wrapper as fd 3. The lock stays with the
wrapper until it exits. When the script ends, the wrapper writes its result to
the file as JSON: `exit_code`, `signal`, or `start_error`. The supervisor
decides how a run ended from this file, not from `wait`. A held lock means the
run is alive. A free lock with a result means the run ended with that result.
A free lock without a result, or no file, means the process is lost. The pid
takes no part, so a reused pid never looks like a live run. Later versions
read this file, so its fields are added but never renamed.

`daemonctl.Restart` creates the marker file `daemon-handoff` in the runtime
directory before it stops the daemon, and removes it when the stop fails.
`tariboy update` and `tariboy daemon restart` use `daemonctl.Restart`.
`tariboy daemon stop` creates no marker. A daemon that stops with the marker
sends its modules `module.stop` with reason `handoff`, and the `scripts`
module leaves its runs `running`. Without the marker the reason is `stop`, and
the module sends `SIGTERM` to each run's group, `SIGKILL` after two seconds,
and records `interrupted`; `plugin disable` and `plugin rm` (reason `disable`)
do the same. A module crash sends no hook and leaves the runs running. The
next daemon removes the marker at start. The next module process, before it
recovers stale runs, adopts each `running` run whose wrapper is alive or has
written a result, and applies a pending cancellation request again. Recovery
records every other `running` run as `interrupted`, or as `cancelled` after a
cancellation request.

A daemon stop, with or without the marker, waits for every module to stop:
up to 5 seconds for `module.stop` and 5 more after `SIGTERM`.
`tariboy daemon stop` and the Desktop app wait up to 15 seconds for the daemon
to exit.

:::danger[This is why test daemons must be isolated]
Two daemons pointed at the same base dir share the same DB and loop managers and
will double-run each other's agents — double-executed iterations and reaped
sessions. Always isolate a test daemon with its own base dir, runtime dir, and
the web UI disabled. See [Development → Test isolation](/docs/development#test-isolation).
:::
