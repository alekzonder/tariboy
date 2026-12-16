# Assessments and metrics PR 3.1 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — A trusted module can read task subjects, task history, iteration images and grouped AI usage through the module API.

**Architecture** — Share typed service decoding between the gateway and SDK. Reuse the production SQL inside reader transactions. This PR provides the three API calls before moving the assessment and metrics handlers.

**Tech stack** — Go, SQLite, HTTP over Unix sockets, existing V2 host, v1 module API.

**Spec** — [Stage 3](../specs/2026-12-13-assessments-module-design.md), section PR 3.1. Base `7bf64f1b`.

## Global Constraints

- Follow AGENTS.md. Use a private base, runtime and sockets, with HTTP disabled or isolated. No live daemon. Use focused RED before production edits and rerun after implementation. No data migration or reset.
- Preserve the full operator schema, CLI and agent behavior. No core schema changes, new dependencies or version bump. Keep `modkit.Core` stable. Only regenerate the specified snapshots with their tests.
- Work on the assigned paths. Commit with a quoted top-level heredoc, no trailers. Inspect the complete staged diff and run `git diff --cached --check`. One implementation commit per task, plus review fixes as needed.

## Review Focus

- A provider's readiness probe can start work. Require explicit provider opt-in for module callers.
- A token revoked while reading the body cannot start a call.
- Preserve exact counters above 2^53 and tiny costs without rounding.
- Keep the fallback version map from the period even if iterations change before lifetime usage.
- A malformed response must fail the report, never trigger the Tasks outage fallback.

---

### Task 1 — Share service decoding and route calls by caller

**Files** — `internal/modproto/{api,service}.go`, `internal/gateway/{backend,service}.go`, `internal/modules/tasks/services.go`, adjacent tests, generated `internal/core/modulehost/tasks-manifest.json`.

**Interfaces** — Produce `(*gateway.Gateway).CallModuleService(ctx context.Context, caller, module, name string, in, out any) error` for Task 3. Produce `modproto.DecodeServiceResult(raw []byte, out any) error`, `modproto.DecodeServiceError(raw []byte, status int) error` and byte constants `MaxServiceRequestBody`, `MaxServiceResponseBody`, `MaxServiceErrorBody` for Tasks 3–4.

- [ ] Add gateway and declaration tests. `TestCallModuleService` must observe `module:assessments`, no forwarded credentials or agent identity, one attempt, and no backend call for a missing or private route. Assert core still calls private services. Verify exactly the two intended Tasks routes opt in, including the production manifest.
- [ ] Run `go test ./internal/gateway ./internal/modules/tasks -run 'CallModuleService|ModuleCallable'`. Expect missing support.
- [ ] Add `ServiceRoute.ModuleCallable bool` serialized as `module_callable,omitempty`. Opt in only `metrics.snapshot` and `assessment.subject`. Share existing dispatch with core, preserve 30 s through body and 16 MiB / 64 MiB / 64 KiB limits. Move existing decoders to modproto, retaining `json.Number` and typed errors. No Tasks names in the gateway.
- [ ] Run `go test ./internal/modules/tasks -run TasksManifestHostContract -update-tasks-manifest` then `go test ./internal/{gateway,modproto,modules/tasks}`. Expect pass and just two flags in the manifest diff.
- [ ] Commit `Allow modules to call explicitly shared services through the gateway`.

### Task 2 — Reuse iteration SQL and preserve snapshot order

**Files** — new `internal/{modproto,store}/iteration_projections.go`, `internal/assessment/assessment.go`, `internal/metrics/{load,metrics}.go` and adjacent tests.

**Interfaces** — Produce `store.IterationImages(ctx context.Context, tx *sql.Tx, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error)` and `store.AIUsageByIteration` with the same pattern and `AIUsageByIterationRequest/Response`. Use snake_case JSON. Requests carry `IDs []string` or `Since, Until string`, `TaskKeys []string`, `IncludeFallbackVersions bool`. Both responses carry `Rows` as non-null arrays. The usage response also carries `FallbackVersions map[string]string` when requested, including the empty map.

- [ ] Add `TestIterationImages` and `TestAIUsageByIteration` covering missing and matching IDs, absent image metadata, exact [since,until), NULL and empty labels, repeated and 33,000 keys, tokens 9007199254740993, tiny costs and empty results. Extend the metrics snapshot tests to change an image version between A and C and check report versus single-task behavior.
- [ ] Run `go test ./internal/{store,metrics} -run 'IterationImages|AIUsageByIteration|Snapshot'` for missing projection functions.
- [ ] Move the existing SELECTs and scans to the two store functions, no writes. Return exact `id,agent,image_ref,image_version,image_digest` for images. Usage rows have `iteration,agent,task_key,started_at,input_tokens,output_tokens,cache_write_tokens,cache_read_tokens,cost_usd,image_ref,image_version,image_digest`. Use the original first timestamp and image fallback from AI if iteration data is absent. Use `json_each(?)` for key sets. Keep MAX version resolution in the caller using the returned map. The store takes no free-form SQL from the client.
- [ ] Switch current callers to these functions inside their own transactions, retaining [A, B, C] ordering and original public errors. Preserve the missing assessor and subject distinction, query the same ID only once. Use a single bound JSON array also for scores so 33,000 matched keys work. Keep quality and image calculations in metrics.
- [ ] Run `go test ./internal/{store,metrics,assessment,commands}`. Expect all tests, including earlier link, latest/history, typed and operator snapshot tests, to pass.
- [ ] Commit `Share iteration image and AI usage queries with the module API`.

### Task 3 — Serve the three reads in the module API

**Files** — `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/modproto/consts.go`, `internal/moduleapi/{api,openapi,service,iteration_projections}.go`, `internal/daemon/modules.go`, adjacent tests, generated `internal/moduleapi/testdata/openapi.json`.

**Interfaces** — Consume Tasks 1 and 2. Add `moduleapi.Config.CallModuleService` with Task 1 method signature, and `Reader *sql.DB` from `c.st.Reader()`. Register the three POST paths from the spec exactly. Use `modules.call:{module}` in x-permission, and `iterations.images` and `ai.usage` for the two projections. A service uses JSON objects described by its provider. Support `json.RawMessage` as an object in module OpenAPI only for this dynamic request and result.

- [ ] Add `TestModuleCalls` and `TestIterationProjections` using host-issued identities via AddEmbedded. Assert 401 invalid or revoked token, 403 protocol 1, missing/wrong grant or disk-only provenance, including revocation during upload. Check no dispatch before authorization, caller derived from token, typed service errors including numeric details, unavailable dependencies, oversize 413, malformed or trailing JSON 400, read connection released before network response. Pin permissions in `TestEveryRouteHasPermission`.
- [ ] Run `go test ./internal/{core/modulehost,moduleapi} -run 'ModuleCall|IterationProjection|EveryRouteHasPermission'`. Expect missing grants or routes.
- [ ] Validate exact non-self target using `modulehost.ValidName`, refuse wildcard/empty grants. Require trusted, bundled V2 for these three reads, including host validation of the new grants before the bundled early return. Leave existing uses of ai.usage unchanged. Resolve the dynamic permission against the current request without changing shared route state. Check original token lifetime after reading. Forward only a validated JSON object and derived identity to the gateway. Preserve typed errors and prevent oversized or invalid result envelopes. Reset any short upload deadline for the actual service call.
- [ ] Validate one or two distinct nonempty IDs. Usage requires just one selector, ordered UTC stored timestamps or nonempty exact keys, never mixed. Decode complete bodies up to 1 MiB for images and 16 MiB for other requests. Run each store query in one read-only transaction. Limit successful output to 64 MiB with no partial result. Wire both dependencies in `newModuleAPI`.
- [ ] Run `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi` then `go test ./internal/{core/modulehost,moduleapi,daemon} -run 'ModuleCall|IterationProjection|EveryRouteHasPermission|ModuleOpenAPI|AuthMatrix|Permission|ModuleAPI'`. Expect green and precisely three additional paths.
- [ ] Commit `Serve module calls and iteration snapshots on the private API`.

### Task 4 — Wire the SDK and verify both directions over sockets

**Files** — `internal/modkit/{service,iteration_projections,client}.go`, projection validation in `internal/modproto/iteration_projections.go` as needed, tests in `internal/{modkit,moduleapi}`, `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`.

**Interfaces** — Consume Tasks 1–3. Add methods to `*modkit.Client` only. `CallService(ctx context.Context, module, name string, in, out any) error` matches `taskproto.ServiceCallFunc`. `IterationImages` and `AIUsageByIteration` take Task 2 requests with context and return their responses and error.

- [ ] Write `TestServiceClient` and `TestIterationProjectionClient`. Prove both Tasks projections through a host-issued token, SDK, Unix API and gateway with a real service handler. Verify private routes stay closed. Test typed errors, incomplete reads, malformed success, oversize, cancelled requests, redirects, absent required fields, precision and no retry. Check the report fallback predicate is true only for the exact typed outage pair.
- [ ] Run `go test ./internal/{modkit,moduleapi} -run 'ServiceClient|IterationProjectionClient'`. Expect missing SDK calls.
- [ ] Use existing single POST without redirect, safe path components, bounded reads through EOF, typed decoding and the shared service errors. Allow the gateway's 30 s timeout to reach the client with 5 s transport slack. Require whole rows, non-null arrays and requested fallback map, preserving zero/empty values. Never turn a core transport failure into a Tasks outage. No SDK import of taskproto.
- [ ] Document route shapes, caller identity, grants, exposed services, sizes and failures. Describe current consumers accurately. Production metrics and assessments still run in the daemon.
- [ ] Repeat focused tests and `go test ./internal/{modkit,moduleapi,gateway,taskproto}`. Expect pass.
- [ ] Commit `Read module services and iteration projections through the SDK`.

## Verification

- [ ] Run `go test -race -p 1 -count=3 ./internal/{core/modulehost,gateway,modproto,moduleapi,modkit,store,metrics,assessment} -run 'CallModuleService|ModuleCallable|ModuleCall|ServiceClient|IterationProjection|IterationImages|AIUsageByIteration|SnapshotOrder'`. Check the generated Tasks manifest and module API snapshot and verify no diff in operator OpenAPI and UI generated types. Compare the operator CLI and HTTP behavior with and without Tasks.
- [ ] Run `make check`, inspect the full branch diff, run `git diff --check`, resolve blocking findings, push and verify both checks on the final commit before the authorized rebase merge.
