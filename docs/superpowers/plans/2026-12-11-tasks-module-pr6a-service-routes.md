# Tasks Module PR 6a: Service Routes, Metrics, Assessments and Usage Titles — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the remaining metrics and assessment SQL reads of Tasks tables, and direct Usage title calls, with typed core-to-module service routes while preserving every operator response and removing 12 of the 19 remaining SQL crossings.

**Architecture:** A module declares schema-bearing `api.service_routes`, served by `modkit` at `POST /services/<name>` and called by the gateway with a trusted `core` identity. Tasks exposes three narrow read-only snapshots; neutral DTOs live in `internal/taskproto`. Existing core code keeps all metric calculations and assessment insertion, combining explicit core and Tasks snapshots rather than pretending a cross-domain transaction still exists.

**Tech Stack:** Go 1.26, SQLite/WAL with one writer and a read pool, `internal/modproto`, `internal/modkit`, `internal/gateway`, `internal/core/modulehost`, `internal/taskproto`, `internal/tasks`, `internal/metrics`, `internal/assessment`, `internal/commands`, `internal/daemon`.

**Spec:** `docs/superpowers/specs/2026-12-11-tasks-module-pr6a-service-routes-design.md`. The programme roadmap is `docs/superpowers/plans/2026-12-11-tasks-module-continuation.md`. Read both; this plan implements their chosen approach A and does not reopen it.

## Global Constraints

- Base: branch `tasks-module-service-routes` from `origin/main` at `86ea6bb0`. Keep history linear; no merge commits, version bump or attribution trailers.
- `internal/commands/testdata/openapi.json`, `ui/src/lib/api-types.generated.ts`, `docs/docs/reference/commands.md`, `internal/moduleapi/testdata/openapi.json`, prompt/Goal goldens, letter senders/kinds and idempotency keys remain byte-identical. No `ui/` or `desktop/` production change.
- Only the new `internal/modules/tasks/testdata/services.openapi.json` describes service routes. Generate it with `go test ./internal/modules/tasks -run TestServiceOpenAPISnapshot -update-service-openapi`; never edit it by hand.
- Service transport is generic and contains no Tasks domain names. `api.service_routes` is allowed for any module. Do not add `modules.call:<name>`, module-to-module calls or a permission.
- Service calls use `X-Tariboy-Caller: core`, no principal/agent/iteration identity, a 30-second whole-response deadline, no automatic retry, at most 16 MiB request and 64 MiB successful response. Invalid/oversized answers are protocol errors, not degradation.
- No service call occurs while a SQL transaction or the single writer is held. Tasks snapshots use `Service.reader()` and one read-only transaction. No SQL or table identifier crosses a route.
- Metrics and assessment subject lookups use exact trimmed keys with current-key-first alias fallback, not `NormalizeKey`, `GetTask` or actor visibility. Usage titles alone use `GetTask` as the agent and index titles by the original AI key.
- Unavailable means inactive/unknown module or route, down, dial failure or timeout: `503 module_unavailable`. A typed non-503 answer or malformed/oversized response is never converted to empty data, `not_found` or core-only metrics.
- Boundary lists only shrink (`-update-boundary`, never `-grow-boundary`). Required checkpoints: 21/16/19 after Task 2, 21/16/17 after Task 4, 21/16/11 after Task 5 and **21/16/7 after Task 6**. Family imports must not grow.
- TDD: write a focused failing test before production code for every behavior change. Use `t.Parallel()` unless a comment explains otherwise, `testutil.WaitFor` instead of sleeps, `testutil.ShortDir` for sockets and isolated base/runtime/listeners for daemons. Never touch the live daemon.
- Product docs are English; design/spec decisions are Russian. Run `git diff --check`, inspect the full diff and resolve every Critical/Important review finding before completion.

## Review Focus

1. **A down module is not a broken module.** Tasks 2, 4, 5 and 6 test 503 degradation separately from typed 500 and malformed/oversized responses: only the former follows the route's documented fallback.
2. **A key can be current, old, mixed-case or hidden.** Tasks 3, 4 and 6 pin exact current-key-first alias behavior without visibility; Task 7 pins original-key titles and agent visibility.
3. **A network call under a transaction deadlocks the shared writer.** Tasks 2, 5 and 6 record call order and use a blocked transaction/fake provider to prove every service call happens before or after, never inside, a transaction.
4. **Split snapshots can create new but bounded report states.** Task 5 pins A→B→C order, fallback-map reuse, a task completed between A and B, and the rule that unresolved tagged AI never enters `usage_without_task`.
5. **Usage degradation is per lookup, not all-or-nothing.** Task 7 uses 501 keys and a failed second batch: sorted 500-key batches preserve titles from successful batches and bare keys only for failed/unknown/inaccessible/empty lookups.

## File Structure

| Area | Files and responsibility |
| --- | --- |
| Generic declarations | `internal/modproto/{api,service}.go`: service manifest DTOs and typed public errors. |
| Module SDK | `internal/modkit/{module,service}.go`: typed service adapter, serving and manifest parity. |
| Core transport | `internal/gateway/{operator,backend,service}.go`: active-route lookup, trusted core identity, bounded typed calls. |
| Neutral contracts | `internal/taskproto/{services,metrics,assessment,titles}.go`: DTOs, narrow provider interfaces and generic-call adapter; no SQL. |
| Tasks providers | `internal/tasks/{metrics_snapshot,assessment_subject,task_titles}.go`: read-only SQL snapshots and visibility-preserving titles. |
| Tasks module | `internal/modules/tasks/{module,services,service_openapi_test}.go`: route registration and new service-contract snapshot. |
| Core consumers | `internal/metrics/*`, `internal/assessment/assessment.go`, `internal/commands/{metrics,usage}.go`: existing algorithms and response types over neutral providers. |
| Public errors and wiring | `internal/api/errors.go`, `internal/tasks/model.go`, `internal/registry/registry.go`, `internal/daemon/{phases,tasks_module}.go`: structural error mapping and `TaskServices`. |
| Boundary and docs | `internal/modules/tasks/testdata/boundary.json`, English architecture/security/development docs and the Russian stage-2 spec. |

---

### Task 1: Schema-bearing `api.service_routes` in the manifest and SDK

**Files:**
- Create: `internal/modkit/service.go`, `internal/modkit/service_test.go`, `internal/modproto/service_test.go`
- Modify: `internal/modproto/api.go`, `internal/modkit/module.go`, `internal/core/modulehost/manifest_v2.go`
- Test: `internal/core/modulehost/manifest_v2_test.go`, `internal/modkit/module_test.go`

**Interfaces:**
- Produces:

```go
type ServiceRoute struct {
    Name          string                    `json:"name"`
    Summary       string                    `json:"summary"`
    RequestSchema map[string]any            `json:"request_schema"`
    ResultSchema  map[string]any            `json:"result_schema"`
    Schemas       map[string]map[string]any `json:"schemas,omitempty"`
}
// modproto.API.ServiceRoutes []ServiceRoute `json:"service_routes,omitempty"`

type Service struct {
    modproto.ServiceRoute
    Handler HookFunc // внутри пакета modkit
}
func ServiceOf[Req, Resp any](name, summary string,
    handler func(context.Context, Req) (Resp, error)) Service
```

`ServiceOf` derives request and result components through `apischema.ResultSchemas`, rejects conflicting component names, and serves the typed handler through the existing panic-safe `modkit.Error` envelope. `Module.Services []Service` feeds `FullManifest` sorted by name and `Handler` at `POST /services/<name>`. Empty service lists stay omitted.

- [x] **Step 1: Write failing manifest and SDK tests.** Cover a typed round trip; both schema `$ref`s and merged components; bad JSON as `400 bad_request`; handler status/code/message/details; panic as `500 internal`; sorted manifest parity; omitted empty list; external-module acceptance; protocol-1 rejection; duplicate names; invalid one-part/uppercase names; missing summary; and missing request/result `$ref`.
- [x] **Step 2: Verify RED.** Run `go test ./internal/modproto ./internal/modkit ./internal/core/modulehost -run 'Service|Manifest' -count=1`; expect unknown types/fields and missing validation.
- [x] **Step 3: Implement declarations, validation and typed serving.** Reuse the `mail.kinds` name regexp. Add service routes to `hasV2Sections` and `validateV2API`; validate only per-manifest duplicates here. Use a 16 MiB service request limit and the existing `safely`/`WriteError` path.
- [x] **Step 4: Verify GREEN.** Re-run the same packages, then `go test ./internal/modproto ./internal/modkit ./internal/core/modulehost ./internal/modules/scripts -count=1 -p 2`; existing script manifests and goldens must remain unchanged.
- [x] **Step 5: Commit.**

```bash
git commit -F <<'EOF'
modkit: declare typed module service routes

Serve schema-bearing services on the module socket without adding them to the operator gateway or requiring a new permission.
EOF
```

### Task 2: Bounded gateway calls, typed public errors and `TaskServices`

**Files:**
- Create: `internal/modproto/service.go`, `internal/modproto/service_error_test.go`, `internal/gateway/service.go`, `internal/gateway/service_test.go`, `internal/taskproto/services.go`, `internal/taskproto/services_test.go`
- Modify: `internal/gateway/{operator,backend}.go`, `internal/api/errors.go`, `internal/api/errors_test.go`, `internal/tasks/model.go`, `internal/registry/registry.go`, `internal/daemon/phases.go`, `internal/modkit/importguard_test.go`, `internal/modules/tasks/boundary_test.go`, `internal/modules/tasks/testdata/boundary.json`

**Interfaces:**
- Produces:

```go
type ServiceError struct {
    Status int
    Code   string
    Msg    string
    Data   map[string]any
}
func (e *ServiceError) Error() string
func (e *ServiceError) PublicError() (int, string, string, map[string]any)
func IsModuleUnavailable(error) bool // *ServiceError, 503 + module_unavailable only

func (g *Gateway) CallService(ctx context.Context, module, name string, in, out any) error

type ServiceCallFunc func(context.Context, string, string, any, any) error
type Services struct { Module string; Call ServiceCallFunc }
// (*tasks.Error).PublicError has the same signature as ServiceError's.
// registry.Ctx.TaskServices taskproto.Services
```

`Services.call` defaults an empty module to `tasks`; nil `Call` returns the same 503 as an absent provider. Later tasks add its domain methods. In `startRuntime`, build `TaskServices` with `Call: pl.modules.gateway.CallService`.

- [x] **Step 1: Write failing transport and error-mapping tests.** Include same service name on two modules; caller `core` and no principal/agent/iteration/credentials; inactive route/module, down and timeout as exact 503; typed remote 409 with details; invalid success/error envelopes and small-limit oversized answers as non-degrading protocol errors; no automatic retry; and a real `modkit.Serve` socket call through `NewSocketBackend`, not only `NewHandlerBackend`.
- [x] **Step 2: Verify RED.** Run `go test ./internal/gateway ./internal/modproto ./internal/taskproto -run 'Service' -count=1`; expect missing method/types.
- [x] **Step 3: Implement the gateway call.** Look up the active route without holding the activation lock during I/O. Send `POST /services/<name>` through `Backend`, with `ServiceTimeout` default 30s, 16 MiB request, 64 MiB response and 64 KiB error body. Decode typed errors into `ServiceError`; return protocol errors for invalid or oversized answers. Add `setCoreIdentity` using the existing credential-stripping helper.
- [x] **Step 4: Remove the concrete Tasks error import.** Add `PublicError` to `ServiceError` and `tasks.Error`; make `api.ErrorResponse` use the structural interface after `api.UserError`. Tests prove status/default-400, code, message and details remain identical. Add `taskproto` to both neutral allowlists and its zero-value 503 behavior. Wire `Ctx.TaskServices`.
- [x] **Step 5: Verify and shrink core imports.** Run `go test ./internal/gateway ./internal/modproto ./internal/modkit ./internal/api ./internal/tasks ./internal/taskproto ./internal/registry ./internal/daemon -count=1 -p 2`, including the real socket test with `-race`. Then `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`; only `internal/api -> internal/tasks` disappears, yielding 21/16/19.
- [x] **Step 6: Commit.**

```bash
git commit -F <<'EOF'
gateway: call module services with typed bounded answers

Add trusted core-to-module transport and structural public errors so the Tasks error import leaves the core API package.
EOF
```

### Task 3: `metrics.snapshot` provider and service contract snapshot

**Files:**
- Create: `internal/taskproto/metrics.go`, `internal/tasks/metrics_snapshot.go`, `internal/tasks/metrics_snapshot_test.go`, `internal/modules/tasks/services.go`, `internal/modules/tasks/services_test.go`, `internal/modules/tasks/service_openapi_test.go`, `internal/modules/tasks/testdata/services.openapi.json`

- Modify: `internal/taskproto/services.go`, `internal/modules/tasks/module.go`, `internal/daemon/tasks_module.go`

**Interfaces:**
- Produces:

```go
type MetricsSnapshots interface {
    MetricsSnapshot(context.Context, MetricsSnapshotRequest) (MetricsSnapshotResponse, error)
}
type MetricsSnapshotRequest struct {
    Key string `json:"key,omitempty"`
    Since string `json:"since,omitempty"`
    Until string `json:"until,omitempty"`
    TaskKeys []string `json:"task_keys,omitempty"`
}
type MetricsSnapshotResponse struct {
    Tasks []MetricsTaskSnapshot `json:"tasks"`
    Workflows []MetricsWorkflowVersion `json:"workflows"`
}
// tasksmodule.Config.Metrics MetricsSnapshots
func (s Services) MetricsSnapshot(context.Context, MetricsSnapshotRequest) (MetricsSnapshotResponse, error)
```

`MetricsTaskSnapshot` contains `ID int64`, canonical `Key`, `Title`, `Status`, `Customer`, `WorkflowDigest`, `StartedAt`, `CompletedAt`, `Aliases []string`, `Visits []MetricsVisit`, `Changes []MetricsStatusChange`, `CustomerQuestions int64`. Visits carry status/outcome/digest/entered/left/rejected; changes carry status/time; workflows carry name/version/digest. All times remain stored strings; all lists initialize as `[]`.

- [x] **Step 1: Write failing provider parity tests.** Use a real task store with current and old keys, a mixed-case spelling that `GetTask` would normalize, hidden tasks, two tasks sharing an old key lookup history, visits, created/imported/status events, customer waits and workflow images. Assert exact-key/current-first behavior, canonical key and aliases, selection by done window or current/old `TaskKeys`, event projection/order, wait count and empty `[]`. Hold the writer to prove reads use `Service.reader()` and a read-only transaction.
- [x] **Step 2: Verify RED.** Run `go test ./internal/tasks ./internal/taskproto -run 'MetricsSnapshot' -count=1`; expect missing method/DTOs.
- [x] **Step 3: Implement the read-only provider.** `tasks.Service.MetricsSnapshot` opens one `ReadOnly` transaction on `s.reader()`. Port only the Tasks-side queries from `internal/metrics/load.go` and the single-task current/alias lookup; do not move AI/assessment SQL or the metrics algorithms into Tasks.
- [x] **Step 4: Expose the route and contract.** Add `Config.Metrics`, register `metrics.snapshot` when non-nil and wire it to `tk.service`. Add a socket-level service test and `TestServiceOpenAPISnapshot`; generate the new snapshot and verify it contains this route only, with no changes to either existing OpenAPI file.
- [x] **Step 5: Verify GREEN.** Run `go test ./internal/tasks ./internal/taskproto ./internal/modules/tasks ./internal/daemon -count=1 -p 2`; run the socket service test with `-race`; inspect `git diff -- internal/commands/testdata/openapi.json internal/moduleapi/testdata/openapi.json ui/src/lib/api-types.generated.ts` and require it empty.
- [x] **Step 6: Commit.**

```bash
git commit -F <<'EOF'
tasks: expose read-only metric snapshots

Serve exact-key task, alias, visit, event, wait and workflow data through a typed service contract and the module socket.
EOF
```

### Task 4: `metrics.task` consumes the snapshot

**Files:**
- Create: `internal/metrics/snapshot.go`, `internal/metrics/snapshot_test.go`
- Modify: `internal/taskproto/services.go`, `internal/metrics/{metrics,load}.go`, `internal/metrics/metrics_test.go`, `internal/commands/metrics.go`, `internal/modules/tasks/testdata/boundary.json`

**Interfaces:**
- Consumes: Task 2 `TaskServices`, Task 3 `MetricsSnapshots` and snapshot DTOs.
- Produces:

```go
func New(db *sql.DB, snapshots taskproto.MetricsSnapshots, now func() time.Time) *Reader
func snapshotData(taskproto.MetricsSnapshotResponse) *data
func loadCore(ctx context.Context, tx *sql.Tx, d *data, fallback map[string]string) error
```

`New` substitutes zero `taskproto.Services{}` for a nil provider, so nil has the documented 503 behavior. `snapshotData` maps current and old keys to the same internal `taskRec`/`data` shapes. `loadCore` is the extracted AI/latest-quality part of the old `load`; the old report path keeps calling it until Task 5.

- [x] **Step 1: Write failing consumer tests.** Port every existing `metrics.Task` fixture to a local `tasks.Service` provider without changing one expected number. Add old-key canonical output and all-key AI/quality; exact mixed-case miss; unknown task's exact 404; module unavailable as 503; typed 500 and malformed response as non-404 failures; and a call-order assertion that the snapshot finishes before the core read transaction starts.
- [x] **Step 2: Verify RED.** Run `go test ./internal/metrics ./internal/commands -run 'TaskMetrics|MetricsTask|MetricsCommands' -count=1`; expect the old signature/direct Tasks SQL or missing degradation behavior.
- [x] **Step 3: Switch `Reader.Task`.** Fetch B through `MetricsSnapshot{Key}`; map it; return 404 only for an empty found list. Then open core C for fallback versions and `loadCore` over current+old keys. Keep `taskMetrics`, sorting, rounding and null/custom JSON behavior untouched. Pass `c.TaskServices` from both command constructors.
- [x] **Step 4: Verify and shrink.** Run `go test ./internal/metrics ./internal/commands ./internal/tasks ./internal/modules/tasks -count=1 -p 2`, then `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`; only `internal/metrics/metrics.go : tasks` and `: task_key_aliases` disappear, yielding 21/16/17.
- [x] **Step 5: Commit.**

```bash
git commit -F <<'EOF'
metrics: read one task through its module snapshot

Keep existing calculations and errors while moving task and alias SQL behind the service boundary with explicit unavailability handling.
EOF
```

### Task 5: `metrics.server` uses explicit A→B→C snapshots

**Files:**
- Create: `internal/metrics/service_bench_test.go`
- Modify: `internal/metrics/{metrics,load,snapshot}.go`, `internal/metrics/{metrics_test,no_task_test,latest_test}.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/commands/metrics_test.go`

**Interfaces:**
- Consumes: Task 4 `New`, `snapshotData`, `loadCore` and `MetricsSnapshotRequest`.
- Produces: no new public API. `Reader.Report` performs:
  1. core A: `loadFallbackVersions` + period `loadIterations`;
  2. Tasks B: `MetricsSnapshot{Since,Until,TaskKeys}` with sorted distinct non-empty period keys;
  3. core C: `loadCore` for B's current+old keys, reusing A's fallback map.

- [x] **Step 1: Write failing report-order and degradation tests.** Keep all current expected reports byte-for-byte semantic equivalents. Prove sorted `TaskKeys` includes current/old selection inputs, A completes before B and B before C, and C reuses A's fallback versions. Include a task completed between A and B, an assessment/lifetime request visible only at C, and a retained iteration whose image version must not change between A and C.
- [x] **Step 2: Write failing core-only tests.** On 503, return period rows from A with zero task aggregates and workflow `none` for unresolved tagged rows; assert tagged-but-unresolved usage never increases `usage_without_task`, while original NULL/empty task ids still do. Typed 500, malformed and oversized responses propagate and skip C.
- [x] **Step 3: Verify RED.** Run `go test ./internal/metrics -run 'Report|NoTask|Snapshot|Latest|CoreOnly' -count=1`; expect the old single transaction/direct SQL.
- [x] **Step 4: Implement the three snapshots and delete Tasks SQL from core metrics.** Build `data` from B, attach C with `loadCore`, then call the unchanged `d.report`. On 503 only, call `d.report` with initialized empty data and A's rows. Guard empty key sets without issuing invalid `IN ()`. Do not alter `usageAcc`, filters, slice placement or statistics.
- [x] **Step 5: Verify and shrink.** Run `go test ./internal/metrics ./internal/commands ./internal/tasks ./internal/modules/tasks -count=1 -p 2`, then `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`; all six remaining `internal/metrics/load.go` entries disappear, leaving the four assessment entries plus seven maintenance entries: 21/16/11.
- [x] **Step 6: Measure the service path.** Add `BenchmarkTaskService` comparing one-task computation with a local provider against the real module socket, reusing the same fixture and avoiding the live daemon. Run `go test ./internal/metrics -run '^$' -bench BenchmarkTaskService -benchtime=2s -count=5`; record medians and environment for the PR, without treating timing as a golden.
- [x] **Step 7: Commit.**

```bash
git commit -F <<'EOF'
metrics: compose server reports from explicit snapshots

Read period AI, Tasks metadata and lifetime quality in documented order while preserving report numbers, no-task accounting and core-only degradation.
EOF
```

### Task 6: `assessment.subject` and the explicit validation window

**Files:**
- Create: `internal/taskproto/assessment.go`, `internal/tasks/assessment_subject.go`, `internal/tasks/assessment_subject_test.go`
- Modify: `internal/taskproto/services.go`, `internal/modules/tasks/{module,services,service_openapi_test}.go`, `internal/modules/tasks/testdata/services.openapi.json`, `internal/daemon/{tasks_module,phases}.go`, `internal/assessment/assessment.go`, `internal/assessment/assessment_test.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/agentapi/assessment_test.go`, `internal/loop/tools_facade_assessment_test.go`, `internal/commands/assessments_test.go`

**Interfaces:**
- Produces:

```go
type AssessmentSubjects interface {
    AssessmentSubject(context.Context, AssessmentSubjectRequest) (AssessmentSubjectResponse, error)
}
type AssessmentSubjectRequest struct { TaskKey string `json:"task_key"`; Agent string `json:"agent,omitempty"` }
type AssessmentSubjectResponse struct {
    Found bool `json:"found"`
    TaskKey string `json:"task_key"`
    WorkflowDigest string `json:"workflow_digest"`
    WorkflowVersion string `json:"workflow_version"`
    Linked bool `json:"linked"`
}
func (s *Service) SetSubjects(taskproto.AssessmentSubjects)
// tasksmodule.Config.Assessment AssessmentSubjects
```

`tasks.Service.AssessmentSubject` uses one read-only transaction and current-key-first exact lookup. `Agent` is the subject iteration agent without the `agent:` prefix. `SetSubjects` is called in `startRuntime` with the same `cctx.TaskServices`; nil is equivalent to unavailable only when a task key is present.

- [x] **Step 1: Write failing subject tests.** Cover current and old keys, current preferred over alias, mixed-case miss, no visibility, workflow snapshot, assignee link, event-actor link after reassignment, unlinked false and not-found false. Verify the writer is not held.
- [x] **Step 2: Write failing Add ordering/atomicity tests.** Preserve all existing valid/invalid cases and exact messages with a local provider. Add: iteration-only makes no provider call; unknown/unlinked are rebuilt as exact `invalid_assessment`; unavailable and typed errors write zero rows; provider returns before insert begins; a task changed/deleted after the response leaves the immutable B snapshot; and any insert failure still rolls back record+axes+violations.
- [x] **Step 3: Verify RED.** Run `go test ./internal/tasks ./internal/assessment ./internal/agentapi ./internal/loop -run 'AssessmentSubject|Assessment' -count=1`; expect missing provider or the old in-transaction Tasks SQL.
- [x] **Step 4: Implement provider, route and split Add.** Keep no-iteration/static validation first; close the core read-only iteration snapshot before calling the subject service; map found/linked to the existing errors; only then open the insert transaction. Preserve the existing sequence/id calculation and response. Register `assessment.subject`, wire `Config.Assessment`, and regenerate the service snapshot, which now has two routes.
- [x] **Step 5: Verify and reach the target boundary.** Run `go test ./internal/tasks ./internal/assessment ./internal/agentapi ./internal/loop ./internal/commands ./internal/modules/tasks ./internal/daemon -count=1 -p 2`, including an agent-socket add test. Then `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`; all four assessment entries disappear and exactly seven maintenance entries remain: **21/16/7**.
- [x] **Step 6: Commit.**

```bash
git commit -F <<'EOF'
assessment: validate task subjects through the module

Preserve immutable snapshots and atomic assessment inserts while documenting the bounded window between task validation and insertion.
EOF
```

### Task 7: `task.titles` with per-batch Usage degradation

**Files:**
- Create: `internal/taskproto/titles.go`, `internal/tasks/task_titles.go`, `internal/tasks/task_titles_test.go`, `internal/commands/usage_titles.go`, `internal/commands/usage_titles_test.go`
- Modify: `internal/taskproto/services.go`, `internal/modules/tasks/{module,services,service_openapi_test}.go`, `internal/modules/tasks/testdata/services.openapi.json`, `internal/daemon/tasks_module.go`, `internal/commands/usage.go`, `internal/commands/agent_usage_test.go`

**Interfaces:**
- Produces:

```go
type TaskTitles interface {
    TaskTitles(context.Context, TaskTitlesRequest) (TaskTitlesResponse, error)
}
type TaskTitlesRequest struct { Agent string `json:"agent"`; Keys []string `json:"keys"` }
type TaskTitlesResponse struct { Titles map[string]string `json:"titles"` }
func resolveUsageTitles(ctx context.Context, services taskproto.TaskTitles,
    agent string, rows []aiproxy.GroupRow) map[string]string
// tasksmodule.Config.Titles TaskTitles
```

`tasks.Service.TaskTitles` calls the existing `GetTask(tasks.AgentActor(request.Agent), key)` per key and records only nonempty titles by original key. `resolveUsageTitles` sorts distinct nonempty keys, chunks by 500, ignores each failed batch and merges successful maps. The handler passes `context.Background()` as before; each service call still has its own 30s bound.

- [x] **Step 1: Write failing provider and batching tests.** Pin task and epic titles, cross-queue root hidden from the agent, unknown/inaccessible/per-key failure and empty title. Use 501 keys to assert two sorted batches (500 then 1); fail the second and prove only its key stays bare while the first 500 retain titles. Assert no call for `group_by=iteration|model` or all-empty keys, and untagged remains `untagged`.
- [x] **Step 2: Verify RED.** Run `go test ./internal/tasks ./internal/commands -run 'TaskTitles|UsageTitles|AgentUsage' -count=1`; expect the old direct `GetTask` path or missing helper.
- [x] **Step 3: Implement provider, route and core switch.** Remove `internal/tasks` from `commands/usage.go` only; other command files keep their existing imports. Use `c.TaskServices` and leave `c.Tasks` for later PR 6c consumers. Register `task.titles`, wire `Config.Titles` and regenerate the service snapshot with all three routes.
- [x] **Step 4: Verify contract parity.** Run `go test ./internal/tasks ./internal/commands ./internal/modules/tasks ./internal/daemon -count=1 -p 2`; require `internal/commands/testdata/usage_responses.golden.json`, operator OpenAPI and generated UI types unchanged. Confirm `internal/commands -> internal/tasks` remains in the boundary because other production files still need it.
- [x] **Step 5: Commit.**

```bash
git commit -F <<'EOF'
usage: resolve task titles through bounded module batches

Preserve agent visibility, original AI keys and independent fallback to bare ids while removing direct per-key calls from the Usage handler.
EOF
```

### Task 8: Documentation, final boundary proof and verification

**Files:**
- Create: no planned production files; add focused tests only if a preceding review exposes a gap.
- Modify: `docs/docs/architecture/{modules,metrics,state-model,ai-proxy,index}.mdx`, `docs/docs/modules/built-in/assessments.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx`, `docs/superpowers/specs/2026-12-08-tasks-module-design.md`
- Modify only to fix stale behavior: owning production/test files from Tasks 1–7; do not expand scope.

- [x] **Step 1: Mechanical contract and boundary proof.** Run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1` and require 21/16/7. Inspect all three service declarations and the generated service snapshot. `rg -n '\b(tasks|task_events|task_key_aliases|task_status_visits|task_waiting_for|task_workflow_images)\b' internal/metrics internal/assessment --glob '*.go' --glob '!**/*_test.go'` returns only prose/no relevant SQL; the seven maintenance entries remain untouched.
- [x] **Step 2: Update current English documentation.** Describe generic service declarations/activation/identity/timeouts/limits/errors and the three Tasks routes; the A→B→C metrics snapshots and core-only behavior; the assessment validation window with atomic record+axes+violations; Usage actor visibility and per-batch fallback; and why customer discovery stays until PR 7. Update development to 21/16/7 and document the service snapshot regeneration command. Do not claim a separate Tasks process or database exists.
- [x] **Step 3: Record Russian design decisions.** Append PR 6a decisions to the stage-2 spec: typed generic routes and separate snapshot, `taskproto`, exact keys, A→B→C consistency, response limits, 16-import structural error mapping, per-route degradation, assessment window, 500-key title batches, benchmark results and the final 21/16/7 boundary. Include actual implementation review rulings rather than inventing new scope.
- [x] **Step 4: Run focused and race verification.** Run:

```bash
go test ./internal/modproto ./internal/modkit ./internal/core/modulehost ./internal/gateway ./internal/api ./internal/taskproto ./internal/tasks ./internal/metrics ./internal/assessment ./internal/commands ./internal/modules/tasks ./internal/daemon -count=1 -p 2
go test -race ./internal/gateway ./internal/modkit ./internal/taskproto ./internal/metrics ./internal/assessment ./internal/modules/tasks -count=1
cd docs && npm run doctor && npm run build
```

All must pass; no test daemon may share live state or a listener.

- [x] **Step 5: Run integration and full checks.** Run `make tariboy-tasks-e2e`, `make workflow-e2e` and `make e2e` sequentially, then `make check` in the background and wait for `check ok`. Verify operator OpenAPI, module-to-core OpenAPI, generated UI types, Usage golden and prompt/Goal goldens have no diff. Run `git diff --check` and inspect the complete diff for scope, generated files, version files and attribution trailers.
- [x] **Step 6: Independent whole-branch review.** Request a fresh review of every task and the final tree, focused on lock order, service error classification, alias/visibility semantics, snapshot anomalies, response bounds and unchanged public contracts. Resolve all Critical/Important findings and rerun affected checks plus `make check` after any final fix.
- [x] **Step 7: Commit.**

```bash
git commit -F <<'EOF'
tasks, docs: close the metrics and assessment service boundary

Document typed service routes, split snapshot semantics and degradation, and finish with the 21/16/7 boundary and unchanged operator contracts.
EOF
```
