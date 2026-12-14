# Tasks Module: Continuation After Pull Request 4b

> **For agentic workers:** this is the programme roadmap, not an implementation
> plan. Execute one pull request at a time from its own detailed plan.
> The stage 2 switch plan is
> [`2026-12-13-tasks-module-pr79-switch.md`](2026-12-13-tasks-module-pr79-switch.md).
> The historical programme handoff, including host paths and the earlier
> pause after Task 1, is
> [`2026-12-11-tasks-module-project-handoff.md`](2026-12-11-tasks-module-project-handoff.md).

**Goal:** finish stage 2 of the core/modules split: Native Tasks, Goal and
workflow run in a separate `tariboy-module-tasks` process with their own
database, while the daemon without them keeps running agents, iterations and
mail.

**Deployment decision, 13 December 2026** — [Clean start](../specs/2026-12-13-tasks-module-clean-start-design.md)
applies to stage 2 and all remaining stages. The operator will prepare an
empty installation. No legacy data transfer, automatic cleanup or in-place
upgrade is planned. Keep normal persistence and recovery on the new version.
Earlier plans and the historical handoff describe superseded requirements.

The process switch in PR 7.9 completes stage 2 on the switch branch.
Earlier entries describe the implementation at the time of each PR.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md`, with the
stage-1 model in `docs/superpowers/specs/2026-12-07-core-and-modules-design.md`.

## Starting point

- Stage 1 and its follow-ups are merged: #375 and #376.
- Tasks PR 1, 2, 3, 4a and 4b are merged: #377, #378, #379, #380 and #381.
- Tasks PR 5 is merged as #382; its rebase-merge is `86ea6bb0`.
- Tasks PR 6a is merged as [#383](https://github.com/alekzonder/tariboy/pull/383).
- Tasks PR 6b is merged as [#384](https://github.com/alekzonder/tariboy/pull/384).
- Tasks PR 6c.1 is merged as [#385](https://github.com/alekzonder/tariboy/pull/385).
- Tasks PR 6c.2 is merged as [#386](https://github.com/alekzonder/tariboy/pull/386).
- Tasks PR 6c.3 is merged as [#387](https://github.com/alekzonder/tariboy/pull/387).
- Tasks PR 7.1 is merged as [#388](https://github.com/alekzonder/tariboy/pull/388).
- Tasks PR 7.2 is merged as [#389](https://github.com/alekzonder/tariboy/pull/389).
- Tasks PR 7.3 is merged as [#390](https://github.com/alekzonder/tariboy/pull/390).
- Tasks PR 7.4.1 is merged as [#391](https://github.com/alekzonder/tariboy/pull/391).
- Tasks PR 7.4.2 is merged as [#392](https://github.com/alekzonder/tariboy/pull/392).
- Tasks PR 7.4.3 is merged as [#393](https://github.com/alekzonder/tariboy/pull/393).
- Tasks PR 7.4.4 is merged as [#394](https://github.com/alekzonder/tariboy/pull/394).
- Tasks PR 7.5.1 is merged as [#395](https://github.com/alekzonder/tariboy/pull/395).
- Tasks PR 7.5.2 is merged as [#396](https://github.com/alekzonder/tariboy/pull/396).
- Tasks PR 7.5.3 is merged as [#397](https://github.com/alekzonder/tariboy/pull/397).
- Tasks PR 7.6.1 is merged as [#398](https://github.com/alekzonder/tariboy/pull/398).
- Tasks PR 7.6.2a is merged as [#399](https://github.com/alekzonder/tariboy/pull/399).
- Tasks PR 7.6.2b is merged as [#400](https://github.com/alekzonder/tariboy/pull/400).
- Tasks PR 7.6.3a is merged as [#401](https://github.com/alekzonder/tariboy/pull/401).
- Tasks PR 7.6.3b is merged as [#402](https://github.com/alekzonder/tariboy/pull/402).
- Clean start is merged as [#403](https://github.com/alekzonder/tariboy/pull/403).
- Goal restart is merged as [#404](https://github.com/alekzonder/tariboy/pull/404).
- Iteration ownership is merged as [#405](https://github.com/alekzonder/tariboy/pull/405).
- Goal archive is merged as [#406](https://github.com/alekzonder/tariboy/pull/406).
- Private startup is merged as [#407](https://github.com/alekzonder/tariboy/pull/407).
- Mail restart is merged as [#408](https://github.com/alekzonder/tariboy/pull/408).
- The Process switch base is `1a52ce7b`, with 0 family imports, 1 core import and
  no SQL crossings.

## Programme rules

1. The operator OpenAPI snapshot and generated UI types do not change in stage
   2. The module API snapshot only grows.
2. Existing HTTP paths, response shapes, error codes and texts, prompt bytes,
   tool routes, letter senders and idempotency keys stay unchanged unless the
   stage-2 design explicitly names the difference. PR 5 deliberately adds the
   truthful registry-derived `task_agent_goals` entry to `agent.rm`'s deleted
   list; the OpenAPI schema and UI types still do not change.
3. Neither side calls through the module boundary while holding a database
   transaction or the single writer connection. Core reads happen before a
   transaction; projection writes happen after commit and are retried.
4. The three boundary lists only shrink. A new exception requires a stated
   reason and review approval.
5. Every behaviour change starts with a focused failing test and ends with the
   affected package tests. Run `make check` at large integration boundaries and
   before final handoff; use isolated daemon state everywhere.
6. No version bump, no merge commits and no attribution trailers. Rebase onto
   `origin/main`; never merge `main` into the branch.

## Stages

### 0. Land PR 4b

PR 4b (#381) is merged. Start every later branch from fresh `origin/main`, not
from an older local checkout.

### 1. PR 5 — agents, Goal state and iteration history

Merged as #382 (`86ea6bb0`) from
`2026-12-11-tasks-module-pr5-agents.md`.

- Expanded read-only agent, group and iteration projections through `agents.read`.
- Added `agent_fields`, `agents.fields` and a static, ownership-checked field
  projection route.
- Moved the current Goal key and last delivery time to Tasks-owned state; the
  core columns are eventually repaired projections for unchanged operator
  responses.
- Removed every Tasks-family SQL read or write of `agents`, `groups`,
  `iterations` and `daemon_config`.
- Moved pool-based removal refusal to `agent.remove.check`.
- Moved customer-login adoption to `customer.renamed`, including startup
  ordering, cursor-expiry recovery and initial cursor-load retry. PR 7.7
  removed this behavior to preserve authorship across login changes.

Final boundary: 21 family imports, 17 core imports and **19 SQL crossings**.

### 2. PR 6a — service routes, metrics and assessments

Merged as #383 from
[`2026-12-11-tasks-module-pr6a-service-routes.md`](2026-12-11-tasks-module-pr6a-service-routes.md),
from the design in
[`../specs/2026-12-11-tasks-module-pr6a-service-routes-design.md`](../specs/2026-12-11-tasks-module-pr6a-service-routes-design.md).

- Add `api.service_routes` for core-to-module calls, not operator gateway
  routes and not the stage-3 `modules.call:<name>` permission.
- Move metrics, the task-facing part of assessments and task titles in Usage to
  those routes.
- Put shared data types into neutral contract packages.
- Preserve the design's explicit snapshot consistency, assessment validation
  window and per-route degradation: metrics no longer has one cross-domain SQL
  snapshot, and assessment validation is no longer atomic with its insert.

The final boundary is
**21 family imports, 16 core imports and 7 SQL crossings**. All seven SQL
crossings belong to nightly maintenance.

### 3. PR 6b — nightly maintenance and neutral Compose contracts

Merged as #384 from the [PR 6b plan](2026-12-12-tasks-module-pr6b-maintenance-compose.md)
and [design](../specs/2026-12-12-tasks-module-pr6b-maintenance-compose-design.md).

- After backup, snapshots and iteration pruning, the core dispatches
  `maintenance.nightly` outside its transactions. Embedded Tasks owns both
  cleanup transactions and post-commit file removal. The hook preserves
  committed counts alongside cleanup errors.
- Compose uses `internal/taskproto` for queue types and the shared
  `workflowfile` and `workflowarchive` packages under `internal/workflowproto`
  for parsing and offline verification.
- One Store import moved forward from PR 6c. The inventory in
  `internal/stores/workflows.go` imports the shared parser so Compose can
  use `stores.ValidName` without linking the Tasks family indirectly.
  Store source resolution remains in PR 6c.

The boundary tests measure **19 family imports, 11 core imports and 0 SQL
crossings** after PR 6b. `TestContractDependencies` also checks the
transitive production dependencies of Compose and the three contracts.

### 4. PR 6c — workflow images and thin embedded registration

#### PR 6c.1 — operation writes

Merged as #385 from the
[implementation plan](2026-12-12-tasks-module-pr6c1-operations.md)
and [design](../specs/2026-12-12-tasks-module-pr6c1-operations-design.md).

Bundled modules can use `operations.write` through the Unix client. The
core runner owns persistence, logs, results, events and interruption.
Each build belongs to one opening connection and token lifetime. Both
daemon cancellation and listener failure release open leases before HTTP
shutdown completes.

The measured boundary remains **19 family imports, 11 core imports and
0 SQL crossings**. At that point Tasks still used the original core build handler.
PR 6c.2 activates the permission and moves workflow commands, archives and
Store access. PR 6c.3 moves service construction and workers.

#### PR 6c.2 — workflow commands and archives

Merged as #386 from the
[implementation plan](2026-12-12-tasks-module-pr6c2-workflow-images.md)
and [design](../specs/2026-12-12-tasks-module-pr6c2-workflow-images-design.md).

- Move workflow commands and raw export/import routes to the manifest.
  Keep local version commands available offline.
- Activate `operations.write` and `stores.workflows.read` in Tasks. Preserve
  CLI log following, detach and validation exit codes, as well as long
  `wait: true` requests and error details.
- Keep Store sources stable while the module reads them without importing
  `internal/stores`. Confirm the lease after capture and before publication.
- Keep operator routes, schemas, archive checks and credentials unchanged.
- Remove the old core handlers, `registry.TaskControl` and `Ctx.Tasks`.

The boundary tests measure **18 family imports, 6 core imports and 0 SQL
crossings**. The module API adds two Store paths and four schemas. The
operator snapshot, generated UI types, response goldens and command
reference are unchanged.

#### PR 6c.3 — thin embedded registration

Merged as #387 from the [implementation plan](2026-12-12-tasks-module-pr6c3-embedded-registration.md)
and [design](../specs/2026-12-12-tasks-module-pr6c3-embedded-registration-design.md).

- Move the Tasks composition root and workers out of `internal/daemon`.
  Preserve startup ordering, readiness, shutdown and embedded operation
  with external modules disabled.
- Remove the remaining core imports of Tasks types outside embedded registration.

The boundary tests measured **13 family imports, 1 core import and 0 SQL
crossings**. The remaining import from `internal/daemon` to
`internal/modules/tasks` covers first-run customer discovery and embedded
registration.

### 5. PR 7 — process and private storage

#### Completed work

1. **Exact handover.** Merged as #388. [PR 7.1](2026-12-12-tasks-module-pr71-handover.md)
   and its [design](../specs/2026-12-12-tasks-module-pr71-handover-design.md)
   preserve 64-bit numbers in the SDK and the SQLite allocation counter
   across deletion of the highest row. Keep the Scripts allowlist unchanged.
2. **Portable packages.** Merged as #389 from the [PR 7.2 plan](2026-12-12-tasks-module-pr72-portable-packages.md)
   and [design](../specs/2026-12-12-tasks-module-pr72-portable-packages-design.md).
   The family now lives under `internal/modules/tasks`. It shares time,
   SQLite and cleanup helpers through the SDK and portable workflow formats
   through `internal/workflowproto`. The client host supplies transport and
   the command registry. The measured boundary is **0 family imports,
   1 core import and 0 SQL crossings**. The daemon still imports the module
   root for embedded registration and first-run discovery. Its service and
   workflow image store remain linked under their new paths. Remove all three
   link exceptions at the process switch.
3. **Workflow continuity.** Merged as #390 from the [PR 7.3 plan](2026-12-12-tasks-module-pr73-workflow-handoff.md)
   and [design](../specs/2026-12-12-tasks-module-pr73-workflow-handoff-design.md).
   Embedded Tasks launches one recorder per check, watch or queue source.
   A restart or update leaves it running. An ordinary stop interrupts active
   work. Only launches made with recorder support can cross the handoff.
   Let older runs finish before upgrading and drain recorded runs before
   rolling back. The process switch must preserve the state format, file
   roots, stop and disable behavior and recovery before new claims.
4. **Core services.** Move one service boundary at a time.
   - Merged as #391 from the [PR 7.4.1 plan](2026-12-12-tasks-module-pr741-read-boundaries.md)
     and [design](../specs/2026-12-12-tasks-module-pr741-read-boundaries-design.md)
     for offline previews, a single registry snapshot per title batch and
     environment lookup outside the writer.
   - The [PR 7.4.2 plan](2026-12-12-tasks-module-pr742-core-projections.md) (merged as #392)
     and [design](../specs/2026-12-12-tasks-module-pr742-core-projections-design.md)
     move agent and group reads to the authenticated module API. Its private
     Unix listener serves embedded Tasks from startup cleanup through the last
     accepted tool call. Keep it available before the separate process
     starts reconciliation. Environment and audit callbacks stay in process.
     To roll back this step, stop the daemon and restart the PR 7.4.1 build
     (#391) on the same base. There is no schema change or data restore.
     `--modules=off` still runs embedded Tasks and uses the private listener.
   - Merged as #393 from the [PR 7.4.3 plan](2026-12-12-tasks-module-pr743-runtime-environment.md)
     and [design](../specs/2026-12-12-tasks-module-pr743-runtime-environment-design.md)
     to prepare workflow environments with bounded authenticated calls
     and preserve launch credentials, directory selection and cancellation.
     Deploy the core route and the bundled Tasks permission together in the
     same daemon. Bind the private client before following tags or admitting
     work. Missing support leaves jobs waiting. Keep descriptors 3, 4 and 9
     free in `BASH_ENV` during export capture. For rollback, stop the daemon
     and restart the PR 7.4.2 build (#392) on the same base. No schema change
     or restore is needed. This also restores the old profile handling,
     including possible disclosure of shell diagnostics.
   - Merged as #394 from the [PR 7.4.4 plan](2026-12-13-tasks-module-pr744-host-policy.md)
     and [design](../specs/2026-12-13-tasks-module-pr744-host-policy-design.md)
     to move Goal audit, supply explicit data roots and keep operator
     deadlines under host control. Deploy the new module route, embedded
     grant and client together. The core owns the agent log. Tasks reports
     a retry once after commit and accepts the risk of a missing entry.
     Both normal and `--modules=off` starts use embedded Tasks. For rollback,
     stop the daemon and start the PR 7.4.3 build (#393) on the same base.
     No database restore or file migration is needed.
5. **Private storage.** #395 added strict SDK reads, #396 added the
   private SQLite store and snapshots, and #397 rehearsed an importer.
   The clean start decision retires the Tasks importer. Scripts keeps its
   existing API and behavior.
6. **Agent lifecycle.** #398 added agent identities and guarded projections.
   #399 added the core reference API. #400 tested private pool reservations
   and recovery with a temporary host. #401 fixed cooldown arithmetic.
   #402 added conditional Goal sends and iteration closes. The running
   embedded service still relies on the shared pool foreign key.
7. [Clean start](2026-12-13-tasks-module-clean-start.md) removed the Tasks
   importer. Isolated tests check the initial schema, all eight triggers,
   default queue creation and pool reference reconciliation across restarts.
8. [Goal restart](2026-12-13-tasks-module-goal-restart.md) protects the
   private fixture's selections, workflow assignments and delivery against
   agent replacement. The reader preserves exact sequence numbers, applies
   retained toggles once and saves completion IDs across restarts. Tests
   cover admission, crash recovery and shutdown with two stores. Both
   daemon startup modes still use embedded Tasks.
9. [Iteration ownership](2026-12-13-tasks-module-pr764a-iteration-ownership.md)
   binds core iteration writes to the original agent incarnation. A forced
   overwrite waits for the destination marker and refuses active iteration
   work with `400 restore_failed`. An operator can retry after cleanup.
   An idle overwrite retires the old runtime after the core commit, even
   when a same-version archive contains the same running iteration ID.
10. [Goal archives](2026-12-13-tasks-module-pr764b-goal-archive.md)
    preserve the private Goal key and delivery time across explicit
    same-version restores in the two-store fixture. Tests cover late
    imports, lost replies, forced retries and recovery from the potentially
    stale projection when no local pair was committed. Embedded Tasks
    keeps the shared table in both startup modes.
11. [Supervised startup](2026-12-13-tasks-module-pr77-startup.md)
    exercises a verified sibling process on an empty installation and its
    own restarts. The host declares the enabled provider before agent
    reattachment. The child checks the installation ID under the SDK lock,
    recovers references, Goal, events and running workflows, and confirms
    complete queue and budget sets before serving. Tests cover a missing
    or disabled provider, crashes, delayed requests and recorder handoff.
    Both implementations resolve one customer login per daemon run and
    preserve authorship across event pruning. Production keeps embedded
    Tasks in both modes.
12. [Mail restart](2026-12-13-tasks-module-pr78-mail-restart.md)
    keeps one core cursor across queues. A complete, direct 2xx reply from
    the current handler allows a cursor write. The private fixture saves
    each successful trigger's sequence with its effect. Retrying the whole
    letter after partial success, a lost reply or a failed cursor write
    skips that effect even after key expiry and task cleanup. Embedded
    Tasks still relies on expiring keys. Separate question close retries
    keep the original filters and leave later questions open.
13. [Process switch](2026-12-13-tasks-module-pr79-switch.md) ships
    `tariboy-module-tasks` with `tariboy-tasks`. Tasks, Goal and workflow
    run under supervision with their own `tasks.db`, snapshots, pool
    references, agent archive hooks and durable trigger delivery. The
    daemon has no Tasks implementation dependency or Tasks tables.
    `make build-core` and `--modules=off` keep agents, iterations and mail
    working independently. Desktop and server releases require both
    Tasks programs. Later programme stages remain separate.

## Boundary ledger

| After | Family imports | Core imports | SQL crossings |
| --- | ---: | ---: | ---: |
| PR 4b | 23 | 17 | 39 |
| PR 5 | 21 | 17 | 19 |
| PR 6a | 21 | 16 | 7 |
| PR 6b | 19 | 11 | 0 |
| PR 6c.1 | 19 | 11 | 0 |
| PR 6c.2 (measured) | 18 | 6 | 0 |
| PR 6c.3 (measured) | 13 | 1 | 0 |
| PR 7.1 (measured) | 13 | 1 | 0 |
| PR 7.2 (measured) | 0 | 1 | 0 |
| PR 7.3 (measured) | 0 | 1 | 0 |
| PR 7.4.2 (measured) | 0 | 1 | 0 |
| PR 7.4.3 (measured) | 0 | 1 | 0 |
| PR 7.4.4 (measured) | 0 | 1 | 0 |
| PR 7.5.1 (measured) | 0 | 1 | 0 |
| PR 7.5.2 (measured) | 0 | 1 | 0 |
| PR 7.5.3 (measured) | 0 | 1 | 0 |
| PR 7.6.1 (measured) | 0 | 1 | 0 |
| PR 7.6.2a (measured) | 0 | 1 | 0 |
| PR 7.6.2b (measured) | 0 | 1 | 0 |
| PR 7.6.3a (measured) | 0 | 1 | 0 |
| PR 7.6.3b (measured) | 0 | 1 | 0 |
| Clean start (measured) | 0 | 1 | 0 |
| PR 7.6.3c (measured) | 0 | 1 | 0 |
| PR 7.6.4b (startup base) | 0 | 1 | 0 |
| PR 7.7 (measured) | 0 | 1 | 0 |
| PR 7.8 (measured) | 0 | 1 | 0 |
| PR 7.9 (measured) | 0 | 0 | 0 |

The final targets and every SQL reduction are mandatory.

## Later programme stages

| Stage | Scope | Planning rule |
| --- | --- | --- |
| 3 | Assessments and metrics as a module; module-to-module calls through `modules.call:<name>` | [Completed with PR 3.2](2026-12-13-assessments-module-pr32-switch.md) |
| 4 | Stores, image-creator and runnable image transfers. Registry commands stay in the CLI. | [Completed with PR 4.11](2026-12-14-stores-module-pr411-switch.md) |
| 5 | Compose and onboarding | [Completed with PR 5.3](2026-12-14-compose-module-pr53-switch.md) |
| 6 | Telegram on the module API instead of the operator socket | [Completed in #426](2026-12-14-telegram-module.md) |
| 7 | Core code under `internal/core`, including the location of shared contract packages | [Completed with the core package move](2026-12-14-core-package.md) |

The module frontend is a separate parallel track and is not part of this
backend roadmap. The stage-2 UI remains in the common bundle and shows the
existing missing-module errors.
