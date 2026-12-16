# Tariboy Core/Modules Programme — Complete Handoff

Date: 2026-12-11
Status: **paused by user request after PR 6a Task 1; no pull request opened**

> This is the entry point for the next engineer. It covers the complete
> core/modules programme, the merged history, the current checkout, the detailed
> PR 6a execution plan, later stages, invariants, verification evidence and the
> exact resume procedure. Do not redo completed work.

## 1. Immediate state

| Item | Value |
| --- | --- |
| Repository | `alekzonder/tariboy` |
| Worktree | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents` |
| Branch | `tasks-module-service-routes` |
| Fresh `origin/main` | `86ea6bb0e6f6fe16728328b7e7828ee13fc435b6` (PR #382 rebase-merge) |
| Planning commit | `1f7f7e1e02c3631572c0569345d43f559a6a5786` |
| Last product commit | `1540dfc5e787f9fe4c138cf8521c2300210b9c09` — `modkit: declare typed module service routes`; the following handoff commit is docs-only |
| Branch state | Linear; no merge commits. Two implementation/planning commits plus the docs-only handoff commit |
| Working tree | Clean apart from ignored SDD workspace |
| PR 6a progress | Task 1 implemented; Tasks 2–8 not started |
| Task 1 review | **Spec compliant; Task quality Approved; no Critical/Important/Minor findings** |
| Pull request | **Not created and branch not pushed, because the user stopped the work** |
| Current boundary | 21 family imports / 17 core imports / 19 SQL crossings |
| PR 6a target | 21 family imports / 16 core imports / 7 SQL crossings |

The ignored execution ledger and reports remain at:

```text
/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/
```

Do not delete that directory when resuming. It contains the task briefs, TDD
reports, pre-flight scan and review packages. The tracked plan and this handoff
are sufficient if the ignored directory is later lost.

## 1.1 Absolute paths on this host

**The next agent must continue on this same host and in this same worktree. Do
not create another worktree and do not start from a different checkout.**

| Purpose | Absolute path |
| --- | --- |
| Repository root / current worktree | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents` |
| Worktree git directory | `/home/agent/github/tariboy/.git/worktrees/tasks-module-agents` |
| Common git directory | `/home/agent/github/tariboy/.git` |
| This handoff | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-project-handoff.md` |
| Programme roadmap | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-continuation.md` |
| PR 6a detailed plan | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-pr6a-service-routes.md` |
| PR 6a design | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-11-tasks-module-pr6a-service-routes-design.md` |
| Stage-2 master design | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-08-tasks-module-design.md` |
| Stage-1 design | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-07-core-and-modules-design.md` |
| PR 5 plan | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-pr5-agents.md` |
| Contributor guide | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/docs/development.mdx` |
| Current module contract | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/docs/architecture/modules.mdx` |
| Boundary ledger | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/internal/modules/tasks/testdata/boundary.json` |
| SDD ledger | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/progress.md` |
| Task 1 brief | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/task-1-brief.md` |
| Task 1 report with RED/GREEN evidence | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/task-1-report.md` |
| Task 1 independent review diff | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/review-1f7f7e1e..1540dfc5.diff` |
| Task 2 brief, ready for resumption | `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/task-2-brief.md` |

Run every repository command with this working directory:

```bash
cd /home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents
```

Paths written as `internal/...`, `docs/...` or `scripts/...` later in this
handoff are relative to that absolute repository root. Operational paths needed
to resume are repeated in full above and in §10.

## 2. Programme objective and chosen architecture

The objective is to split Tariboy into a minimal daemon core and modules while
preserving the existing product. The final Tasks shape is a separate
`tariboy-module-tasks` process with its own SQLite database; a daemon without
Tasks must still run agents, iterations and mail.

The customer chose **seams first, process and data last**:

1. Keep Tasks embedded while replacing direct Go calls, imports and SQL with
   real platform mechanisms: manifest routes, module API calls, hooks, events
   and neutral DTOs.
2. Use the real Unix-socket protocol at every seam, including while the Tasks
   handler is still embedded in the daemon.
3. Move the Tasks process, database, filesystem handover and packaging only in
   PR 7, after the seams are proven independently releasable.

The former PR 4 became 4a/4b and the former PR 6 became 6a/6b/6c so every pull
request has a reviewable boundary and leaves `main` working and releasable.

### Binding invariants

- Operator OpenAPI and generated UI types do not change in stage 2. The
  module-to-core OpenAPI snapshot only grows. PR 6a adds a separate Tasks
  service-contract snapshot instead of changing either existing document.
- Existing HTTP paths, response shapes, error codes/texts, prompt bytes, agent
  tool routes, CLI forms, letter senders/kinds and idempotency keys stay
  unchanged unless a design decision explicitly names an exception.
- No call crosses the core/module boundary while holding a SQL transaction or
  the single writer. Read snapshots happen before transactions; projection
  writes happen after commit and are retried.
- The three boundary lists only shrink. A new exception needs a reason and
  review approval; `-grow-boundary` is not used.
- Every behavior change starts with a focused failing test and ends with
  affected package tests. `make check` is required at large integration points
  and before final handoff.
- Tests use isolated base/runtime directories and listeners. Never use the live
  `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`.
- No version bump, merge commits or attribution trailers. Rebase onto fresh
  `origin/main`; never merge `main` into a branch.

## 3. What has already landed

### 3.1 Stage 1: module platform and agent scripts

Merged as **#375 and #376**. Stage 1 established protocol-2 modules, manifests,
per-life module tokens, module API, gateway, hooks, events, core-module
packaging and the separate `scripts` module process/database. It also added the
legacy-table handover and the compaction guard needed for safe paging.

Key specifications:

- `docs/superpowers/specs/2026-12-07-core-and-modules-design.md`
- Current behavior: `docs/docs/architecture/modules.mdx`

### 3.2 Stage 2 merged pull requests

| PR | Status | Delivered boundary |
| --- | --- | --- |
| Tasks PR 1, **#377** | Merged | Embedded Tasks with real module socket; 58 operator commands, Tasks WebSocket and agent task routes through the manifest/gateway; boundary tests introduced |
| Tasks PR 2, **#378** | Merged | Tasks mail senders, legacy idempotency prefixes, owned kinds, module addresses, `mail.send_as`, `mail.read`, `mail.close`, queue delivery and durable close intents |
| Tasks PR 3, **#379** | Merged | AI lease labels, task budgets as core AI limits, usage reads through `ai.usage`, budget-exhausted events and startup barriers; no Tasks SQL on `ai_requests` |
| Tasks PR 4a, **#380** | Merged | `iteration.prepare`, `mail.tidy`, prompt slots, dry-run behavior and iteration-start selection through hooks; prompt goldens preserved |
| Tasks PR 4b, **#381** (`de2e3d77`) | Merged | `iteration.finished`, `agent.changed`, one ordered iteration cursor, `iterations/focus`, module `/tools/goal/set`; the loop imports no Tasks family |
| Tasks PR 5, **#382** (`86ea6bb0`) | Merged | Agent/group/iteration projections, `agent_fields`, revision-guarded Goal projection, Tasks-owned `task_agent_goals`, `agent.config_changed`, `agent.remove.check`, `customer.renamed`, startup adoption barrier and liveness recovery |

After PR 4b the boundary was 23/17/39. After PR 5 it is **21/17/19**.

### 3.3 PR 5 behavior that later work must preserve

- `task_agent_goals` is authoritative for current Goal key and last delivery
  time. Core agent columns are a revision-guarded projection repaired after
  Tasks commits.
- Goal configuration transitions write shipped-only `agent.config_changed`
  with `{field, enabled, goal_config_revision}`, never a task key. A deleted
  agent's 404 preload advances as a no-op; other config errors hold the cursor.
- Agent/group/iteration reads use narrow `agents.read` projections and the read
  pool. Workflow availability uses the local authoritative Goal row, not the
  potentially stale `AgentView`.
- Agent removal calls every `agent.remove.check` provider before teardown.
  `keep` skips it; purge-leftovers does not call it. Unavailable providers fail
  closed with 503.
- Customer adoption writes `customer.renamed` in the core transaction. The
  Tasks follower applies exact eight rewrites, retries the initial cursor load
  and gates notification/Goal sends until the first empty read.
- The one deliberate operator-visible addition in PR 5 is truthful
  `task_agent_goals` in `agent.rm`'s registry-derived deleted list; schemas and
  UI types did not change.

## 4. Current boundary and why PR 6a exists

The remaining 19 SQL crossings are:

| Owner | Tables | Count |
| --- | --- | ---: |
| `internal/metrics/{metrics,load}.go` | `tasks`, `task_key_aliases`, `task_events`, `task_status_visits`, `task_waiting_for`, `task_workflow_images` | 8 |
| `internal/assessment/assessment.go` | `tasks`, `task_key_aliases`, `task_events`, `task_workflow_images` | 4 |
| `internal/maintenance/maintenance.go` | `tasks`, `task_comments`, `task_events`, `task_idempotency`, `task_notification_outbox`, `task_relations`, `task_waiting_for` | 7 |

PR 6a removes metrics and assessments, leaving only the seven maintenance
entries for PR 6b. It also removes `internal/api -> internal/tasks` by replacing
concrete error mapping with a structural public-error interface, producing 16
core imports. Family imports must not grow beyond 21.

The temporary customer-discovery seam in `internal/tasks/customer.go` remains:
`resolveCustomerLogin` runs in `openStore`, before the embedded module starts,
so it cannot call a service route without a startup redesign. It is explicitly
deferred to PR 7.

## 5. PR 6a approved design

Design document:
`docs/superpowers/specs/2026-12-11-tasks-module-pr6a-service-routes-design.md`
Independent builder check returned **“nothing important left”**.

### 5.1 Generic typed service routes

`modproto.API` gains `service_routes`, each with `name`, `summary`,
`request_schema`, `result_schema` and merged `schemas`. Names use the same
at-least-two-part lower-case dotted rule as `mail.kinds`; duplicates are refused
per manifest, while different modules may expose the same name.

`modkit.ServiceOf[Req,Resp]` derives schemas through `internal/apischema`,
serves `POST /services/<name>` with the ordinary envelope and uses the existing
panic-safe error path. Service routes are not operator routes and need no new
permission. `modules.call:<name>` and module-to-module calls remain stage 3.

The gateway will expose:

```go
func (g *Gateway) CallService(ctx context.Context, module, name string, in, out any) error
```

Transport rules:

- trusted `X-Tariboy-Caller: core`, no principal/agent/iteration or credentials;
- 30 seconds for the complete response, no automatic retry;
- at most 16 MiB request, 64 MiB successful response, 64 KiB error body;
- typed non-2xx envelopes become `modproto.ServiceError` with original
  status/code/message/details;
- inactive/unknown module or route, down, dial and timeout become
  `503 module_unavailable`;
- malformed/oversized answers are protocol errors, never silent degradation.

`modproto.ServiceError` and `tasks.Error` implement
`PublicError() (status, code, message, details)`. `api.ErrorResponse` uses the
structural interface after `api.UserError`, removing its concrete Tasks import.

The new `internal/modules/tasks/testdata/services.openapi.json` is generated
with:

```bash
go test ./internal/modules/tasks -run TestServiceOpenAPISnapshot -update-service-openapi
```

### 5.2 Neutral `internal/taskproto`

`taskproto` contains DTOs, small provider interfaces and a generic-call adapter,
not SQL or business logic. It is added to the neutral import allowlists.
`registry.Ctx.TaskServices` is a `taskproto.Services` backed by
`Gateway.CallService`; its zero value answers 503. The old `Ctx.Tasks` remains
for later PR 6c consumers.

### 5.3 Three Tasks services

1. **`metrics.snapshot`** accepts single exact `key`, or report
   `since`/`until` plus distinct period `task_keys`. It returns canonical task
   records, old aliases, visits, projected status changes, customer-question
   counts and workflow versions from one read-only Tasks transaction. Current
   key wins over an alias; there is no `NormalizeKey` or actor visibility.
2. **`assessment.subject`** returns `found`, canonical task key, workflow
   digest/version and whether the subject agent is linked through current
   assignee or a `task_events` actor. Missing and unlinked are successful data
   outcomes from which core reconstructs the exact `invalid_assessment` errors.
3. **`task.titles`** accepts an agent and up to 500 original AI keys. Tasks
   calls the existing `GetTask` as that agent and returns only nonempty titles
   keyed by the original request key. Unknown, inaccessible, empty and failed
   lookups are omitted.

### 5.4 Metrics snapshot consistency

`metrics.task` reads Tasks snapshot B, returns the existing 404 only when it is
empty, then reads core C for fallback image versions, lifetime AI and latest
assessment quality. Existing calculations and response types stay in core.

`metrics.server` deliberately uses three snapshots:

1. **Core A:** fallback versions and period AI rows;
2. **Tasks B:** done-in-period tasks plus tasks named by current/old period AI
   keys, with all their metadata in one transaction;
3. **Core C:** lifetime AI and latest quality for B's current+old keys, reusing
   A's fallback map so period and lifetime image attribution do not come from
   different core snapshots.

Accepted consequences: task selection can be newer than period AI, lifetime can
include writes after A, and a task completed between A and B can enter done
aggregates without its period rows appearing in A. Within B, each task and its
visits/events are consistent. `usage_without_task` still counts only original
NULL/empty AI task ids, never tagged-but-unresolved rows.

### 5.5 Assessment validation window

Assessment Add keeps no-iteration/static validation first, then closes a core
read-only iteration snapshot, calls `assessment.subject` only when a task key is
present, and only then opens the insert transaction for record + exactly three
axes + violations. The insert remains fully atomic. Task validation is now an
immutable B snapshot rather than part of that transaction; a later task change
or deletion does not rewrite the assessment. Iteration-only Add never calls
Tasks.

### 5.6 Per-route degradation

| Consumer | Tasks unavailable | Other behavior |
| --- | --- | --- |
| `metrics.task` | `503 module_unavailable` | Unknown task remains exact `404 not_found`; typed/protocol errors never become 404 |
| `metrics.server` | Core-only report from A, zero task aggregates, unresolved tagged workflow `none` | Typed non-503, malformed and oversized answers propagate; `usage_without_task` is not inflated |
| Iteration-only assessment | Works without Tasks | Existing iteration errors unchanged |
| Task-bearing assessment | `503 module_unavailable`, zero inserted rows | Unknown/unlinked remain exact `400 invalid_assessment` |
| `agent.usage` titles | HTTP 200 with bare original keys | Successful batches keep titles; failed/unknown/inaccessible/empty keys stay bare; `untagged` unchanged |

## 6. Detailed PR 6a execution plan

Authoritative plan:
`docs/superpowers/plans/2026-12-11-tasks-module-pr6a-service-routes.md`

Every task uses RED → minimal implementation → GREEN → affected suites →
commit → independent spec/quality review. Implementers are sequential; reviews
are independent. Shared files are cumulative: later tasks must not remove
service routes, adapter methods or Config fields introduced earlier.

### Task 1 — schema-bearing `api.service_routes` in manifest and SDK

**Status: IMPLEMENTED, commit `1540dfc5`.**

Implemented exactly:

- `modproto.ServiceRoute` and `API.ServiceRoutes` with `omitempty`;
- `modkit.Service` and `ServiceOf[Req,Resp]`, independent request/result schema
  derivation, shared-component merging and conflict rejection;
- typed `POST /services/<name>` serving with a 16 MiB request limit and existing
  public error details;
- `Module.Services`, sorted manifest generation and per-manifest validation.

Eight files changed: `internal/modproto/{api.go,service_test.go}`,
`internal/modkit/{service.go,service_test.go,module.go,module_test.go}`, and
`internal/core/modulehost/{manifest_v2.go,manifest_v2_test.go}`.

TDD evidence:

- RED: `go test ./internal/modproto ./internal/modkit ./internal/core/modulehost -run
  'Service|Manifest' -count=1` failed because `ServiceRoute`, `Service`,
  `ServiceOf` and `Module.Services` did not exist.
- GREEN: the same command passed all three packages.
- Affected packages: `go test ./internal/modproto ./internal/modkit
  ./internal/core/modulehost ./internal/modules/scripts -count=1 -p 2` passed.
- `make backend-check` passed every step: fmt, vet, staticcheck, gocyclo,
  gocognit, Go tests (116s), tbox (14s), desktop Rust (8s), Tasks E2E (32s) and
  smoke contracts (17s).

Review verdict: **Spec compliant and Task quality Approved.** The independent
reviewer found no Critical, Important or Minor issues. Its session was
`ses_d9888d9f8ffe1NrBXEvk22j5dP`, and its package is
`/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/review-1f7f7e1e..1540dfc5.diff`.

### Task 2 — bounded gateway calls, typed errors and `TaskServices`

**Status: NEXT. Base must be `1540dfc5`.**

Create `internal/modproto/service.go`, `service_error_test.go`,
`internal/gateway/service.go`, `service_test.go`, and
`internal/taskproto/{services.go,services_test.go}`. Modify gateway
operator/backend, `api/errors.go` and its tests, `tasks/model.go`,
`registry/registry.go`, `daemon/phases.go`, both neutral allowlists and the
boundary ledger.

Implement `Gateway.CallService`, `ServiceError`, `IsModuleUnavailable`,
`tasks.Error.PublicError`, zero-value `taskproto.Services`, and wire
`Ctx.TaskServices = taskproto.Services{Call: pl.modules.gateway.CallService}`.

Tests must cover duplicate names on different modules, core identity and header
stripping, inactive/down/timeout as exact 503, typed remote 409 details,
invalid/oversized answers as protocol errors, no retry, and a real
`modkit.Serve` socket through `NewSocketBackend`. API error tests prove the old
status/default-400/code/message/details remain unchanged.

Verification ends with `go test ./internal/modules/tasks -run
'Family|CoreImports|SQLAcross' -update-boundary`, removing only
`internal/api -> internal/tasks`: **21/16/19**.

Commit: `gateway: call module services with typed bounded answers`.

### Task 3 — `metrics.snapshot` provider and service contract

Create neutral metrics DTOs, `internal/tasks/metrics_snapshot.go` and tests,
`internal/modules/tasks/{services.go,services_test.go,service_openapi_test.go}`
and the generated service snapshot. Add `Config.Metrics` and wire it to
`tk.service`.

Port only the Tasks-side queries from `internal/metrics/load.go` and the
single-task current/alias lookup. Use one `ReadOnly` transaction on
`Service.reader()` and leave AI/assessment SQL and metric algorithms in core.

Tests cover current/old keys, current-first preference, mixed-case miss, no
visibility, report selection by done window or current/old `TaskKeys`, visit
and event ordering, customer waits, workflow versions, empty `[]`, and a held
writer proving the read pool. A real socket test and the OpenAPI snapshot test
are required; existing OpenAPI/UI artifacts must not change.

Commit: `tasks: expose read-only metric snapshots`.

### Task 4 — `metrics.task` consumes the snapshot

Change the constructor to:

```go
func New(db *sql.DB, snapshots taskproto.MetricsSnapshots, now func() time.Time) *Reader
```

Add `snapshotData` to map DTOs into the existing internal `taskRec/data`, and
extract `loadCore` for AI/latest-quality while leaving the old report path
buildable until Task 5. Nil provider becomes zero `taskproto.Services{}`.

Port every existing single-task fixture to a local `tasks.Service` provider
without changing expected numbers. Add exact mixed-case miss, alias
canonicalization and all-key AI/quality, unknown 404, unavailable 503, typed 500
and malformed response handling, and B-before-C call order. Update both command
constructors to pass `c.TaskServices`.

Boundary after removing `internal/metrics/metrics.go : tasks` and
`: task_key_aliases`: **21/16/17**.

Commit: `metrics: read one task through its module snapshot`.

### Task 5 — `metrics.server` uses explicit A→B→C snapshots

Implement the exact A→B→C sequence from §5.4. Build sorted distinct non-empty
period keys for B, map B through `snapshotData`, and call `loadCore` at C with
A's fallback map. On 503 only, run the unchanged `d.report` with initialized
empty Tasks data and A's rows; all other failures propagate and skip C.

Preserve every current report expectation. New tests pin A/B/C order, sorted
keys, a task completed between A and B, C-only lifetime/quality, fallback-map
reuse, zero task aggregates on degradation, workflow `none`, and the exact
`usage_without_task` rule. Empty key sets must not produce invalid `IN ()`.

Boundary after deleting all six remaining `internal/metrics/load.go` entries:
**21/16/11**.

Add `BenchmarkTaskService` comparing local provider and real module socket over
the same fixture. Run five 2-second samples and record medians/environment for
the PR; timing is evidence, not a golden.

Commit: `metrics: compose server reports from explicit snapshots`.

### Task 6 — `assessment.subject` and the explicit validation window

Add the neutral request/response DTOs and
`tasks.Service.AssessmentSubject` over one read-only transaction. Add
`assessment.Service.SetSubjects(taskproto.AssessmentSubjects)` and pass the same
`cctx.TaskServices` in `startRuntime`. Register `Config.Assessment` and the
second service route, then regenerate the service snapshot.

Tests cover current/old/current-first keys, mixed-case miss, no visibility,
workflow snapshots, assignee and event-actor links, unlinked/not-found outcomes,
iteration-only no-call, exact unknown/unlinked messages, unavailable/typed
errors writing zero rows, provider-before-insert ordering, a changed/deleted
task after B preserving B, and complete rollback on any insert failure.

Boundary after removing all four assessment entries: **21/16/7**, leaving only
maintenance.

Commit: `assessment: validate task subjects through the module`.

### Task 7 — `task.titles` with per-batch Usage degradation

Add `tasks.Service.TaskTitles`, neutral DTOs and `Config.Titles`. Implement:

```go
func resolveUsageTitles(ctx context.Context, services taskproto.TaskTitles,
    agent string, rows []aiproxy.GroupRow) map[string]string
```

The helper sorts distinct nonempty keys, batches by 500, ignores a failed batch
without discarding successful titles, and merges maps. The Usage handler passes
`context.Background()` as before; each service call retains its own 30-second
limit. Remove `internal/tasks` only from `commands/usage.go`; other command
files keep it, so `internal/commands -> internal/tasks` remains in the ledger.

Use 501 keys to prove batches of 500 and 1, failure of only the second batch,
cross-queue invisibility, unknown/inaccessible/empty titles and no lookup for
iteration/model grouping or all-empty keys. Regenerate the service snapshot with
all three routes. Usage golden, operator OpenAPI and UI types stay unchanged.

Commit: `usage: resolve task titles through bounded module batches`.

### Task 8 — documentation, final proof and PR

Update `docs/docs/architecture/{modules,metrics,state-model,ai-proxy,index}.mdx`,
`docs/docs/modules/built-in/assessments.mdx`, `docs/docs/security-controls.mdx`,
`docs/docs/development.mdx`, and the Russian stage-2 spec with actual decisions,
benchmark results and review rulings. Update development to 21/16/7 and document
service snapshot regeneration. Do not claim a separate Tasks process/database.

Run:

```bash
go test ./internal/modproto ./internal/modkit ./internal/core/modulehost ./internal/gateway ./internal/api ./internal/taskproto ./internal/tasks ./internal/metrics ./internal/assessment ./internal/commands ./internal/modules/tasks ./internal/daemon -count=1 -p 2
go test -race ./internal/gateway ./internal/modkit ./internal/taskproto ./internal/metrics ./internal/assessment ./internal/modules/tasks -count=1
cd docs && npm run doctor && npm run build
make tariboy-tasks-e2e
make workflow-e2e
make e2e
make check
```

Run `make check` in the background and wait for `check ok`. Verify operator and
module-to-core OpenAPI, generated UI types, Usage golden and prompt/Goal goldens
are unchanged. Run `git diff --check`, inspect the full diff and perform a fresh
whole-branch review. Resolve every Critical/Important issue and rerun affected
checks plus `make check` after any final fix.

Only after that review should the branch be pushed over HTTPS and a PR opened.
Suggested title: **“Tasks module, part 6a: service routes, metrics and
assessments”**. The agent does not merge it.

## 7. Task 1 independent review outcome

The independent task review completed after the stop request and before this
handoff was finalized:

- **Spec compliance: ✅ compliant.** The wire fields and JSON tags, typed SDK,
  module-socket-only serving, 16 MiB limit, panic-safe envelope, manifest
  validation, unchanged public artifacts and RED/GREEN evidence were verified
  against the diff.
- **Task quality: Approved.** No Critical, Important or Minor findings.
- Strengths named by the reviewer: narrow reuse of schema/validation/envelope
  helpers, exact body-limit behavior including no handler invocation on
  oversized input, shared/conflicting component coverage, and no handler leak
  into manifests.
- The reviewer also checked `apischema.ResultSchemas`, the existing
  `safely`/`WriteError` behavior and the lower-case dotted `mailKindRE` rule as
  focused outside-diff risks.

Task 1 is therefore complete. No fix wave is needed. Task 2 is the only next
implementation task.

## 8. Later stages of the programme

### PR 6b — nightly maintenance and neutral Compose contracts

- Add multi-provider `maintenance.nightly` after a successful core backup.
- Tasks deletes its rows and task directories and returns existing deletion
  counts.
- Move queue/workflow DTOs and Compose parsing, naming and archive verification
  into neutral contract packages.
- Expected boundary: family imports shrink only, **12 core imports, SQL 0**.

### PR 6c — workflow images and thin embedded registration

- Move `workflow.*` and raw export/import routes into the manifest without
  changing operator contracts.
- Add `operations.write` with ownership, logs, results, events and lifecycle.
- Resolve Store workflow sources without importing `internal/stores`.
- Preserve long `wait: true` behavior without turning it into a 30-second
  gateway request.
- Move Tasks composition root and workers out of `internal/daemon`; remove
  `registry.TaskControl`, `Ctx.Tasks` and old core handlers.
- Expected boundary: **one core import (embedded registration), SQL 0**.

### PR 7 — process, module database and handover

- Add `cmd/tariboy-module-tasks` and a separate module DB with one writer and a
  read-only WAL pool.
- Hand over topologically ordered legacy tables with the compaction guard,
  stable ids, aliases, cursors, outbox keys and no id reuse.
- Pass task/workflow filesystem roots explicitly; distinguish handoff from stop
  and adopt running workflows from state/result files.
- Gate iterations/readiness on handover, queue addresses and AI limits.
  Register bundled modules before sweeping ownerless data and reserve shipped
  names with modules off.
- Replace the startup customer-discovery seam with a module-compatible design.
- Remove embedded Tasks, move the family under `internal/modules/tasks`, link
  `ttasks` via `agent_bins`, and declare `data.snapshot`.
- Update build, self-update, Desktop packaging, remote installation and release
  contracts. Run `make check`, `make full-check`, packaging gates and available
  disposable-host checks.
- Final boundary: **0 / 0 / 0**.

### Later roadmap stages

| Stage | Scope | Planning rule |
| --- | --- | --- |
| 3 | Assessments and metrics as a module; module-to-module calls via `modules.call:<name>` | New design and plan after stage 2 |
| 4 | Stores, registry, image-creator and image export/import | New design and plan |
| 5 | Compose and onboarding | New design and plan |
| 6 | Telegram on module API instead of the operator socket | New design and plan |
| 7 | Core under `internal/core`, including neutral contract package placement | New design and plan |

The module frontend is a separate parallel track and is not part of this
backend roadmap. Stage-2 UI remains in the common bundle and shows the existing
missing-module errors.

## 9. Deferred findings and explicit non-blockers

- Non-string `task_key` handling, event wakeup fan-out, drain latency and
  Goal-attribution races are independent follow-ups, not reasons to expand PR
  6a.
- Permanently rejected close intents currently retry forever; address delivery
  uses one cursor per module rather than per address. Both need an explicit PR
  7 design decision for the module database, not opportunistic changes in PR 6.
- Metrics' three snapshots and the assessment validation window are deliberate,
  documented consequences of removing shared transactions, not hidden bugs.
- A service response above 64 MiB fails honestly. Pagination is a future design
  if real installations need it; silent truncation is forbidden.

## 10. Exact resume procedure

1. Confirm the checkout:

   ```bash
   git status --short --branch
   git log --oneline -3
   ```

   Expected last product commit: `1540dfc5` on
   `tasks-module-service-routes`, based on `origin/main@86ea6bb0`. The HEAD may
   be a later docs-only handoff commit; no product commit after `1540dfc5`
   should exist before Task 2 resumes.

2. Read this handoff, the PR 6a design and the detailed plan. Read §7 and the
   SDD ledger for Task 1's final independent review. Do not redispatch Task 1.

3. Preserve the cumulative constraints: Task 2 uses Task 1's typed socket
   service; Tasks 3/6/7 add routes to the same manifest and snapshot;
   `taskproto.Services` and daemon Config grow without removing earlier work.

4. Resume Task 2 with base `1540dfc5`. Its brief already exists at
   `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/.superpowers/sdd/2026-12-11-tasks-module-pr6a-service-routes/task-2-brief.md`.
   It can be regenerated with the SDD `task-brief` script if necessary.

5. Continue one implementer and one independent reviewer per task, with fresh
   RED/GREEN evidence and a review package using the actual base before each
   dispatch. Do not run implementation agents in parallel.

6. After Task 8, perform whole-branch review and final verification, then push
   over `https://github.com/alekzonder/tariboy.git` and open the PR. Do not merge
   it yourself.

## 11. Canonical references

All of these are absolute paths on the current host:

- Programme roadmap: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-continuation.md`
- Stage-1 design: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-07-core-and-modules-design.md`
- Stage-2 design: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-08-tasks-module-design.md`
- PR 5 implementation plan: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-pr5-agents.md`
- PR 6a design: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/specs/2026-12-11-tasks-module-pr6a-service-routes-design.md`
- PR 6a detailed plan: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/superpowers/plans/2026-12-11-tasks-module-pr6a-service-routes.md`
- Boundary ledger: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/internal/modules/tasks/testdata/boundary.json`
- Contributor guide: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/docs/development.mdx`
- Current module contract: `/home/agent/.local/share/opencode/worktree/2c1c72/tasks-module-agents/docs/docs/architecture/modules.mdx`
