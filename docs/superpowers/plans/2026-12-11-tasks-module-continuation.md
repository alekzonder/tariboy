# Tasks Module: Continuation After Pull Request 4b

> **For agentic workers:** this is the programme roadmap, not an implementation
> plan. Execute one pull request at a time from its own detailed plan.
> The current implementation plan is
> [`2026-12-13-tasks-module-pr763b-goal-mail.md`](2026-12-13-tasks-module-pr763b-goal-mail.md).
> The historical programme handoff, including host paths and the earlier
> pause after Task 1, is
> [`2026-12-11-tasks-module-project-handoff.md`](2026-12-11-tasks-module-project-handoff.md).

**Goal:** finish stage 2 of the core/modules split: Native Tasks, Goal and
workflow run in a separate `tariboy-module-tasks` process with their own
database, while the daemon without them keeps running agents, iterations and
mail.

**Architecture:** preserve the customer's chosen approach: seams first, the
process and data move last. Tasks remains embedded while each remaining direct
call, import and SQL crossing becomes a platform mechanism. Split the former
PR 6 into 6a/6b/6c for the same reason PR 4 was split: independent reviewable
boundaries and a working, releasable `main` after every pull request.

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
- The PR 7.6.3b base is `76abcc08`, with 0 family imports, 1 core import and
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
  ordering, cursor-expiry recovery and initial cursor-load retry.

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

### 5. PR 7 — process, module database and handover

The process and database switch together in the last PR. The preparatory
changes below keep the embedded service available and the original database
authoritative. The table counts reflect the schema after migrations.
Design and test each part against the preceding merge before moving on.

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
     accepted tool call. Keep it available before data transfer when switching
     to a separate process. Environment and audit callbacks stay in process.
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
5. **Database and recovery.** Merged as #395 from the [PR 7.5.1 plan](2026-12-13-tasks-module-pr751-handover-values.md)
   and [design](../specs/2026-12-13-tasks-module-pr751-handover-values-design.md) for lossless
   pages, compaction conflicts, size limits and strict client validation.
   Deploy the host and SDK together. Tasks stays embedded with no legacy
   grant or schema change. Scripts retains compatibility with older hosts.
   For rollback, stop the daemon and start the PR 7.4.4 build (#394) on the
   same base. No restore is needed. Use the strict adapter for future imports.
   Merged as #396 from the [PR 7.5.2 plan](2026-12-13-tasks-module-pr752-private-database.md) and
   [design](../specs/2026-12-13-tasks-module-pr752-private-database-design.md) to prepare
   the private database and consistent snapshots. Deploy PR 7.5.2 as an
   ordinary daemon update. Embedded Tasks still uses `tariboyd.db` and
   its backup, including with `--modules=off`. For rollback, stop the daemon
   and start the PR 7.5.1 build (#395) on the same base. Neither direction
   requires a data migration or restore.

   At the process switch, register `data.snapshot` before building
   `Handler()`, which captures the hook set. Return `module_unavailable`
   until the database is ready, the import and trigger installation have
   committed and all handover acknowledgements have succeeded. Pass the
   request directory to the private database and return the path in a
   local `{path}` result. Drain snapshots before releasing the SDK workdir
   lock. The core and module backups capture separate instants. A disabled
   module may have no copy. If confirmed local data is missing, require
   recovery from a suitable backup and refuse to import stale core rows.

   Merged as #397 from the [PR 7.5.3 plan](2026-12-13-tasks-module-pr753-import.md) and
   [design](../specs/2026-12-13-tasks-module-pr753-import-design.md) for the staged import,
   recovery and confirmation rehearsal.
   The authenticated Unix rehearsal compared every column of 30 populated
   tables after reopening, all 14 allocation counters and eight trigger
   definitions. It covered an empty installation, deleted tails, a lost
   server pass, compaction between pages and a lost acknowledgement after
   commit. Two service starts preserved pending work and adopted both
   recorder files. The grant belongs only to the isolated test server.
   Deploy PR 7.5.3 as an ordinary daemon update. Tasks stays embedded and
   continues to write `tariboyd.db`, including with `--modules=off`. For
   rollback, stop the daemon and start PR 7.5.2 (#396) on the same base.
   Neither direction needs a migration or restore.

   Before PR 7.8, define how the host verifies that the two databases
   belong to the same installation and transfer, including after restore.
   Matching receipts alone cannot establish that. A reinstall clears the
   removal marker, so the host must distinguish intentional deletion from
   a lost private database before permitting a fresh start. Freeze all
   legacy writes, including agent deletion, restore and cleanup, across
   retries and restarts. A repair requires discarding the entire private
   copy before any acknowledgement. Once a POST may have committed, resume
   on that same frozen pair or restore a consistent pair. After ownership
   moves, downgrade is unsupported.
6. **Agent lifecycle.** Preserve Goal archive and restore semantics, removal
   counts and pool restrictions. Cover forced restore and recreation under
   the same name while Tasks is disabled, missing or temporarily unavailable.
   - Merged as #398 from the [PR 7.6.1 plan](2026-12-13-tasks-module-pr761-agent-incarnations.md) and
     [design](../specs/2026-12-13-tasks-module-pr761-agent-incarnations-design.md) for agent identities and guarded
     Goal projection before adopting private storage. Ship the embedded
     worker and host together. The core adds one migration and keeps
     `task_agent_goals` in the same database. A full core snapshot preserves
     identities. Existing agent archives remain readable. A new archive
     requires the destination's applied migration count to be at least
     the archive's count. For rollback while Tasks is embedded, stop the
     daemon and restart with #397. It can open the upgraded database but
     loses the replacement guard. Starting the old binary leaves the migration
     count unchanged. Keep a pre-upgrade snapshot for schema rollback.
   - **PR 7.6.3** must protect the local Goal row, including delayed
     `SyncAll` seeding, delivery in the core transaction, recording delivery
     and replay after a cursor expires. Check all agents, including disabled
     ones, and the applied configuration revision before use. Preserve
     iteration accounting even when skipping a stale Goal change.
   - **PR 7.6.4** must coordinate restore and finalization with the same
     per-name guard as removal, including running work and module export
     and import. Test skipped imports and mismatched snapshots.
     An old worker's `FinalizeRunningIteration` can still target a restored
     running row with the same ID. The resulting event can be newer than
     `event_after`. Prove the old worker has joined or guard finalization
     before enabling this path.
   - Before removing embedded registration, inventory all supported
     installed field writers. Only embedded Tasks currently ships with
     `agents.fields`. Scripts uses read-only agent views. The v1 omission
     exception applies to every authorized process regardless of install
     date. Require `incarnation` for the replacement Tasks process using
     verified host policy at every start. Test that a copied manifest or
     name cannot select that policy and that switching to the process
     never restores unguarded Goal writes.

   - **PR 7.6.2a** merged as #399. It adds migration `0092` and the conditional
     `agent-references` routes. See the [plan](2026-12-13-tasks-module-pr762a-pool-references.md) and
     [design](../specs/2026-12-13-tasks-module-pr762a-pool-references-design.md) for
     the host API and removal ordering. No shipped manifest requests
     `agents.references`. Only fixtures connect removal and restore to the
     same coordinator as the API. Embedded Tasks still uses the shared
     pool foreign key, including with `--modules=off`. A bind after hook
     allowance can still reach that constraint after shutdown starts.
     For rollback while both new tables are empty, stop the daemon and
     start #398 on the upgraded database. It retains the applied migration
     count of 97. A fresh #398 database at 96 rejects new agent archives.
     Keep a pre-upgrade snapshot for schema rollback.

   - **PR 7.6.2b** merged as #400. It rehearses the [private pool protocol](2026-12-13-tasks-module-pr762b-private-pool-references.md)
     in two isolated databases. Under the SDK lock, verify the pair and
     import identities before confirming the handover. On admission,
     reconcile live memberships and references at a confirmed version.
     Reserve before committing and release only after checking every
     queue. The tests interrupt a helper before and after commit, delay
     requests and replies, race removal and purge, and exercise forced
     replacement. Embedded Tasks retains the shared foreign key and its
     teardown race. Roll back by stopping the daemon and starting PR
     7.6.2a (#399) on the unchanged shared database.

   - **PR 7.6.3a Goal cooldowns** merged as #401. On 64-bit Linux, #393 and #394
     retried after three months because `goal_delivery_cooldown_s=10000000000`
     overflowed `time.Duration`. #393 logged `pause_s=-8446744073`. The
     audit endpoint in #394 rejected that value, leaving the retry unlogged.
     The [plan](2026-12-13-tasks-module-pr763a-goal-continuity.md) keeps
     the two cooldown checks and the audit in integer seconds.
     `TestRedeliveryLongCooldown` reproduces the early letter with no prior
     delivery and checks both deadlines to the nanosecond. The private
     socket test verifies one audit entry with `pause_s=10000000000`.
   - **[PR 7.6.3b](2026-12-13-tasks-module-pr763b-goal-mail.md)** checks
     `if_goal` before insertion or duplicate lookup and
     `if_recipient.source_seq` on every iteration close attempt. Both
     consult the same removal and restore marker inside the mail writer.
     Legacy intents may predate completion events. If the recipient still
     exists, even an exact match cannot prove its lifetime. Absence permits
     only a temporary zero sequence and an explicit zero count. Older
     binaries may ignore the condition. Downgrade with a guarded close
     pending is unsupported. Test rollback on a matching pre-upgrade
     snapshot or verify there are no affected pending closes and prevent
     concurrent replacements.
   - **PR 7.6.3c** in the [Goal continuity design](../specs/2026-12-13-tasks-module-pr763a-goal-continuity-design.md)
     covers ownership after handover and recovery from gaps in the event
     log. Tasks still runs embedded against the shared database. Local
     selection, seeding, notification suppression and post-send delivery
     marks can still cross a replacement. PR 7.6.4 must protect finalization
     when a worker ends after restoration of the same iteration ID.

7. **Boot ordering.** Reserve shipped names even with modules off. Register
   enabled bundled modules before sweeping ownerless data.
   PR 7.7 must prove the installation pair, frozen source and process
   provenance through restarts and define who owns the workdir throughout
   deletion and reinstall. Disablement, a missing package, modules off and
   the ownerless data sweep preserve references. `OnModuleRemoved` fires
   before filesystem deletion. Finish an interrupted tombstoned deletion
   before reinstall. Only after confirmed workdir removal may the host
   retire the old handover data and release that owner's references in
   one transaction. Unknown state or failed cleanup authorizes no release.
   Re-enabling the module must never reimport discarded pools.

   At every process start, including restarts and upgrades, verify the
   shipped Tasks executable beside the daemon and the installed manifest
   and executable against that release. A name or stored bundled flag alone
   is insufficient. Only after verification may the host mint a privileged
   token (including `audit.redelivery`), pass the two absolute data paths or
   attach the seven deadline exceptions. Keep the module lock and private
   database in the module workdir. Preserve symlink spellings for recorded
   paths. Resolve relative local source paths in direct HTTP workflow
   validation and build requests against the daemon working directory,
   even when the module runs elsewhere. Keep CLI path conversion and Store
   leases intact.
   Make the authenticated core API available during import. Resolve first-run
   customer adoption and preserve tools for existing iterations. Supply the
   chosen login and the previous customer principal before starting Tasks.
   Replay pending renames from the imported customer cursor before orphan
   cleanup, notification delivery or the first Goal reconciliation. A regression
   test must cover an operator changing `customer_login` followed by retention
   pruning unrelated module events. A cursor expiry by itself must never
   transfer ownership of existing tasks to that new login. Gate new
   work and readiness on migration, queue addresses and limits. Exercise
   absent, disabled, unavailable and restarting providers.
8. **Switch ownership.** Activate `cmd/tariboy-module-tasks`, its restricted
   legacy table list, `agent_bins` for `ttasks` and `data.snapshot`.
   PR 7.8 freezes legacy writes and retires embedded registration. In
   one migration, seed the owner version and every distinct legacy member,
   then rebuild the legacy member table without its agent foreign key.
   Preserve the pool foreign key, uniqueness, positions and index. Test
   rollback, first boot without a process and unbinding with stale legacy
   rows. Replace the shared foreign-key proof only at this switch.

   Wire one reference guard into the API, removal and restore before
   accepting holds. Grant `agents.references` only to the verified process.
   Require complete import, identity checks and reconciliation before
   dispatch. Retry pending repair with a bounded deadline in an existing
   worker pass. Keep a single writer throughout upgrade. Verify clean installation,
   upgrade, `make build-core` and `--modules=off`. Include self-update,
   Desktop and remote packaging. Run `make check`, `make full-check`, applicable
   packaging gates and disposable-host checks where available. Downgrading
   after moving the database is unsupported.

Expected boundary: **0 / 0 / 0**.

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
| PR 7 | 0 | 0 | 0 |

The final targets and every SQL reduction are mandatory.

## Later programme stages

| Stage | Scope | Planning rule |
| --- | --- | --- |
| 3 | Assessments and metrics as a module; module-to-module calls through `modules.call:<name>` | New design and plan after stage 2 |
| 4 | Stores, registry, image-creator and image export/import | New design and plan |
| 5 | Compose and onboarding | New design and plan |
| 6 | Telegram on the module API instead of the operator socket | New design and plan |
| 7 | Core code under `internal/core`, including the location of shared contract packages | New design and plan |

The module frontend is a separate parallel track and is not part of this
backend roadmap. The stage-2 UI remains in the common bundle and shows the
existing missing-module errors.

## Deferred findings, not hidden blockers

The deferred PR 4b findings do not block this sequence. Their durable state
(cursors, outboxes, delivery timestamps and iteration dedupe state) must move
correctly in PR 7, but unrelated behaviour changes stay out of these PRs.
Examples of independent follow-ups are non-string `task_key` handling, event
wakeup fan-out, drain latency and Goal-attribution races.

PR 7.5.3 preserves close requests verbatim, including invalid JSON, retry
times, attempt counts and permanent failures. Keep retrying indefinitely
and let later requests proceed. Before activation, require an explicit
close result. A reported `closed=0` succeeds. A missing or malformed reply
must leave the request pending.

Keep one core delivery cursor per module across all its addresses, ordered
by letter sequence. Preserve `task_workflow_ingress_state` for compatibility
without reseeding that cursor. Before activation, decide how long to retain
the deduplication keys and test redelivery after task creation commits but
the reply is lost, including across cleanup and an extended outage.
