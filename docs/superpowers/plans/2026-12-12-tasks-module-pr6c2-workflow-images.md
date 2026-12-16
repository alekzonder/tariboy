# Tasks Module PR 6c.2 Workflow Images Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Route the five workflow image commands and two archive routes through embedded Tasks with unchanged operator, CLI, queue and Compose behavior.

**Architecture:** Core holds the Store catalog lock and runs durable operations. Tasks reads the source, confirms it after capture and owns validation, publication, archive handling and queue notification. One registration change moves the seven routes after both sides have been tested.

**Tech Stack:** Go 1.26, net/http over Unix sockets, SQLite/WAL, existing Go OpenAPI tooling and isolated shell E2Es. No new dependencies.

**Spec:** [Workflow image design](../specs/2026-12-12-tasks-module-pr6c2-workflow-images-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use `tasks-module-workflow-images` based on `65db9412` from [#385](https://github.com/alekzonder/tariboy/pull/385). Check status and the current task base before editing. Preserve unrelated work, linear history and the current version. No attribution trailers.
- Read `AGENTS.md`, `README.md`, `CLAUDE.md`, `docs/docs/development.mdx`, `docs/docs/architecture/{index,state-model,modules}.mdx`, `docs/docs/modules/index.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/images/index.mdx`, `docs/docs/images-and-groups/index.mdx` and the API sections of `docs/docs/architecture/web-ui.mdx`. Follow all additional matching routing rows. See `docs/docs/workflow-images.mdx` for the operator contract.
- Give every test daemon and agent private temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` values and an isolated socket or random loopback port. Never use live state or port 9990. Use `storetest`, `testutil.ShortDir`, `testutil.WaitFor` and channel barriers. Parallelize independent tests.
- No cross-boundary calls inside transactions or with the writer checked out. No new exceptions, migrations or module imports of core implementations. Shrink the boundary from 19/11/0 to 18/6/0. Keep `modkit.Core` unchanged.
- Only the module OpenAPI may grow. Preserve operator OpenAPI, generated UI types, response goldens, command help, operation log and CLI behavior. Keep the existing routes active until the single switch in Task 7. Leave process separation, database handover and packaging to PR 7.
- Follow TDD for each behavior change. Run the focused failing test before production edits and rerun it before affected package tests. Inspect the complete staged diff and run `git diff --cached --check` before committing each task. Get independent spec and quality review before continuing. Resolve Critical and Important findings.
- Run all affected package tests normally. Under `-race` only, the baseline timeouts in `TestAILimitsBodyBound`, `TestListTasksLoadsDeepVisibleTreePromptly` and `TestMetricsSnapshotReportUsesReader` may be excluded. Record every exclusion. Leave production deadlines and test thresholds intact.

## Review Focus

1. A response lost during capture must prevent publication, including a no-op rebuild that would add role metadata. Tasks 1, 2 and 5 verify ownership and the point of confirmation.
2. A refresh taking over 30 seconds must allow both cancellation and eventual progress. Tasks 1 to 3 test the acquisition, retry and gateway limits separately.
3. An operator disconnect and a finish acknowledgement delayed past lease EOF have different outcomes. Task 6 checks the initial record, job lifetime and stored result.
4. A copied manifest or an ordinary module with matching names must retain time limits and no CLI functions. Tasks 3 and 4 check both paths.
5. Compose and Desktop must receive the original archive bytes, errors and validation details, even via the proxy. Tasks 6 and 7 exercise a real socket, cleanup and repeated publication.

---

## File structure

| Task | Owner | Deliverable |
| --- | --- | --- |
| 1 | `stores`, `modules`, `modproto`, `moduleapi`, `api`, `daemon` | Cancellable Store reads and authenticated source checks |
| 2 | `modkit` | Client, acquisition deadline and ownership checks |
| 3 | `gateway`, `modules`, `modproto` | Host control of deadlines for long requests |
| 4 | `commands`, `cli`, `cmd/tariboy`, `workflowfile` | Offline version commands and local CLI behavior |
| 5 | `workflowimage`, `tasks`, `daemon` | Shared local registry and confirmed source publication |
| 6 | `modules/tasks` and its runtime | Unregistered handlers and build lifetime |
| 7 | Module, gateway fixtures, CLI and core consumers | Route switch, removal of old handlers and boundary proof |
| 8 | `docs/docs`, programme roadmap | Current contracts and integration gates |

### Task 1: Lease a Store workflow source to one bundled module lifetime

**Files:** Modify `internal/stores/{stores,workflows,workflows_test}.go`, `internal/modproto/consts.go`, `internal/core/modulehost/{manifest_v2,permissions,permissions_test}.go`, `internal/moduleapi/{api,api_test,operations}.go`, `internal/api/{server,accesslog_test}.go` and `internal/daemon/{modules,phases,module_ai_wiring_test,module_shutdown_test}.go`. Create `internal/modproto/workflow_source.go` and `internal/moduleapi/{workflow_source,workflow_source_test}.go`. Generate `internal/moduleapi/testdata/openapi.json`.

**Interfaces:** Add `modproto.PermStoresWorkflowsRead = "stores.workflows.read"`, `moduleapi.Config.Stores *stores.Catalog` and a cancellable `(*stores.Catalog).PrepareWorkflowBuildContext(ctx context.Context, selector string, wait time.Duration) (PreparedBuild, func(), error)`. Use these named types in `modproto`.

```go
type WorkflowSourceRequest struct { Selector string `json:"selector"` }
type WorkflowSourceResponse struct {
    ID   string `json:"id"`
    Path string `json:"path"`
}
type WorkflowSourceCheckRequest struct{}
type WorkflowSourceCheckResponse struct { ID string `json:"id"` }
```

| POST path below `/api/module/v1/` | Operation ID | Request → result |
| --- | --- | --- |
| `stores/workflow-source` | `stores.workflowSource.open` | `WorkflowSourceRequest` → `WorkflowSourceResponse` |
| `stores/workflow-source/{id}/check` | `stores.workflowSource.check` | `WorkflowSourceCheckRequest` → `WorkflowSourceCheckResponse` |

- [ ] Extend `TestPrepareWorkflowBuild` and add `TestPrepareWorkflowBuildContext`. Hold a real source, cancel a competing acquisition and expire a second wait. Both must return without a release function while the first holder still excludes refresh. Release, reacquire and prove that an expired wait left no queued lock taker. Exercise cancellation while the sole database connection is occupied. Keep global-lock tests sequential with a comment.
- [ ] Extend `TestCheckPermissionsRejectsPrivilegedFieldsOfExternalModules` and `TestEveryRouteHasPermission`. In `TestWorkflowSourceAuth` require both routes to reject missing, query-only and revoked tokens with 401, protocol 1, missing permission and a synthetic external identity with 403, and absent catalog or stopping API with 503. Check both header forms and allow a bundled reader without an operations runner.
- [ ] Add `TestWorkflowSourcePayloads` for absent, null, malformed, duplicate, case-folded, extra and trailing values, path or owner injection and declared or chunked bodies above 1 MiB. Require 400 or 413. In `TestWorkflowSourceSelector` use a real registered Store. Assert the exact resolved directory, malformed and traversal selectors, unknown Store, symlink components, non-regular manifest, missing files and a database failure. Compare public codes, statuses and messages with `internal/commands/stores.go:storeError`.
- [ ] In `TestWorkflowSourceLease` read the first envelope over a real socket. Prove a second catalog operation waits while the writer and check route remain available. Reject unknown, stale and foreign IDs, including a second token of the same name. Race check against close, revoke and stop. Require eventual release, no success for the old ID after reacquisition and no token in responses or logs.
- [ ] Cover disconnect before flush, failed flush, blocked body, cancellation while queued, revoke, daemon cancellation and API stop with a live parent. In `TestModuleWorkflowSource` exercise host wiring and shutdown with one held request and another queued. Demand drain inside the existing ten-second budget. Extend `TestOperationAccessLog` for the opening route, check and failures.
- [ ] RED — `go test -p 2 -count=1 ./internal/{stores,core/modulehost,moduleapi,api,daemon} -run 'PrepareWorkflowBuild|WorkflowSource|CheckPermissionsRejectsPrivileged|EveryRouteHasPermission|OperationAccessLog'` fails on missing methods, permission or routes.
- [ ] Replace the one package-wide `catalogMu` with a capacity-one channel lock retaining blocking `Lock` and `Unlock` for existing users. Select acquisition directly against cancellation. Keep `PrepareWorkflowBuild` delegating with no wait limit while the core handler still uses it. Scope a positive wait limit to acquisition alone. Return `stores.ErrCatalogBusy` only if that timer wins before acquisition. Recheck cancellation after taking the lock, use `QueryRowContext` in a context-aware version of `get`, and preserve all current selector, directory and regular-file checks and release paths.
- [ ] Add the permission to `knownPermissions` and the privileged switch in `CheckPermissions`. Register both routes, require `id.Bundled` after authentication and fail closed on missing dependencies. Reuse the strict body reader and exact field validation from `operationBody`, separating the runner check and operation-specific messages. Accept only the selector on open and exactly `{}` on check. Keep four-second body and response deadlines for both, clearing deadlines while waiting for the catalog and while holding a flushed lease. Reset the write bound for errors, the opening flush and the final chunk.
- [ ] Use a request-derived context canceled also by `id.Lifetime()`, `DaemonDone` and the existing API stop signal. End its watcher on every exit. Share the stop signal with operations and signal it before `stopAPIServers` even on listener failure. Pass `stores.New(st, p.Base)` from `buildManager` through `newModuleAPI` and update its two test callers.
- [ ] Acquire with a ten-second wait slice. Return `409 store_busy` only for `ErrCatalogBusy`. Preserve the exact Store error text for `ErrInvalid` and `ErrUnsafe` as `400 bad_store` and `ErrNotFound` as `404 store_not_found`. Use `api.WriteError` to mask unexpected SQL and filesystem errors, including plain `os.Lstat` failures. Check cancellation, lifetime and stop again before exposing a path.
- [ ] A single active source slot per API suffices because the catalog lock is exclusive. Under a separate short mutex record a fresh `crypto/rand.Text()` ID, token lifetime and opening context. Defer clearing the slot **before** releasing the catalog lock. Encode and flush one newline-terminated success envelope as in `postOperation`. Exit immediately on encode or flush failure, otherwise wait for cancellation. Exempt only expected long opening waits and held replies from slow-request warnings. Keep access records and 5xx warnings.
- [ ] On check verify the exact ID, same lifetime, live opening request and live host under the slot mutex, then write the acknowledgement outside it. Give every unknown, foreign or ended lease the same `404 not_found`. Never take the catalog lock, workflow image mutex or database connection in check. Hold no slot mutex during acquisition, network I/O or waits.
- [ ] GREEN — rerun the focus. Generate with `go test ./internal/moduleapi -run '^TestModuleOpenAPISnapshot$' -update-module-openapi`. Inspect the diff for exactly two additional paths with their permission and schemas. Run `go test -race -p 2 -count=1 ./internal/{stores,core/modulehost,moduleapi,api}` and `go test -p 2 -count=1 ./internal/daemon`.
- [ ] Commit `Lease Store workflow sources to bundled module lifetimes`.

### Task 2: Open and verify Store source leases on the Unix client

**Files:** Create `internal/modkit/{workflow_source,workflow_source_test}.go`. Modify `internal/modkit/{client,operations}.go` to share private transport and held-response code. Reuse `serveUnix` from `client_test.go` and the fake transport pattern from `operations_test.go`.

**Interfaces:** Add these methods to the concrete client and lease. Expose `Path string` and keep the original ID private. Leave `modkit.Core` unchanged.

```go
func (c *Client) OpenWorkflowSource(ctx context.Context, selector string) (*WorkflowSourceLease, error)
func (l *WorkflowSourceLease) Check(ctx context.Context) error
func (l *WorkflowSourceLease) Close() error
```

- [ ] Write `TestWorkflowSourceClientUnix` against Task 1 with a registered Store. Assert the real path and exact `*CoreError` fields for selector failures. Check on a separate connection while the lease is open. Require check failure after close, revoke, server stop or cancellation. Defer close in a panicking caller, recover and reacquire. Exercise concurrent close twice.
- [ ] In `TestWorkflowSourceClientDeadline` use `testing/synctest` and a context-aware fake transport. Return four successive ten-second `409 store_busy` answers then success. Require a live lease after another quiet minute. Stall headers, partial success, partial error and a check separately. Each attempt must end within `callTimeout`. Cancel between attempts and during a wait. No leaked body, timer or reader may remain.
- [ ] Add `TestWorkflowSourceClientProtocol` for empty or malformed envelopes, missing or unsafe IDs, empty or relative paths, immediate EOF, trailing stream data, mismatched check IDs, extra check replies, redirects, wrong busy status or code, a valid busy object followed by a transport error and lost replies. Assert exact POST paths and JSON, bearer only on the core socket and no retry except a confirmed busy answer.
- [ ] RED — `go test ./internal/modkit -run WorkflowSourceClient -count=1` fails on the missing SDK.
- [ ] Extract the shared private parts of `postOperation`, `decodeOperation`, the opening timer and stream monitor. Keep the existing Unix `RoundTrip`, fixed core origin, bounded `decodeCoreError`, `transportError` and no redirects. Start a stoppable 30-second timer before each opening attempt. Stop it only after a complete, validated first envelope. On failure cancel and close the attempt before returning or retrying.
- [ ] Loop only for the open route's complete `409 store_busy` answer while the caller context remains live. Require a bounded read through clean EOF before classifying a busy answer. The current `decodeCoreError` discards read errors, so separate its envelope parsing from the read and retain other callers’ behavior. Each confirmed busy answer already waited one slice. No retry on transport loss, timeout, malformed reply, check or operation writes. Keep the parent context across attempts and avoid any overall SDK time limit on catalog contention.
- [ ] Validate the opaque ID as a single safe path segment and the path as absolute. Keep the response open under the caller context, observe buffered bytes and EOF as in `OperationLease.monitor`, and release with `sync.OnceValue`. Mark a closed or lost lease unusable immediately. Check local liveness before and after the separately bounded `{}` POST, require a matching acknowledgement and EOF, and fail closed on every error. Do not infer success from a quiet connection.
- [ ] GREEN — rerun the focus and `go test -race -p 2 -count=1 ./internal/modkit ./internal/moduleapi`. Keep operation opening deadlines, quiet builds and pending finish acknowledgements green.
- [ ] Commit `Open and verify workflow source leases in modkit`.

### Task 3: Preserve caller deadlines for selected embedded operator routes

**Files:** Modify `internal/modproto/consts.go`, `internal/core/modulehost/manifest.go` and `internal/gateway/{operator,backend,operator_test}.go`. Use `internal/gateway/socket_backend.go`, `internal/api/{gateway,accesslog_test}.go` and `internal/core/modulehost/{embedded,host}.go` as references.

**Interfaces:** Define the string type `modproto.OperatorDeadline` with `DeadlineCaller = "caller"` and `DeadlineWait = "wait"` as typed constants. Add `OperatorDeadlines map[string]modproto.OperatorDeadline` with tag `json:"-"` only on `modulehost.Manifest`. Key by the exact registered `METHOD /path/{parameter}` pattern. Task 7 supplies the map from trusted Go code after `modulehost.ManifestOf`. No wire field, manifest permission, command prefix or module name grants the exception.

- [ ] Write `TestOperatorDeadlines` with `testManifest`, a declared boolean `wait` argument, a cancellable fake backend and `testing/synctest`. Advance past 30 seconds before returning a command body or raw headers. Require success with unchanged status, type and bytes for caller-bound commands, a permitted wait command with bound true and caller-bound non-stream raw routes. Cover slow uploads and delayed staging before headers. Cancel the parent before completion and require prompt backend cancellation and body cleanup.
- [ ] Require `503 module_unavailable` at the ordinary limit for missing or false wait, lack of `operations.write`, undeclared wait, unknown policy, other routes on the same module and a raw route marked as a stream. Invalid declared wait must give 400 before dispatch. Include an ordinary response stalled mid-body, a raw body still streaming after timely headers and an unavailable backend on an opted-in route.
- [ ] In `TestOperatorDeadlinesAreHostOnly` marshal and parse the opted-in manifest, also parse forged JSON using both field spellings. Require no policy even with matching name, paths and permission. Replace an active module with that parsed manifest and prove the new table restores the normal bounds. Keep the stream origin, query-token, spoofed identity, access log and flush tests green.
- [ ] RED — `go test -count=1 ./internal/gateway -run 'OperatorDeadlines|HungModule|SpoofedIdentity'` fails on the missing policy or premature 503.
- [ ] Snapshot the host map with `maps.Clone` at activation. In `Gateway.rebuild` capture the policy for each exact registered pattern in the handler. For `DeadlineWait` require `m.HasPermission(modproto.PermOperationsWrite)` and a declared boolean `wait` argument. In `serveCommand` decide after `registry.Bind`, using `params.Bool("wait")` for that eligible case. Move the existing `context.WithTimeout` and deferred cancel from `callCommand` to the ordinary branch just before calling it. Keep the original request context through the full response on the selected calls. Preserve body limits, error mapping, credential stripping and cancellation.
- [ ] Pass a boolean to `serveRaw` and `backendTransport` only for `DeadlineCaller` on a non-stream raw route. In `RoundTrip` bypass the header timer for that case by returning `t.backend.Do(t.module, r)` with the proxy request context. Preserve the proxy rewrite, flush, error handling and response closure. Keep the existing timer, upgraded connection handling and streaming behavior on all other calls. Leave `StreamRoute`, `ServeGuarded`, agent and service timeouts, socket transport and access logging unchanged.
- [ ] GREEN — rerun the focus and `go test -race -p 2 -count=1 ./internal/gateway ./internal/core/modulehost ./internal/api`. Task 7 must set `manifest.OperatorDeadlines = tasksmodule.OperatorDeadlines()` after successful conversion and before `AddEmbedded` in `internal/daemon/tasks_module.go` and before `Activate` in trusted integration fixtures. Return a fresh map with `DeadlineWait` for build and `DeadlineCaller` for validate, ls, inspect, rm and both archives. Cover the exact seven patterns against the real manifest. PR 7 must supply this policy at verified bundled process activation when embedded registration is retired.
- [ ] Commit `Allow trusted operator routes to retain the caller deadline`.

### Task 4: Keep workflow version offline and prepare CLI registration

**Files:** Modify `internal/commands/{workflow_version,workflow_image}.go`, create `internal/commands/workflow_cli.go`, move `internal/workflowfile/version_test.go` to `internal/commands/workflow_version_test.go` and delete `internal/workflowfile/version.go`. Update the package comment in `internal/workflowfile/contract.go`. Modify `internal/cli/{modules,modules_test}.go` and `cmd/tariboy/{main,modules_test}.go`. Regenerate `internal/modules/tasks/testdata/boundary.json`.

**Interfaces:** Use `cli.RegisterModule(reg *registry.Registry, m modulehost.Manifest, decorate func(*registry.Command)) error` and `commands.DecorateWorkflowCLI(cmd *registry.Command)`. Keep all five current HTTP registrations, both workflow groups and both version handlers in `commands.BuildRegistry` through this task.

- [ ] In `TestRegisterModuleWorkflowCLI` convert a synthetic manifest containing workflow validate, build and an ordinary verb. Register it in a fresh registry with the decorator. Check that only validate and build have `AbsPathArgs: []string{"path"}`, only validate returns 1 for explicit `valid:false`, and only build has `Local`. Verify the HTTP routes, schemas, visibility and module ownership survive. Install the same fixture with `installModule` and load it with `LoadModuleCommands` on a separate registry. Require all executable and path traits absent. Keep rollback on conflicts.
- [ ] Move both version tests to exercise the actual commands through `cmdHandler` or `h`. Keep file and directory inputs, all three bumps, suffix stripping, comment and mode preservation, invalid input and unchanged bytes on failure. Add `TestWorkflowVersionOffline` through `isolate` and `runCLI` with no listener and modules off. Check the default current directory, explicit `--path`, positional part and exact printed versions. Check workflow help with modules on and off.
- [ ] RED — `go test -p 2 -count=1 ./internal/cli ./internal/commands ./cmd/tariboy -run 'RegisterModuleWorkflowCLI|WorkflowVersion|BuildLocal|RunValidate'` fails on missing decoration. Confirm the migrated version cases pass before deleting the wrappers.
- [ ] In the two handlers use `imagefile.GetVersionField(path, "workflow_version", workflowfile.DefaultFilename)` and `imagefile.UpdateVersionField(path, "workflow_version", workflowfile.DefaultFilename, part)` with `internal/workflowproto/workflowfile`. Delete the redundant wrappers. Keep both verbs local with no HTTP route. Run `go test ./internal/modules/tasks -run '^TestTasksFamilyImports$' -update-boundary` and inspect the removal of only `internal/workflowfile -> internal/imagefile`. Other core callers still use the old package until Task 7.
- [ ] Move `invalidExitCode` unchanged into `workflow_cli.go`, retaining its use by image validation. In the decorator switch on the two exact command paths. Set the tested path and validation traits and assign `buildLocal(cmd.HTTP.Path)` for build. Keep `internal/commands/operations.go` unchanged. The local handler strips wait and detach, forces initiator `cli`, prints `operation: <id>` or the started JSON on detach, otherwise follows offsets on stderr and prints the unwrapped workflow result to stdout. Cancellation stops following and leaves the daemon job alive.
- [ ] Fold the private registration helper into `RegisterModule`. Apply a non-nil decorator to each converted command immediately before registration. Pass nil from disk loading and `commands.DecorateWorkflowCLI` only from `cmd/tariboy.registerTasksModule`. Keep the existing registration order and modules-off behavior. Leave the gateway conversion and `ttasks` filter untouched. Task 7 must switch the workflow validation test in `internal/cli/cli_test.go` to the decorated real module registry when the five core registrations go away and exercise build against an isolated operator socket.
- [ ] GREEN — rerun the focus, then `go test -p 2 -count=1 ./internal/workflowfile ./internal/commands ./internal/cli ./internal/taskcli ./cmd/tariboy` and `go test -count=1 ./internal/modules/tasks -run 'FamilyImports|CoreImports|ContractDependencies|SQLAcross'`. Require `TestCommandsDocMatchesHelpJSON`, existing validation exit codes and build follow/detach tests to pass without updating operator artifacts.
- [ ] Commit `Keep workflow version local and prepare embedded CLI command behavior`.

### Task 5: Open workflow images in the task service and confirm captured sources

**Files:** Modify `internal/workflowimage/{registry,store,portable,registry_test}.go`. Create `internal/tasks/{workflow_images,workflow_images_test}.go`. Modify `internal/daemon/{phases,phases_test,tasks_module}.go` and regenerate `internal/modules/tasks/testdata/boundary.json`.

**Interfaces:** Add the following entry points. The `workflowfile.File` alias in `internal/workflowfile/contract.go` accepts the shared parser's file. Keep the registry private inside `tasks.WorkflowImages`.

```go
func (r *Registry) PublishChecked(src *workflowfile.File, now time.Time, check func() error) (Manifest, bool, error)
func (s *WorkflowEngine) OpenWorkflowImages(ctx context.Context, dir string) *WorkflowImages
```

- [ ] Write `TestPublishChecked` with a callback that fails after capture. Require its exact error, one call, no new content, tag, role backfill, row or publication notification and unchanged existing tags. In the success case change a source file in the callback and assert the stored bytes and digest still match the captured version. Exercise a duplicate and verify the callback precedes even that return. A callback can query the single writer while running. Keep rollback, digest mismatch, removal in use and unlocked notification tests intact.
- [ ] Write `TestOpenWorkflowImages` using the task fixtures in `workflow_follow_test.go`. Check the local resolver inside queue binding, publication and import moving a followed tag before returning, pinned digests staying put, and an unchanged publication repairing a stale binding. Assert a follow failure warns without changing publication success. In `TestBuildTasksRecoversWorkflowImages` use `phaseCore` with a bound queue and a newer disk-only `Store.Publish`. Call `buildTasks` and require both the recovered manifest row and advanced queue binding. Keep default queue and bare image checks.
- [ ] RED — `go test -p 2 -count=1 ./internal/workflowimage ./internal/tasks ./internal/daemon -run 'PublishChecked|OpenWorkflowImages|BuildTasks'` fails on the missing entry points.
- [ ] Thread the per-call check through `Registry.publish` and `Store.publishLocked`. Existing `Publish`, direct store publication and archive import use nil. Immediately after successful `workflowarchive.PrepareSource`, call a non-nil check before any write or duplicate path. Use those captured files, entries and role for the rest of publication. No mutable global callback. Keep the existing lock, pre-publication tag snapshot, rollback and `Registry.published` after unlock. Task 1's check needs neither catalog nor image lock. No transaction or acquired SQL connection may span this call.
- [ ] In `OpenWorkflowImages` use the engine's database, clock and logger. Move the startup sequence from `buildTasks` in order — `Reconcile`, `SetWorkflowResolver` splitting at the last colon and calling local `Store.Resolve`, then `FollowQueueWorkflows(ctx, "")`. Retain each warning and continue. Install the former `registry.Ctx.FollowQueueWorkflows` behavior as `OnPublished` using a background context, the published name and warning-only handling. Preserve startup with no module API listening.
- [ ] Provide typed access to `Validate`, checked publication, `Import`, `Remove`, `List`, `Inspect`, `Tags`, `Export`, `FilePath` and `ContentDir` using the existing registry and store methods. Use the engine clock for publication and import. Alias the manifest, listing and three image-specific sentinels (`ErrNotFound`, `ErrVersionPublished`, `ErrInUse`) with workflow-specific names in `tasks`. Use the shared `workflowarchive` errors for the rest. Leave removal checks against queue bindings and tasks, including closed tasks, inside the existing local transaction.
- [ ] Set `taskParts.workflowImages` to the returned `*tasks.WorkflowImages`. Pass it directly to the preparer and supervisor in place of `tk.workflowImages.Store`. Remove the daemon's production import of `workflowimage`. Keep the old core operator handlers working through Task 6.
- [ ] GREEN — rerun the focus, then `go test -race -p 2 -count=1 ./internal/workflowimage ./internal/tasks ./internal/daemon -run 'Publish|WorkflowImages|FollowQueueWorkflows|BuildTasks|RemoveInUse'`. Run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary` and inspect the deletion of just `internal/daemon -> internal/workflowimage` relative to Task 4. Run the boundary tests again without flags.
- [ ] Commit `Open workflow images in the task service and check sources before publication`.

### Task 6: Implement workflow commands, jobs and archives in Tasks

**Files:** Create `internal/modules/tasks/{workflow_image,workflow_build,workflow_archive,workflow_types,workflow_image_test,workflow_build_test,workflow_archive_test}.go`. Modify `internal/modules/tasks/module.go`, `internal/daemon/tasks_module.go`, `internal/moduleapi/moduleapitest/moduleapitest.go` and `internal/commands/images_types.go`. Place the shared `ManifestRole` in `internal/modproto`. Use `internal/commands/{workflow_image,workflows_types,operations}.go` and `internal/api/workflow_archive.go` as parity references until Task 7.

**Interfaces:** Add `WorkflowImages *tasks.WorkflowImages` and `BaseDir string` to `tasksmodule.Config`. Bind the concrete client after token issuance and before serving. Keep `modkit.Core` unchanged.

```go
func (m *Module) BindWorkflowImages(ctx context.Context, core *modkit.Client)
func (m *Module) StopWorkflowImages()
func (m *Module) workflowCommands() []modkit.Command
func (m *Module) workflowArchiveRoutes(mux *http.ServeMux)
```

- [ ] Factor the Unix listener and minting in `moduleapitest.NewCore` into a reusable test helper taking `moduleapi.Config` and `modulehost.Identity` and returning `*modkit.Client`. Preserve existing callers. Use one isolated database, catalog, runner and client per fixture. Grant only the fixture identity both additional permissions here. Add the five commands and two handlers to a test module before building its handler. Leave production registration, `TasksIdentity` and manifest permissions untouched.
- [ ] Write `TestWorkflowCommands` using `call` and `mustCall`. Check unavailable dependencies, paths and selectors, trimmed both/neither errors before operation creation, bad Store selectors during a running operation, parse errors and validation failures with details. Check valid and invalid validation results without writes, empty arrays, defaults, inspect by digest and tag, role text, duplicates, version conflicts, removal in use and last-tag deletion. Lose a Store lease during capture and assert neither success nor writes. Hold a refresh until the callback and tag lookup finish.
- [ ] Write `TestWorkflowBuildLifecycle` with barriers around source acquisition and finish. Assert initial running replies even on immediate completion, persisted title, initiator and one parameter, literal log lines including invalid entries, success with `created:false`, and the original HTTP failure status, message and details for waiters. Cancel a waiting request, release the job and verify success through the runner's store. Check detached failure too.
- [ ] In `TestWorkflowBuildShutdown` race admission against stop, revoke while waiting for a source, and end the opening stream before finish replies. Cover panic, append failure, failed persistence and a lost finish acknowledgement. Require one outcome at most, masked infrastructure errors, no blocked senders, released sources and operation bodies and no workers accessing a closed database. Test a panic with a controlled failing dependency or the job function directly. Block import and removal while stopping the server. Assert the database stays open until both handlers return, even after an unexpected loss of the listener.
- [ ] In `TestWorkflowArchives` check gzip headers and bytes, known length at the limit, unknown and oversized lengths, malformed content, digest mismatch, invalid workflow details, missing tag, duplicate import, followed queue movement, staging failure and cleanup. Exercise the real gateway and socket separately in Task 7.
- [ ] RED — `go test -count=1 ./internal/modules/tasks -run 'WorkflowCommands|WorkflowBuild|WorkflowArchives'` fails on missing module support.
- [ ] Implement the five visible declarations using `modkit.WithResult` and the existing arguments, help, summaries and routes verbatim, including `operationStartArgs` semantics. Preserve `WorkflowImageValidation`, `modproto.OperationStarted`, `WorkflowImageList`, `WorkflowImageManifest`, `WorkflowImageRemoveResult` and nested component names, field order, tags, descriptions, JSON conversion and non-null lists. Share one named `modproto.ManifestRole` with the core image commands via a Go alias. Keep schedule types in core. Return `errUnavailable` for missing service dependencies.
- [ ] Use the shared parser and Task 5's image service. Convert public Store `*modkit.CoreError` fields explicitly to `modkit.Error` and preserve workflow status, code, message and validation details. Route unexpected command errors through `m.answer`. Resolve selectors with `OpenWorkflowSource`, immediately defer close and confirm after validation before accepting its result. For builds use `Check` in the publication callback, retaining the lease through queue follow and tag reads. Local paths bypass the Store. Verify job cancellation before publication for either source.
- [ ] After target validation admit a job under a short mutex that excludes stop and increments a wait group before opening. Use the module context for `OpenOperation` with kind `workflow.build`. Balance failed opens and transfer ownership of successful opens to one goroutine. Resolve the selector there. Return `lease.Started` by default. For `wait:true` select the request context or a buffered one-result channel. A disconnected waiter never cancels a build or blocks delivery.
- [ ] Cancel capture on module shutdown or operation lease loss. Forward the old parse, validation, invalid-item and publication lines with `Append`. Handle append errors. Recover panics in the job, release both leases on every exit and unblock waiters even on infrastructure failure. Finish once with `modproto.WorkflowImageBuildResult` or `OperationFailure`. Preserve public failure code and message, ordinary `build_failed` and panic `internal` handling. Keep the original error for the waiter, including details. Give `Finish` the module context independent of opening EOF. Require its confirmed terminal reply before returning success or a reported build failure. Mask ambiguous or failed acknowledgements and never retry. Let core own interruption, persistence, events and log limits.
- [ ] Port export and import with `modkit.WriteOK` and `modkit.WriteError`, preserving archive-specific codes and details. Stage export under the base directory, check seek before setting gzip and attachment headers and remove the temporary file on every exit. Require a known upload length at most `64 << 20`, retain `http.MaxBytesReader`, stage under `workflow-image-imports` and reuse registry digest verification, cleanup, tag lookup and duplicate semantics.
- [ ] In `startTasksModule` pass the same image service and `proc.paths.Base`, bind the minted client with `sctx` before `modkit.Serve` and drain jobs on stop, failed startup and unexpected server return. Use the same admission barrier for synchronous image handlers using shared state, including archive imports and removal. Close admission before waiting and cancel before draining. Use the start callback context from `modkit.Serve` to begin draining on server loss. The HTTP shutdown must be able to close stalled connections while workers drain. Retain the host's token revocation, server watcher and shutdown ordering. No worker survives database close.
- [ ] GREEN — rerun the focus and `go test -race -p 2 -count=1 ./internal/modules/tasks ./internal/daemon -run 'Workflow|Embedded|RunShutdownOrder|ModuleOperation'`. Run `go test -p 2 -count=1 ./internal/modkit ./internal/modules/tasks ./internal/commands`. Verify old registrations and snapshots still pass.
- [ ] Commit `Implement workflow image commands and archive handlers in Tasks`.

### Task 7: Switch workflow ownership and verify the combined operator contract

**Files:** Modify `internal/modules/tasks/{commands,module,tools,manifest_test,manifest_cli_test,manifest_mail_test,stream_test,services_test,bench_test}.go`, `internal/moduleapi/moduleapitest/moduleapitest.go`, `internal/daemon/{phases,tasks_module}.go`, `internal/registry/registry.go`, `internal/compose/plan_queues.go`, `internal/api/{server,workflow_archive_test}.go`, `internal/commands/{daemon,workflows_types}.go`. Delete `internal/commands/workflow_image.go` and `internal/api/workflow_archive.go`. Update `internal/commands/{tasks_module,tasks_workflow,tasks_responses_golden,tasks_openapi,openapi_validate,image,workflow_image,workflows_golden,role,operations,compose_sources,metrics}_test.go`, `internal/metrics/service_bench_test.go`, `internal/cli/cli_test.go` and `cmd/tariboy/modules_test.go`. Add gateway integration coverage in `internal/daemon/tasks_workflow_image_test.go`. Regenerate `internal/modules/tasks/testdata/boundary.json`.

**Interfaces:** Make this a single ownership change. Add `tasksmodule.OperatorDeadlines() map[string]modproto.OperatorDeadline` for Task 3. Pin the seven patterns below. Both raw routes have `Stream: false`.

| Owner in Tasks | Method and path | Deadline |
| --- | --- | --- |
| `workflow.validate` | `POST /api/workflow-images/validate` | Caller |
| `workflow.build` | `POST /api/workflow-images/build` | Wait |
| `workflow.ls` | `GET /api/workflow-images` | Caller |
| `workflow.inspect` | `GET /api/workflow-images/{name}/{tag}` | Caller |
| `workflow.rm` | `DELETE /api/workflow-images/{name}/{tag}` | Caller |
| Export | `GET /api/workflow-images/{name}/{tag}/export` | Caller |
| Import | `POST /api/workflow-image-imports` | Caller |

- [ ] Change `TestWorkflowImageCommandsRegisteredWithRoutes` to assert the five HTTP verbs are absent from bare core, present exactly once in the combined surface and owned by Tasks. Keep the two core groups and local version verbs. Pin 63 commands, exactly the five visible workflow verbs, unchanged secret and env bounds, existing hooks, agent routes and stream, two additional raw routes and the exact permission list including `operations.write` and `stores.workflows.read`. Assert the deadline map matches the manifest's seven patterns exactly.
- [ ] With an isolated daemon and real Unix connections test path and Store builds, the running and waited replies, operation reads and log, queue movement on build and archive import and archived bytes and headers. Exercise slow upload and staging, missing length, cancellation, query-token refusal at the guarded listener, credential stripping and embedded server loss. Require module-unavailable responses without a fallback core route. With a build waiting on Store contention, stop the daemon and assert prompt release and durable interruption. Keep embedded Tasks available with disk modules disabled.
- [ ] Use Task 4's decorated real manifest for `TestRunValidateExitsNonZeroWhenInvalid`. Add CLI socket cases for a relative path, unchanged selector, follow, detach, JSON, stderr logs and build failure. Keep image validation, offline version, help, `ttasks` and generated command reference tests.
- [ ] RED — `go test -p 2 -count=1 ./internal/modules/tasks ./internal/commands ./internal/daemon ./internal/cli ./cmd/tariboy -run 'Manifest|WorkflowImage|WorkflowBuild|RunValidate|CommandsDoc'` fails on old ownership and missing declarations.
- [ ] Append `m.workflowCommands()` to the 58 task commands. Register `workflowArchiveRoutes` in `m.routes`, add both declarations to `rawRoutes` and activate the two permissions in the manifest and `moduleapitest.TasksIdentity`. Replace Task 6's temporary fixture grants and registration with the production path. Return a fresh deadline map. Set `manifest.OperatorDeadlines = tasksmodule.OperatorDeadlines()` after successful `modulehost.ManifestOf` and before `AddEmbedded` in the daemon and before `Activate` in trusted gateway fixtures. Keep existing agent and WebSocket authentication.
- [ ] Remove the five core registrations, the two archive reservations in `Server.rawRoutes` and their old implementations. Leave the schedule DTOs and conversion in core, keeping shared operation types and Task 4's CLI decorator. Seed `RegisterGroup("workflow", "Build and inspect workflow images")` in the bare registry fixtures in Tasks services and benchmarks, metrics benchmarks and command metrics tests. Avoid duplicate groups when using `BuildRegistry`.
- [ ] Remove `registry.TaskControl`, `Ctx.Tasks`, its follow callback and the corresponding daemon context assignment. Update stale comments. Retire the blocking `internal/stores/workflows.go` wrapper after moving its remaining tests in `internal/stores/workflows_test.go` to the context API. Use `tasksmodule.Control` in `workflowStub` and `claimingStub`, pass the stub to `tasksServer` explicitly from the golden and typed fixtures, including the import target, and adjust `taskWorkflowTypedCalls`. Keep the separate `Tasks` dependencies of `Preparer` and `GoalSetter`.
- [ ] Extend the test setup around `tasksModuleGateway` to serve a real module with Task 6's Unix client. Share the fixture's base, service, catalog, runner, store and operator context across the gateway and core. Use one fixture per scenario, including `composeSourcesDaemon` and the queue-follow test. Keep `cmdHandler` for core calls and move workflow calls to the gateway. Use `taskCaller` and `decodeInto` for typed assertions, including validation details. Unwrap waited `operation.workflow_result` only where the existing tests compare build payloads. Keep the asynchronous log test asynchronous. Ensure the default inspect tag becomes `latest` before constructing a path.
- [ ] Move `workflowsTypedCalls` into `typedModuleCallSets["workflows"]` returning the combined HTTP handler and the existing call sequence including operation and schedule reads. Retain the full golden corpus. Change `internal/api/workflow_archive_test.go` to `package api_test` so it can import the gateway without a cycle. Adapt `workflowArchiveServer` to use the gateway and preserve source and destination isolation. Verify all seven routes function through production registration without test-only manifest changes.
- [ ] GREEN — rerun the focus. Run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary` and inspect the four deletions — API to workflowimage, commands to workflowimage and workflowfile, registry to tasks. Require **18 family imports, 6 core imports, 0 SQL crossings**. The remaining commands import of tasks for mail belongs to PR 6c.3. Never use `-grow-boundary`.
- [ ] Run the following checks and require unchanged operator OpenAPI, generated UI types, response and CLI goldens and command reference. Fix mismatches at their source. The module API snapshot may differ only by Task 1's additions.

```sh
go test -count=1 ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross|ContractDependencies|IdentityMatchesManifest|ServiceOpenAPISnapshot'
go test -count=1 ./internal/commands -run 'OpenAPISnapshot|TypedResponsesMatchOpenAPI|HTTPCommandsDeclareResultSchema|CommandsReturnNoRawMaps|ResponsesMatchGolden|Workflow|ComposeUp|BuildLocal'
go test -race -p 2 -count=1 ./internal/daemon ./internal/modules/tasks ./internal/commands ./internal/api -run 'WorkflowImage|WorkflowBuild|WorkflowArchive|RunShutdownOrder|Embedded'
go test -p 2 -count=1 ./internal/api ./internal/commands ./internal/compose ./internal/daemon ./internal/registry ./internal/metrics ./internal/modules/tasks ./internal/cli ./internal/taskcli ./cmd/tariboy
git diff --exit-code "$(git merge-base origin/main HEAD)" -- internal/commands/testdata internal/taskcli/testdata ui/src/lib/api-types.generated.ts docs/docs/reference/commands.md
```

- [ ] Commit `Serve workflow image commands and archives through the Tasks gateway`.

### Task 8: Document the new owners and verify the assembled system

**Files:** Update `docs/docs/architecture/{modules,state-model}.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx`, `docs/docs/workflow-images.mdx` and `docs/superpowers/plans/2026-12-11-tasks-module-continuation.md`. Production changes require returning to the owning task.

- [ ] Check the measured boundary, permissions, route declarations and runtime call sites against the documentation at `65db9412`. Locate the stale claim that import never moves a queue binding. Confirm the pre-existing `Registry.Import` notification, then cite the new integration test for tag-following queues and pinned tasks.
- [ ] Document the seven routes, the offline CLI, both bundled permissions, the two Store POST contracts and ID ownership, the retry condition, release ordering, operation acknowledgement and host-only deadlines. Distinguish cancellation of the operator request from daemon shutdown. Preserve the existing user examples and operator command reference. Record measured boundary counts in the roadmap.
- [ ] Run `go test -count=1 ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross|ContractDependencies|IdentityMatchesManifest'` and `git diff --exit-code 65db9412 -- internal/commands/testdata ui/src/lib/api-types.generated.ts docs/docs/reference/commands.md`. Compare parsed module snapshots for unchanged prior paths and components and exactly two added paths. Check the original response goldens in their entirety.
- [ ] Inspect and commit `Document workflow image ownership and Store source lifetime`. The controller runs the following aggregate gates with isolated directories, in sequence. Check that both version commands report `internal/version.Version`. Run `make full-check` if E2E scripts, desktop or packaging also changed.

```sh
. "$HOME/.cargo/env"
make check
make workflow-e2e
make compose-e2e
./bin/tariboy version
./bin/tariboy --version
```

- [ ] The controller reviews `git diff --check 65db9412..HEAD`, the full branch diff, clean status and linear history. Get independent whole-branch review. Resolve findings, repeat affected checks, push the reviewed branch and verify both CI jobs for that head. Rebase-merge the PR, fast-forward and push local `main`, compare its commit and tree with the remote, then plan PR 6c.3.
