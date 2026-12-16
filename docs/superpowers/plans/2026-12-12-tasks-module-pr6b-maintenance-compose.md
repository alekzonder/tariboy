# Tasks Module PR 6b: Nightly Maintenance and Compose Contracts — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give Tasks ownership of retention cleanup, remove all seven remaining SQL crossings and let Compose parse, plan and verify local inputs without linking the Tasks implementation or contacting a module.

**Architecture:** Core schedules maintenance, takes backups, computes cutoffs and records results. A multi-provider `maintenance.nightly` hook runs outside core transactions. Embedded Tasks uses its existing writer and filesystem root. Compose consumes shared queue types, a workflow parser and a read-only archive verifier. Each algorithm has one implementation shared with its current callers.

**Tech Stack:** Go 1.26, SQLite/WAL, protocol 2 module hooks over Unix sockets, yaml.v3, portablearchive, safefs, Go tests and Make.

**Spec:** [PR 6b design](../specs/2026-12-12-tasks-module-pr6b-maintenance-compose-design.md) and [Stage 2 design](../specs/2026-12-08-tasks-module-design.md), sections on PR 6, hook access and boundary measurement, decision 94. See the [programme roadmap](2026-12-11-tasks-module-continuation.md) and [merged PR #383](https://github.com/alekzonder/tariboy/pull/383).

## Global Constraints

- Start on `tasks-module-maintenance-compose` from `c9c8f6d4`. Check `git status -sb` and the current base before editing. Keep unrelated work, linear history and the current version. No attribution trailers.
- Read `AGENTS.md`, `README.md`, `CLAUDE.md`, `docs/docs/development.mdx`, `docs/docs/architecture/{index,state-model,modules}.mdx`, `docs/docs/modules/index.mdx` and additional routing rows for the files touched. Isolate every daemon's base, runtime and listener. Use temporary directories, `testutil.ShortDir` for sockets and `testutil.WaitFor` for asynchronous checks. Never use live state or port 9990.
- Preserve operator commands, paths, response schemas, error classifications and existing golden files. No service route, permission, migration, new SQL projection or module-to-module call. Preserve PR 6a snapshots and all UI types.
- PR 6c owns `workflow.*` commands, raw routes, operation lifecycle, Store source resolution, workers and removal of `registry.TaskControl` and `Ctx.Tasks`. PR 7 owns the process, handover, roots, separate database, packaging and Tasks `data.snapshot`.
- Use one implementer per task and independent spec and quality review before the next task. Run RED before production changes, then GREEN and the full affected packages. Use parallel tests except for documented shared state. Inspect the complete staged diff and run `git diff --cached --check` before every commit. Resolve Critical and Important findings.

## Review Focus

1. **Deletion before backup or on a chat-only run** — Tasks 1–4 check invalid requests, failed backups, zero general retention, a shorter mail window and the exact nanosecond boundary.
2. **Partial commits and filesystem loss** — Tasks 2 and 4 force failures of each transaction and of file removal. Rollback must leave files untouched and a later error must keep earlier counts.
3. **Writer deadlock or an unresponsive provider** — Tasks 3 and 4 exercise a real writer during dispatch, a failed first provider and an embedded provider with modules off. No retry after an ambiguous timeout.
4. **Contract drift** — Tasks 5 and 6 pin omitted fields, secret redaction, strict YAML diagnostics, limits and byte-identical operator schemas.
5. **Unsafe archives or hidden implementation imports** — Tasks 6 and 7 exercise malicious paths, executable flags, digest and total-size checks, staging cleanup and the transitive production dependency graph.

## File Structure and Checkpoints

The numbers are projections until the boundary tests run. The order is family imports / core imports / SQL crossings.

| After | Ownership change | Expected |
| --- | --- | --- |
| Base and Tasks 1–3 | Add the contract, new owner and dispatch adapter without activating a second cleanup | 21 / 16 / 7 |
| Task 4 | Delete the core Tasks purge and `maintenance → tasks` together | 21 / 15 / 0 |
| Task 5 | Replace `compose → tasks` with `taskproto` | 21 / 14 / 0 |
| Task 6 | Move parser and validation, replace `compose → workflowfile` and `stores → workflowfile` | 20 / 12 / 0 |
| Task 7 | Move verification, replace `compose → workflowimage` | 19 / 11 / 0 |

The original estimate was 12 core imports. `compose` uses `stores.ValidName` and `internal/stores/workflows.go` imports the old parser. Changing that single parser import avoids a transitive link and preserves Store selection, locking and name rules. The two projected family reductions are the old parser and archive packages' direct `safefs` imports. Keep `familyDirs` intact. Never loosen the table scan or use `-grow-boundary`.

At each shrinking checkpoint run the first command before updating the ledger. Expect only the named stale entries. Run the second command, inspect `internal/modules/tasks/testdata/boundary.json` for removals only, then rerun the first command and require PASS.

```sh
go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1
go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1 -update-boundary
```

### Task 1: Declare a typed multi-provider hook

**Files:** `internal/modproto/{consts,maintenance}.go`, `internal/modkit/hooks.go`, `internal/core/modulehost/manifest_v2.go`. Tests in `internal/modkit/hooks_test.go` and `internal/core/modulehost/{manifest_v2,permissions}_test.go`.

**Interfaces:** Reuse `typedHook` and `modkit.HookFunc`. Add `modproto.HookMaintenanceNightly = "maintenance.nightly"` and `MaintenanceNightlyTimeout = 5 * time.Minute`. The timeout is a per-provider design choice matching the snapshot budget. In `modproto` define

```go
type MaintenanceNightlyRequest struct {
    RetentionDays int       `json:"retention_days"`
    Cutoff        time.Time `json:"cutoff"`
}
type MaintenanceNightlyResponse struct {
    Deleted map[string]int64 `json:"deleted"`
    Error   string           `json:"error,omitempty"`
}
```

- [ ] Add `TestMaintenanceNightlyHook` for a 90-day request, UTC nanoseconds, `tasks=2` and a partial error. Assert bad JSON, invalid time, missing cutoff, zero or negative days and `null` return `400 bad_request` without invoking the provider. Add `TestMaintenanceNightlyProviders` for two ordinary protocol 2 manifests accepted together, including install validation.
- [ ] RED — `go test ./internal/modkit ./internal/core/modulehost -run MaintenanceNightly -count=1` must fail on the missing declaration or unknown hook.
- [ ] Add `modkit.MaintenanceNightlyHook(f func(context.Context, modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error)) HookFunc`. Validate positive days and a nonzero cutoff before calling the provider. Keep the existing minimum retention policy in core. Add the name to `knownHooks` only. Leave single-provider lookup, permission gates and the gateway alone.
- [ ] GREEN — rerun the focused command, then `go test ./internal/modproto ./internal/modkit ./internal/core/modulehost -count=1`. Commit `modules: define the multi-provider nightly maintenance hook`.

### Task 2: Give Tasks a transactional cleanup implementation

**Files:** Create `internal/tasks/maintenance.go` and `maintenance_test.go`. Use the existing purge in `internal/maintenance/maintenance.go` as the source. Update `internal/tasks/budget_limits.go` and `budget_limits_sync_test.go`.

**Interfaces:** `func (s *TaskService) CleanupExpired(ctx context.Context, cutoff time.Time) (map[string]int64, error)`, promoted through `*tasks.Service`. Reuse `s.db`, `s.runBaseDir`, `s.logger()`, `IsTaskDirKey` and `store.FormatTime`. Keep the existing daemon call path active until Task 4.

- [ ] Port `TestCleanupDeletesOnlyOldFinishedTrees`, `TestCleanupDeletesWorkflowRowsOfClosedTaskTrees`, `TestCleanupRemovesTheFilesOfPurgedTasks` and their task fixtures from `internal/maintenance/maintenance_test.go`. Use `storetest.Open`, `NewService` and `SetRunBaseDir`. Include the idempotency case of `internal/maintenance/timefmt_test.go`.
- [ ] Add `TestCleanupExpiredCutoff` for a blank completion, exactly-at-cutoff and 1 ns older timestamps, and a chain of related trees ending at an open tree. Assert only the eligible whole tree and the older idempotency key disappear. Add `TestCleanupExpiredPartialFailure` with independent SQLite abort triggers and a regular file blocking the tasks directory. Assert successful zero counts are present, failed SQL categories absent, file errors retain committed counts and an invalid key never removes a sibling.
- [ ] RED — `go test ./internal/tasks -run 'CleanupExpired|CleanupDeletes|CleanupRemoves' -count=1` must fail on the missing method.
- [ ] Move recursive selection, cleared temporary table, fixed-point relation pruning, dependent row deletion and leaf-first removal intact into Tasks. Use context-aware transactions. Reject a zero cutoff before writing. Compare fixed-width UTC strings strictly before the cutoff. Keep workflow cascades, source-item history and unrelated outboxes unchanged.
- [ ] After a successful task commit only, mark limits changed and signal the worker for a nonempty purge. Test the next budget sync with the existing ledger fixture and retain hourly resync. Remove only `<base>/tasks/<validated key>` after commit. Skip an empty base before joining paths. Log unsafe keys and join file failures.
- [ ] Independently delete `task_idempotency` by `created_at < cutoff` even if the first category failed. Return committed `tasks` and `task_idempotency` counts and joined category errors. Never hold a transaction while signaling, deleting files or calling core.
- [ ] GREEN — `go test ./internal/tasks ./internal/maintenance -count=1`. Commit `tasks: own expired tree and idempotency cleanup`. Remove the legacy copy at cutover.

### Task 3: Connect the provider and host adapters

**Files:** `internal/modules/tasks/{module,maintenance,manifest_test,maintenance_test}.go`, `internal/daemon/{moduledata,moduledata_test}.go`. Use `internal/core/modulehost/modules.go` and `client.go` unchanged.

**Interfaces:** Add optional `tasksmodule.Config.Nightly func(context.Context, time.Time) (map[string]int64, error)`. Add `func (d *moduleData) Nightly(days int, cutoff time.Time) (map[string]int64, error)`. Use Task 1 request and response types.

- [ ] Test `TestMaintenanceNightlyManifest` using `hookCall` and `modulehost.ManifestOf`. Nil config omits the hook. A configured provider receives the exact instant. For a committed tree and failed TTL, expect `result.deleted.tasks == 2`, `result.error != ""` and HTTP 200. Malformed input must leave the call count at zero.
- [ ] Add `TestModuleDataNightly` with `fakeModuleHost`. Supply out-of-order providers, disabled and undeclared modules, an unavailable provider, a timeout and a later success. Assert sorted single calls, timeout value, independent errors, both legacy zero keys and no counterfeit core or peer counts. Test absent result, nil map, empty category and negative count.
- [ ] RED — `go test ./internal/modules/tasks ./internal/daemon -run 'MaintenanceNightly|ModuleDataNightly' -count=1` must fail on missing adapters.
- [ ] Register via the typed hook independently of `Prepare` and `RemoveCheck`. Return a non-nil deletion map, including an empty one on total SQL failure. Put cleanup errors in the response's `Error` field with nil Go error because `typedHook` discards a response paired with a Go error.
- [ ] Iterate `d.modules()` by name. Skip disabled or undeclared providers. Under `--modules=off` skip intentionally stopped external providers, still dispatch running embedded ones. Report other enabled unavailable providers and `ErrNotRunning` races. Call `host.Hook` once per provider with the full timeout and a fresh response. Aggregate failures by provider and continue. A timeout gives no proof of rollback.
- [ ] Validate an entire response before merging. Reject nil `Deleted`, empty keys or negative counts. Preserve raw `tasks` and `task_idempotency` keys only for host-confirmed `Bundled && Name == "tasks"` in the daemon adapter. Prefix all other counters with `module:<provider>:`. Keep provider-specific compatibility out of generic maintenance and transport. Preserve existing Tasks category error text, qualify external errors with provider names.
- [ ] GREEN — `go test ./internal/modules/tasks ./internal/daemon -count=1 -p 2`. Commit `daemon: dispatch nightly maintenance to eligible module providers`.

### Task 4: Switch scheduled and manual runs together

**Files:** `internal/maintenance/{maintenance,maintenance_test,modules_test,timefmt_test}.go`, `internal/daemon/{phases,tasks_module,moduledata_wiring_test,module_helper_test,tasks_module_test}.go`, `internal/commands/daemon_golden_test.go` and boundary ledger.

**Interfaces:** Add `maintenance.Service.Nightly func(days int, cutoff time.Time) (map[string]int64, error)`. Bind `maint.Nightly = modData.Nightly` next to `maint.Modules` and `Nightly: tk.service.CleanupExpired` in the embedded config. Keep `ModuleSnapshotter` unchanged.

- [ ] Test `TestRunNightlyOrder` on the shared run path. Assert successful core backup → module snapshots → iteration pruning → nightly hook → remaining core cleanup → optional compaction. Have the callback acquire and release the SQLite writer with a bounded context. A snapshot warning permits cleanup. Failed backup, general retention zero and chat-only retention must produce zero calls.
- [ ] Test `TestRunNightlyPartialResult` for a provider error with counts, continued core deletion, `LastResult` persistence and unchanged exclusivity. Extend `TestDaemonWiresModuleDataHooks` and its helper to return real counters. Exercise `/api/maintenance/run` with isolated `Modules: "off"`, a closed tree present in the backup, absent after the run and both counters in the HTTP result. Keep the existing HTTP 200 result-error convention.
- [ ] RED — `go test ./internal/maintenance ./internal/daemon -run 'RunNightly|ModuleDataHooks|MaintenanceNightly' -count=1` must fail until wired.
- [ ] In `runLocked` after computing cutoffs and before `cleanup`, call the callback once if present and the general cutoff is nonzero. Pass `set.RetentionDays` and the existing `now.UTC().AddDate(0, 0, -set.RetentionDays)` instant. Merge counts even with an error and join errors. The independent TTL transaction now runs alongside task cleanup before AI cleanup. Keep mail's separate cutoff and core category order.
- [ ] Delete `TasksDir`, the Tasks import, both SQL steps, purge and file helpers from maintenance and the old path assignment from daemon. Remove the relocated tests and task-only fixtures, preserving AI, event and mail precision coverage. Give the bare `daemonFixture` a callback returning both zero counts so the unmodified golden still exercises manual and last-run responses.
- [ ] GREEN — run the checkpoint commands for **21 / 15 / 0**, then `go test ./internal/maintenance ./internal/tasks ./internal/modules/tasks ./internal/daemon ./internal/commands -count=1 -p 2`. Require `TestDaemonResponsesMatchGolden` to pass with no regeneration. Commit `maintenance: delegate retention cleanup after a successful backup`.

### Task 5: Share queue data with Compose

**Files:** Create `internal/taskproto/{queue,queue_test}.go`. Replace definitions in `internal/tasks/{model,workflow_binding,workflow_model,workflow_triggers,workflow_secrets,workflow_customer_pool}.go`. Change `internal/compose/{file_queues,live_state,plan_bindings,plan_queues,plan_queue_settings}.go` and `{cli,phases,plan_workflows,queue_settings,reconcile,workflow_binding}_test.go` there. Update the ledger.

**Interfaces:** Move `Queue`, `AgentPool`, `QueueWorkflow`, `QueueWorkflowTrigger`, `QueueEnvVar`, `QueueSecretInfo` and `CustomerAgentPoolEnv = "CUSTOMER_AGENT_POOL"` to `taskproto`. Use type aliases and a constant alias at the old declarations. Leave SQL, services and request types in Tasks.

- [ ] Add `TestQueueWireContract`. Marshal a trigger with both internal sequence fields set and empty correlation key. Assert all three keys are absent. Assert a secret encodes only `key` and `updated_at`, an env var retains `value` and nil versus empty slices round-trip unchanged. Pin queue and pool revisions and the constant.
- [ ] RED — `go test ./internal/taskproto -run QueueWireContract -count=1` must fail on missing types.
- [ ] Move definitions with field order, types, tags and comments intact. Use `taskproto` directly in Compose and its fixtures. Keep existing task schema extensions on their original types. Do not copy structs or convert through JSON.
- [ ] GREEN — checkpoint **21 / 14 / 0**. Run `go test ./internal/taskproto ./internal/tasks ./internal/compose ./internal/commands ./internal/modules/tasks -count=1 -p 2`. Require unchanged snapshots and deterministic plans. Commit `compose: consume queue contracts from taskproto`.

### Task 6: Share workflow parsing and validation

**Files:** Move `internal/workflowfile/{workflowfile,limits,validate}.go`, their tests and `sticky_test.go` to `internal/workflowproto/workflowfile/`. Keep `version.go`, its tests and a compatibility file in the old package. Change `internal/compose/{file_queues,file_workflows,plan_workflows,status_sources,sources_fake_test}.go` and `internal/stores/workflows.go`. Update `internal/modkit/importguard_test.go`, `internal/modules/tasks/boundary_test.go` and the ledger.

**Interfaces:** Keep the package name `workflowfile` for YAML diagnostics. Expose `Parse(path string) (*File, error)`, `ValidName(name string) bool` and `Validate(f *File) []ValidationError`. Preserve constants, type identity, YAML methods and effective-limit methods through aliases at the old path. Forward the three functions there. Version editing stays with its current owner.

- [ ] Add `TestWorkflowFileParity` in `internal/workflowfile/contract_test.go` using an external test package. Compare old and new results for a file and directory, unknown fields, second document, invalid owner and unsafe script. Assert the unknown-field text includes `workflowfile.File`, and verify default limits and sticky overrides. Move existing internal tests with their helpers.
- [ ] RED — `go test ./internal/workflowfile -run WorkflowFileParity -count=1` must fail on the missing package.
- [ ] Move the implementation, point Compose and Stores at it and add only the exact neutral import path to both guard maps. Preserve Store catalog locking and `DefaultFilename`. Keep `imagefile` version editing, broad SDK permissions and existing family membership unchanged.
- [ ] Add `TestContractDependencies` in `internal/modules/tasks/boundary_test.go`. Inspect production `go list -deps` for `taskproto` and the neutral parser. Reject all `familyDirs` and their descendants, daemon, commands, registry and SQL store dependencies. Exercise the check with a synthetic forbidden import. Extend the roots in Task 7.
- [ ] GREEN — checkpoint **20 / 12 / 0**. Run `go test ./internal/workflowproto/... ./internal/workflowfile ./internal/compose ./internal/stores ./internal/modkit ./internal/modules/tasks -count=1 -p 2`. Commit `workflow: share the Workflowfile parser with Compose and Stores`.

### Task 7: Share archive verification without publication

**Files:** Split `internal/workflowimage/{portable,store,manifest}.go` into `internal/workflowproto/workflowarchive/{archive,source,manifest}.go` and the existing publishing package. Adapt `internal/workflowimage/{store_test,portable_test}.go`, add `internal/workflowproto/workflowarchive/source_test.go`, switch `internal/compose/pack_archive.go`, extend both Task 6 guards and update the ledger.

**Interfaces:** With Task 6's `workflowfile` and the existing `rolefile` types, share these functions in `workflowarchive`

```go
func VerifyArchive(archive io.Reader, size int64, stagingRoot string) (ArchiveInfo, error)
func StageArchive(archive io.Reader, size int64, stagingRoot, prefix string) (*workflowfile.File, Metadata, func(), error)
func PrepareSource(src *workflowfile.File) ([]SourceFile, []FileEntry, *rolefile.Role, error)
func ComputeDigest(files []FileEntry) string
func CheckName(kind, v string) error
```

- [ ] Add `TestVerifyArchiveParity` to `portable_test.go`. Export a real workflow and verify equal name, version and digest offline. Assert staging is empty after success and failure. Cover a false digest, lost executable flag, unlisted executable, wrong kind, path traversal, symlink, invalid role and oversized source. Pin `errors.Is` and `errors.As` through the old API.
- [ ] RED — `go test ./internal/workflowimage -run VerifyArchiveParity -count=1` must fail on the absent contract. Extend `TestContractDependencies` to check that production Compose has zero Tasks-family dependencies, including indirect ones. Confirm it currently fails.
- [ ] Move staging, strict metadata parsing, kind, captured source files, name checks, manifest checks, `ROLE.md` parsing and sorted digest computation together. Keep `portablearchive.DefaultLimits()` and source caps of 256 files, 4 MiB each and 32 MiB total. Digest and publish the same captured bytes via `SourceFile.Content`. Keep cleanup on every staging exit.
- [ ] Share `FileEntry`, `ArchiveInfo`, `InvalidError` and the original `ErrInvalid`, `ErrBadArchive` and `ErrDigestMismatch` values through aliases or re-exports. Keep `Store`, `Registry`, import publication, tag locks, writer/export and existing HTTP mapping in their packages. Route both import and verification through the shared code. Switch Compose directly to `workflowarchive.VerifyArchive`.
- [ ] Move `TestCheckScannedFiles`, `TestReadRegularRefusesSymlinkAndOversize`, `TestStoreNameErrorsNameTheManifestField`, `TestScanCountsBytesReadAgainstTotal` and the read seam with the private scanner. Preserve `TestSourceRejections` and `TestDigestGolden`. Allow only the new exact package in the guards. Apply Task 6's neutral dependency check to the verifier.
- [ ] GREEN — checkpoint **19 / 11 / 0**. Run `go test ./internal/workflowproto/... ./internal/workflowimage ./internal/compose ./internal/api ./internal/modkit ./internal/modules/tasks -count=1 -p 2`. Commit `workflow: share offline archive verification with Compose`.

### Task 8: Document and verify the integrated branch

**Files:** `docs/docs/architecture/{modules,state-model}.mdx`, `docs/docs/development.mdx` and [the roadmap](2026-12-11-tasks-module-continuation.md).

**Interfaces:** Document the hook from Task 1, the result and failure rules from Tasks 2–4 and the neutral dependency boundaries from Tasks 5–7. No new runtime interface.

- [ ] Document eligibility, ordering, both cutoffs, timeout, counter names, partial results and the difference between snapshot warnings and cleanup errors. Record the measured boundary, the one earlier Store import change and the remaining work for PR 6c.
- [ ] From an isolated checkout with Rust loaded, run the focused race checks and mixed backend/documentation gate. Require exit status zero and review every failed step before retrying.

```sh
. "$HOME/.cargo/env"
go test -race -p 2 -count=1 ./internal/maintenance ./internal/tasks ./internal/modules/tasks ./internal/daemon ./internal/compose ./internal/workflowproto/... ./internal/workflowimage
make check
make workflow-e2e
make compose-e2e
make e2e
./bin/tariboy version
./bin/tariboy --version
```

- [ ] `make check` includes the Tasks E2E and docs gates. Verify both CLI reports against `internal/version.Version`. Run `make full-check` before handoff if the diff reaches E2E scripts, packaging or desktop behavior. Never stop the live daemon.
- [ ] Require no changes from `c9c8f6d4` in `internal/commands/testdata/openapi.json`, `internal/commands/testdata/daemon_responses.golden.json`, `internal/moduleapi/testdata/openapi.json`, `internal/modules/tasks/testdata/services.openapi.json`, `ui/src/lib/api-types.generated.ts` or `docs/docs/reference/commands.md`. Investigate any drift at its source.
- [ ] Commit `docs: describe module cleanup and shared Compose contracts`. Inspect `git diff --check origin/main...HEAD`, the full branch diff, clean status and linear history. Obtain independent whole-branch review including all five risks. Resolve findings, repeat affected checks and record exact results before opening PR 6b.
