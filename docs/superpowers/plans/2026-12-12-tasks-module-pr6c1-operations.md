# Tasks Module PR 6c.1: Module Operation Writes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give bundled protocol 2 modules a tested way to create, log and finish their own workflow build operations while current operator commands continue to run in core.

**Architecture:** The existing runner owns persistence, events, log files and interruption. A held HTTP response ties one active operation to one module token lifetime. Separate short requests submit log lines and a single outcome to the runner callback.

**Tech Stack:** Go 1.26, net/http over Unix sockets, SQLite/WAL, existing module OpenAPI generator and Go tests. No new dependencies.

**Spec:** [PR 6c.1 design](../specs/2026-12-12-tasks-module-pr6c1-operations-design.md), [Stage 2 design](../specs/2026-12-08-tasks-module-design.md) and [programme roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Start `tasks-module-operations` from fresh `origin/main` containing [merged #384](https://github.com/alekzonder/tariboy/pull/384). Check `git status -sb` and the base before editing. Preserve unrelated work, linear history and the current version. No attribution trailers.
- Read `AGENTS.md`, `README.md`, `CLAUDE.md`, `docs/docs/development.mdx`, `docs/docs/architecture/{index,state-model,modules}.mdx`, `docs/docs/modules/index.mdx`, `docs/docs/security-controls.mdx` and the API sections of `docs/docs/architecture/web-ui.mdx`. Follow all additional matching routing rows.
- Isolate every daemon and agent with separate temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and a private socket or isolated listener. Never use live state or port 9990. Use `storetest`, `testutil.ShortDir`, `testutil.WaitFor` and channel barriers. Parallelize independent tests.
- Keep 19 family imports / 11 core imports / 0 SQL crossings. No new import exemptions, database changes or calls across a transaction or held writer. Only the module API snapshot grows.
- Leave the Tasks manifest, `moduleapitest.TasksIdentity`, `modkit.Core`, operator routes, CLI, Compose, gateway deadlines, browser authentication and all goldens unchanged. PR 6c.2 activates the permission and moves workflow builds, archive routes and Store access. PR 6c.3 owns composition. PR 7 owns the process and database.
- Work sequentially. Run each focused RED before production edits and rerun it GREEN before the package gate. Stage only the named changes, inspect the complete staged diff and run `git diff --cached --check` before each commit. Obtain independent spec and quality review and resolve Critical and Important findings before the next task.

## Review Focus

1. A restarted module with the same name must lose access to every earlier operation. Tasks 2 and 3 cover concurrent revocation and ownership.
2. Losing the opening reply must release the row. Losing a finish reply after acceptance must preserve the outcome. Task 3 tests both sides of that boundary.
3. SQLite can refuse a finish after the callback returns. Task 3 requires a matching stored terminal row and checks startup recovery.
4. An incomplete first envelope must time out, a quiet build may run longer, and lease EOF must leave a pending finish reply readable. Task 4 separates those lifetimes.
5. Listener failure may leave the parent context live. Task 5 checks prompt API drain, durable interruption and unchanged shutdown order.

---

## File structure

| Task | Owner | Deliverable |
| --- | --- | --- |
| 1 | `internal/modproto`, `internal/operations`, `internal/commands` | One wire representation and one record conversion |
| 2 | `internal/core/modulehost`, `internal/modproto` | Per-start lifetime and bundled permission |
| 3 | `internal/moduleapi`, `internal/api`, `internal/operations` | Three authenticated POST routes, interruption and additive snapshot |
| 4 | `internal/modkit` | An operation lease on the concrete Unix client |
| 5 | `internal/daemon`, `docs/docs` | Shared runner, shutdown signal, current documentation and integrated verification |

### Task 1: Share the operation wire types and record conversion

**Files:** Create `internal/modproto/operations.go`, `internal/operations/view.go` and `internal/operations/view_test.go`. Modify `internal/commands/{operations,operations_types,images_types,workflows_types}.go`.

**Interfaces:** Move `OperationStarted`, `Operation`, `WorkflowImageBuildResult`, `ImageBuildResult` and `ImageBuilt` verbatim to `modproto`. Export `func View(rec Record) modproto.Operation` from `operations`.

- [ ] Write `TestOperationView` for running, succeeded, failed and interrupted records. Assert IDs, times, titles, initiators, params and errors. Marshal the result branches and check the wire values.

```go
// Workflow case with an empty tag array and an existing publication.
rec := Record{Kind: "workflow.build", Result: json.RawMessage(`{"name":"w","version":"1","digest":"d","tags":[],"created":false}`)}
op := View(rec)
if op.ImageResult != nil || op.WorkflowResult == nil || op.WorkflowResult.Tags == nil || op.WorkflowResult.Created {
    t.Fatalf("workflow result = %+v", op)
}
```

- [ ] Also assert `image.build` preserves an explicit zero through `Layers *int` and multiple entries in `images`. Empty or malformed stored JSON and an unknown kind leave both result pointers nil.
- [ ] RED — `go test ./internal/operations -run TestOperationView -count=1` fails on missing `View`.
- [ ] Move the five declarations with names, order and tags intact. Keep Go aliases at their original sites and leave `OperationList` and `OperationLog` in commands. Keep `modproto` standard-library only.
- [ ] Move `operationFrom` to `operations.View`. Replace its four uses in start, wait, list and get. Preserve `Handle.Wait`, failure unwrapping, result reread and the initial running response.
- [ ] GREEN — run the focused test and `go test -p 2 -count=1 ./internal/modproto ./internal/operations ./internal/commands ./internal/compose`. Require the operator OpenAPI, typed calls, workflow goldens and CLI build tests to pass without regeneration.
- [ ] Commit `Share operation response types and record conversion`.

### Task 2: Bind privileged operation access to a token lifetime

**Files:** Modify `internal/modproto/consts.go` and `internal/core/modulehost/{tokens,manifest_v2,permissions,tokens_test,embedded_test,permissions_test}.go`.

**Interfaces:** Add `modproto.PermOperationsWrite = "operations.write"` and `func (id Identity) Lifetime() <-chan struct{}`. Retain the current signatures of `TokenRegistry.Mint`, `Resolve` and `Revoke`.

- [ ] Add `TestOperationTokenLifetime`. Mint twice with the same name, including minting from a resolved identity. Assert repeated resolve returns the same non-nil channel, each mint has a different channel, and concurrent duplicate revokes close only the first. Its token stops resolving and the second stays live.
- [ ] Extend `TestCheckPermissionsRejectsPrivilegedFieldsOfExternalModules` with `operations.write`. Validate a protocol 2 `specModule(t)` with that permission. Require acceptance when bundled and `403 permission_denied` naming the permission on external install.
- [ ] RED — `go test ./internal/core/modulehost -run 'OperationTokenLifetime|CheckPermissionsRejectsPrivileged' -count=1` fails on the missing accessor or permission.
- [ ] In `tokens.go` set a fresh private `chan struct{}` on the registry copy on every mint. Under the existing write lock delete and close only a present token on revoke. Expose only its receive end. In `TestEmbeddedModuleServesThroughTheHost` assert the new lifetime is live, then compare the remaining fields as strictly as before.
- [ ] Extend `knownPermissions` and the privileged switch in `CheckPermissions` using `permissionDenied`. Do not grant the permission to a shipped manifest.
- [ ] GREEN — rerun the focus and `go test -race -p 2 -count=1 ./internal/core/modulehost ./internal/modproto ./internal/modules/tasks -run 'Token|Permission|Embedded|IdentityMatchesManifest'`. Run `go test -p 2 -count=1 ./internal/core/modulehost ./internal/modproto`.
- [ ] Commit `Scope operation write permission to bundled module lifetimes`.

### Task 3: Implement operation leases on the module API

**Files:** Extend `internal/modproto/operations.go`. Modify `internal/moduleapi/{api,api_test}.go`, create `internal/moduleapi/{operations,operations_test}.go`, generate `internal/moduleapi/testdata/openapi.json`. Modify `internal/operations/{runner,operations_test}.go` and `internal/api/{server,accesslog_test}.go`.

**Interfaces:** Add `moduleapi.Config.Operations *operations.Runner`, `func (a *API) StopOperations()` and `operations.ErrInterrupted`. Use Tasks 1 and 2. Add the following named wire types in `modproto`.

```go
type OperationCreateRequest struct {
    Kind      string `json:"kind"`
    Initiator string `json:"initiator,omitempty"`
    Path      string `json:"path,omitempty"`
    Source    string `json:"source,omitempty"`
}
type OperationAppendRequest struct { Line string `json:"line"` }
type OperationAppendResponse struct { ID int64 `json:"id"` }
type OperationFailure struct {
    Code    string `json:"code"`
    Message string `json:"message"`
}
type OperationFinishRequest struct {
    WorkflowResult *WorkflowImageBuildResult `json:"workflow_result,omitempty"`
    Failure        *OperationFailure         `json:"failure,omitempty"`
}
```

| POST path below `/api/module/v1/` | Operation ID | Handler | Request → result |
| --- | --- | --- | --- |
| `operations` | `operations.create` | `postOperation` | `OperationCreateRequest` → `OperationStarted` |
| `operations/{id}/log` | `operations.log` | `postOperationLog` | `OperationAppendRequest` → `OperationAppendResponse` |
| `operations/{id}/finish` | `operations.finish` | `postOperationFinish` | `OperationFinishRequest` → `OperationStarted` |

- [ ] Extend `TestEveryRouteHasPermission` with all three entries. In `TestOperationAuth` exercise each via `call`. Missing, revoked or query-only tokens give 401. Protocol 1, missing permission and synthetic non-bundled identities give 403. A permitted caller without a configured runner gets `503 unavailable`. Exercise both supported token headers.
- [ ] Write `TestOperationPayloads`. Reject absent, empty, null, malformed, unknown or trailing JSON, injected IDs, owner, title, status, params, timestamps, `image.build`, missing or conflicting targets, malformed IDs and missing lines. Test declared and chunked bodies at 1 MiB and 1 MiB + 1 byte, including excess whitespace after valid JSON. Require 400 for bad input, 413 above the limit, no row on invalid create and no mutation on invalid log or finish.
- [ ] Reject both or neither outcome, null nested values, unknown fields, missing or blank name/version/digest, absent or null tags, missing or null `created`, malformed tag elements and empty failure code or message. Accept `tags: []` and `created: false`. Use the real store and runner, a synthetic bundled identity and isolated HTTP sockets for successful opens.
- [ ] Add `TestOperationLease` for both target forms, immediate running reply, writable database while held, literal `100% %s` log text, runner first/last lines on short logs, log events and one terminal hint. Assert the authentication token is absent from reply payloads, errors, stored rows, logs and event data. Assert success and reported failure each return HTTP 200 with the matching stored operation. Verify a foreign token, a new lifetime of the same name, a core-created ID and a finished ID can neither log nor finish.
- [ ] In `TestOperationBeforeStart` stall an authenticated body, revoke or stop before the last byte, then release it. Require no row on an already revoked lifetime or stopped API. Cancellation before creation may leave no row. In `TestOperationBlockedIO` use a real Unix client that stalls a body or stops reading a large opening or finish reply. Require shutdown within the ten-second budget and a durable outcome once finish was accepted. In the access log tests verify slow successful opens produce access records without slow warnings and 5xx still warn.
- [ ] Add `TestOperationLeaseLoss` for cancellation after creation but before the opening response is read, encode/flush failure, close during a quiet build and token revocation. Require a failed row and released senders. Add `TestOperationFinishRace` using coordinated simultaneous log and finish requests. Require one accepted finish, no writes past the terminal line and no stuck requests. Drop the finish client after acceptance by blocking persistence with the test writer and observing callback exit, then release the writer and verify the outcome.
- [ ] In `TestOperationFinishPersistence` use a SQLite trigger rejecting the final UPDATE. Assert masked 500, no false acknowledgement or resubmission, remove the trigger and require `MarkInterrupted` to recover the running row. Exercise a missing or mismatched row too. In `TestRunnerExplicitInterruption` return the sentinel while the runner parent is live and assert `interrupted` plus the existing code and message. In `TestStatusWriterFlushError` require a failing underlying flush to reach the controller.
- [ ] RED — `go test -p 2 -count=1 ./internal/api ./internal/operations ./internal/moduleapi -run 'Operation|EveryRouteHasPermission|ExplicitInterruption|StatusWriterFlushError'` fails on missing types, permissions or behavior.
- [ ] Extend the interruption branch of `Runner.run` to recognize `errors.Is(err, ErrInterrupted)` alongside runner cancellation. Preserve existing panic handling, log truncation, event publication and core success behavior. Have `(*statusWriter).FlushError() error` delegate to `http.NewResponseController(w.ResponseWriter).Flush()` and preserve `http.Flusher`.
- [ ] Register the routes in `api.go` with `PermOperationsWrite` and the listed methods on `*API`, each taking `(w http.ResponseWriter, r *http.Request, id modulehost.Identity)` and returning nothing. Require `id.Bundled` as well as normal protocol and permission checks. Return 503 for an absent runner or an API already stopping. Use fixed, credential-free errors throughout.
- [ ] In `operations.go` limit the entire body with `http.MaxBytesReader` and `maxBodyBytes`, handle declared oversize and `*http.MaxBytesError` as `413 too_large`. Require exactly one object with strict field decoding and EOF. Check presence and nulls explicitly where Go zero values would hide them, especially `created`. Use fixed `400 bad_json` for malformed input and `400 bad_request` for invalid fields. Keep this policy local to these routes.
- [ ] Scope server read and write deadlines to the three operation handlers. Give body reads and response writes four seconds each via `http.ResponseController`. Clear the opening write deadline after the successful flush. Keep quiet leases alive. Allow test recorders without deadline support. Recheck lifetime, request cancellation and API stop just before starting after decoding. Mark only successful opening POSTs as long-lived in the access log.
- [ ] Build `operations.Spec` with exact kind `workflow.build`, unmodified initiator and exactly one trimmed, nonempty target. Derive `workflow build <target>` and the single-entry params map. Treat the target as metadata. Parse path IDs as positive int64 values. Return the same `404 not_found` for a missing, closed or foreign lease without consulting stored IDs for authority.
- [ ] Initialize a mutex-protected active map keyed by ID and an idempotent API stop signal in `New`. Each entry holds the token lifetime, handle, unbuffered command channel and callback completion channel. Construct the channels before `Runner.Start`, assign the returned handle before publishing, and remove the entry on exit. Never hold the map lock during I/O, dispatch or waits.
- [ ] In the open handler derive a cancellable lease from the request, start the callback, register the lease and encode a single newline-terminated `{ok:true,result:OperationStarted}` from `operations.View(h.Record)`. Check both encoder and controller flush errors. Keep the initial write bounded so a client that never reads a large reply cannot hold shutdown. Cancel on either failure without writing a second envelope. Wait for the handle through cleanup and persistence, including on disconnect.
- [ ] In the callback select runner cancellation or API stop for interruption, revocation or lease loss for a fixed module failure, and commands for work. Recheck lifetime and stop signals at acceptance. Defer closing the completion channel even on panic. Let senders select completion or request cancellation while dispatching. Use a buffered one-shot acknowledgement per command. Once a command has been received, prefer its acknowledgement over a simultaneously closed completion channel so an accepted finish cannot be mistaken for a rejection. A log acknowledges after `log.Printf("%s", line)`. One accepted finish returns the typed result or `operations.Failure{Code: f.Code, Message: f.Message}` to the runner.
- [ ] Have finish wait for the accepted handle independently of the opening response. A disconnected submitter may stop waiting. Persist the outcome regardless. After `Handle.Wait`, distinguish a reported build failure from infrastructure errors and require `Store().Get(id)` to return the matching terminal row and result or failure. Mask missing, stale or failed persistence via `api.WriteError`. Return the reread row through `operations.View`. Never call `Store.Finish` from a handler.
- [ ] GREEN — rerun the focus. Generate with `go test ./internal/moduleapi -run '^TestModuleOpenAPISnapshot$' -update-module-openapi`. Inspect the diff for exactly three additional paths, their permissions and the referenced schemas. Run `go test -race -p 2 -count=1 ./internal/api ./internal/operations ./internal/moduleapi`.
- [ ] Commit `Serve token-owned operation writes through the existing runner`.

### Task 4: Hold the opening response in the Go SDK

**Files:** Create `internal/modkit/operations.go` and `internal/modkit/operations_test.go`. Reuse `callTimeout`, `decodeCoreError`, `transportError` and the Unix transport in `internal/modkit/client.go`. Use `serveUnix` from `internal/modkit/client_test.go`.

**Interfaces:** Use Task 3's routes and types. Add these methods to the concrete client and lease. Expose `Started modproto.OperationStarted` as the initial view. Keep the ID used to form URLs private and fixed.

```go
func (c *Client) OpenOperation(ctx context.Context, req modproto.OperationCreateRequest) (*OperationLease, error)
func (l *OperationLease) Done() <-chan struct{}
func (l *OperationLease) Close() error
func (l *OperationLease) Append(ctx context.Context, line string) error
func (l *OperationLease) Finish(ctx context.Context, req modproto.OperationFinishRequest) (modproto.OperationStarted, error)
```

- [ ] Write `TestOperationClientUnix` with `serveUnix`, the real API, runner and bundled test token. Assert `OpenOperation` returns the running envelope while the connection stays open, append and finish succeed on separate connections, and the stored row agrees with the reply. Repeat for failure, revoke, explicit close and module cancellation. Defer close in a panicking caller, recover in the test and require release.
- [ ] Write `TestOperationClientDeadline` using `testing/synctest` with a context-aware fake round tripper and in-memory body. Hold headers or send only part of the JSON. Both cases must end at 30 seconds. Deliver a valid first reply, advance fake time past 30 seconds and prove the lease stays open without log traffic. End the lease before delivering the finish response and assert that finish still succeeds.
- [ ] Write `TestOperationClientProtocol` for malformed or missing envelopes, wrong kind, invalid or mismatched ID, non-running opening status, mismatched terminal status, non-2xx errors, redirects and ambiguous transport loss. Assert exactly one request per call, no credentials in URLs or payloads and no forwarded operator headers. Verify close is safe twice and body readers terminate.
- [ ] RED — `go test ./internal/modkit -run OperationClient -count=1` fails on missing methods.
- [ ] In `operations.go` make a single JSON POST on the existing Unix transport for each operation request. Use the fixed core URL, bearer and JSON headers only. Avoid redirect following and retries. Reuse the bounded error decoder and classify transport failures consistently. Keep ordinary SDK calls unchanged.
- [ ] Derive the opening request from the module lifetime. Start a stoppable `callTimeout` timer before dialing. Decode and validate the first complete running envelope and check the requested kind, positive ID and running status before stopping it. If timeout wins, cancel and close, including while reading an incomplete body. Do not wait for EOF on a successful open. Never bind this lease to a future operator's wait context.
- [ ] Monitor the remaining body, including decoder-buffered bytes and allowing the newline, for EOF, unexpected data or read failure. Cancel and close exactly once on all exits. A deferred `Close` must unblock the monitor and `Done` must signal release. No idle timeout or heartbeat.
- [ ] Give append and finish independent `context.WithTimeout(ctx, callTimeout)` requests, validate the acknowledgement against the original ID and expected outcome, and close their bodies. Do not derive finish from the opening stream or treat EOF on that stream as an acknowledgement.
- [ ] GREEN — rerun the focus and `go test -race -p 2 -count=1 ./internal/modkit ./internal/moduleapi`. Require the SDK import guard and ordinary-call tests to pass unchanged.
- [ ] Commit `Add a held operation response to the module client`.

### Task 5: Wire the daemon, verify shutdown and document the capability

**Files:** Modify `internal/daemon/{modules,phases,module_ai_wiring_test,module_shutdown_test}.go`. Use `internal/daemon/{module_helper_test,lifecycle_test}.go` as fixture references. Update `docs/docs/architecture/{modules,state-model,index}.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx` and the [roadmap](2026-12-11-tasks-module-continuation.md).

**Interfaces:** Pass the runner from `buildManager` to `newModuleAPI(c *coreParts, pl *moduleHostParts, mods *moduleParts, runtime moduleapi.RuntimeFunc, focus moduleapi.Focus, runner *operations.Runner, log *slog.Logger) *moduleapi.API`. Store the concrete API on `moduleParts.api` so the existing `stopAPI` closure can call Task 3's `StopOperations()`.

- [ ] Write `TestModuleOperationDaemon` using `writeBundledFakeModule` with a copy of `fakeModuleManifest` declaring only `operations.write` in its permissions. Use a short isolated base/runtime, `storetest.Seed`, `startDaemon`, `Options.exeDir` and the fixture's owner-only token file. Wait for readiness and the fake ping. Never print the token. Use Task 4's client on the Unix socket. Assert operator GET and log reads see the same ID, running state, appended line and finished result.
- [ ] Write `TestModuleOperationShutdown` with another lease still open. Cover parent cancellation and a simulated web listener failure via `serveHook` after readiness while the parent remains live. Assert prompt lease release before the 10-second API shutdown timeout, the original listener error, and persisted `interrupted` after reopening the isolated database. Check a previously completed row remains intact. Keep `TestRunShutdownOrder` and `TestStopAPIServersEndsModuleLongPoll` passing.
- [ ] RED — `go test -count=1 ./internal/daemon -run 'TestModuleOperation'` fails with the unwired runner's 503. Recheck shutdown after wiring and before adding the stop signal.
- [ ] Pass the existing `operationRunner` to the new signature and set `Config.Operations`. Adjust the two existing direct callers in `module_ai_wiring_test.go` with a nil runner. Retain the single shared store, event callback, startup `MarkInterrupted` and registry runner.
- [ ] Inside `serve` call `pl.modules.api.StopOperations()` in `stopOnce.Do` immediately before `stopAPIServers`. Both normal stop and the shutdown stack on listener failure must reach it. Leave event shutdown, worker drain, core runner shutdown and module stop in their existing order.
- [ ] GREEN — rerun the focus, then `go test -p 2 -count=1 ./internal/daemon ./internal/commands ./internal/compose ./internal/modules/tasks ./cmd/tariboy`. Require normal core build behavior, unchanged CLI output and the existing Tasks identity.
- [ ] Document all three paths, permission lists and install checks, scope by lifetime, body limit, held response and short-call deadlines in `architecture/modules.mdx`. Describe revocation, credential isolation and external refusal in `security-controls.mdx`. Describe persisted results, startup recovery and volatile ownership in `architecture/state-model.mdx`. Clarify the early module stop signal in `architecture/index.mdx` and the SDK and snapshot workflow in `development.mdx`. Record the measured boundary and remaining PR 6c.2/6c.3 scope on the roadmap. State explicitly that Tasks continues using the original build handler in this slice.
- [ ] Verify the integrated branch from its isolated worktree. Require PASS for focused race tests, boundary and contract checks, then a successful mixed gate including Tasks E2E and docs. Run the E2E targets one at a time and verify both CLI version reports against `internal/version.Version`.

```sh
. "$HOME/.cargo/env"
go test -race -p 2 -count=1 ./internal/api ./internal/operations ./internal/core/modulehost ./internal/moduleapi ./internal/modkit
go test -race -p 2 -count=1 ./internal/daemon -run 'ModuleOperation|RunShutdownOrder|StopAPIServers|ListenerFailure|WebServeFailure'
go test -count=1 ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross|ContractDependencies|IdentityMatchesManifest|ServiceOpenAPISnapshot'
go test -count=1 ./internal/commands -run 'OpenAPISnapshot|TypedResponsesMatchOpenAPI|WorkflowsResponsesMatchGolden|WorkflowBuildLogsValidationErrors|BuildLocal'
make check
make workflow-e2e
make compose-e2e
./bin/tariboy version
./bin/tariboy --version
```

- [ ] Run `make full-check` before handoff if changes extend to E2E, packaging or desktop behavior. Compare against the branch base. The following command must produce no diff. Inspect the module snapshot separately for additive changes only.

```sh
git diff --exit-code "$(git merge-base origin/main HEAD)" -- \
  internal/commands/testdata internal/modules/tasks/testdata \
  ui/src/lib/api-types.generated.ts docs/docs/reference/commands.md
```

- [ ] Commit `Wire operation leases into daemon shutdown and document module access`. Check `git diff --check origin/main...HEAD`, the complete branch diff, clean status and linear history. Obtain independent whole-branch review, address findings, rerun affected checks and record exact gate results before opening PR 6c.1.
