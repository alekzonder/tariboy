# Stores PR 4.5 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Let the trusted Stores process request an agent image build, run one automatic build or report the registration it removed through the existing private callback socket.

**Architecture** — The daemon retains the publication lock, the operation runner and the default Store setting. Share the existing agent builder between the tool handler and its callback. Keep the public routes, scheduler and manifests in place until the module owns the catalog. In the current command use the exact registration returned by deletion.

**Tech stack** — Go, HTTP over Unix, moduleapi, modkit, modproto, the image builder and onboarding service.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), sections «Вызовы сборщика», «Переносимые образы и инструмент агента» and «Переключение». Base `27d8e309`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator prepares a clean installation. No conversion, cleanup, version bump, schema change for operator clients or new installation step.
- Use TDD and capture failing and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Add three typed JSON POSTs under the private module API. Require the exact trusted Stores identity and `stores.callbacks` at admission and dispatch. No installed module receives this grant here. Preserve existing behavior of the ordinary API mount.
- No retries or forwarded redirects. Keep precise errors with bounded replies. A missing acknowledgment after a possible write has an unknown outcome. A running operation belongs to the daemon after the caller disconnects.
- Task 1 is independent of Tasks 2–4. Tasks 3 and 4 consume the types from Task 2. Task 5 connects them. Task 6 records the tested behavior.

## Review Focus

- The private agent build requires an existing agent with the current image-creator capability. Preserve the tool's synchronous result and workdir semantics. No operator operation or path supplied as a substitute for the agent identity.
- One automatic build per request. Accept a selector consisting of two valid names only. Use the automatic initiator and wait for the real result. No catalog lock held by the caller.
- Read the deleted registration and remove it under the same catalog lock. Only mark after successful deletion, including an alias of the configured default source. Report a marker failure to the caller.
- Bound request and reply I/O independently of the time spent waiting for a build. Cancellation of a wait must not stop a started operation. Handle shutdown and token replacement.

---

### Task 1 — Return the deleted registration

**Files** — `internal/stores/{stores,stores_test}.go`, `internal/commands/{stores,onboarding_test}.go`, `internal/onboarding/onboarding_test.go`, other direct callers only as needed.

**Interfaces** — Change `Catalog.Remove(ctx, name)` to return `(Store, error)`. Use the registration already read under the catalog lock. Keep the public StoreRemoveResult unchanged.

- [ ] Pin the removed name and source, failure to remove, unrelated removal, removal of an alias of the configured default, persistence across restart and a failed marker write. Include a failed or ignored DELETE. Use the existing local and managed clone fixtures.
- [ ] Read with the caller context, preserve managed clone checks, leave external directories intact and require a successful deletion of one row before returning the registration. Drop the preliminary List and call onboarding.MarkRemoved with the returned value only after success. No Git enumeration before deletion.
- [ ] Run `go test ./internal/{stores,commands,onboarding} -run 'Store|Onboarding'`. Commit `Report the registration actually removed from the Store catalog`.

### Task 2 — Define the callback messages

**Files** — `internal/modproto/{consts,store_callbacks,store_callbacks_test}.go`.

**Interfaces** — Add `PermStoresCallbacks`. Use `AgentImageBuildRequest{Agent, Name, Tag, Path string}`, `AgentImageBuildResult{Name, Tag string, Tags []string, Digest string, Layers int}`, `AutoImageBuildRequest{Selector string}`, `StoreRemovedRequest{Name, Source string}`, `StoreCallbackResult{Completed bool}`. Use lowercase JSON fields. Require explicit tag, including the empty string, on the private wire. Keep public input and output unchanged.

- [ ] Pin the JSON contract, including all response fields. Check unknown, duplicate, null, missing and malformed fields. Reject an empty digest, empty tag list, tag inconsistent with the first tag, negative layers and completed false. Preserve zero layers. Use the existing strict field helpers and keep the package standard library only.
- [ ] Run `go test ./internal/modproto`. Commit `Define typed Store build and removal callbacks`.

### Task 3 — Serve the private callbacks

**Files** — `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/moduleapi/{api,store_callbacks,image_transfer}.go`, adjacent tests and generated `internal/moduleapi/testdata/openapi.json`.

**Interfaces** — Add a `StoreCallbacks` interface and Config field with methods `BuildAgentImage(context.Context, modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error)`, `BuildAutoImage(context.Context, string) error` and `StoreRemoved(context.Context, modproto.StoreRemovedRequest) error`. Register `images/agent-build`, `images/auto-build` and `stores/removed` under the v1 callback prefix. Return AgentImageBuildResult or StoreCallbackResult.

- [ ] Test private listener, trusted name, grant, unavailable service, cancellation, revocation during request or wait, capability_disabled, malformed requests and precise errors. Reject extra inputs such as force, path or initiator on automatic builds. Require valid agent, name and path for the tool and a valid Store name and a nonempty source for removal. Keep source spelling intact so onboarding uses the registered value. Check selector names with imagecontract.ValidName. Preserve actual build diagnostics for callers.
- [ ] Share the existing private mount and lifetime handling from image transfers. Keep request and reply I/O bounded. Clear connection deadlines while waiting for builds. Recheck the token after reading the body. Permit accepted tool calls to drain consistently with existing module tool callbacks. Do not turn a successful write into a refusal after the fact. Preserve bounded typed service errors.
- [ ] Update permission tests and generate the module snapshot via `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi`. Run `go test ./internal/{core/modulehost,moduleapi} -run 'StoreCallback|ImageBuild|StoreRemoved|Transfer|EveryRouteHasPermission|ModuleOpenAPI|AuthMatrix|Permission'`. Commit `Serve build and removal callbacks on the private Stores socket`.

### Task 4 — Add the three SDK methods

**Files** — `internal/modkit/{store_callbacks,store_callbacks_test}.go`, existing client helpers as needed.

**Interfaces** — Implement the three Task 3 signatures on concrete Client only. Use the exact private routes and types from Tasks 2 and 3. Keep Core unchanged.

- [ ] Exercise Unix transport, precise service errors, malformed replies, caller cancellation, lost acknowledgments and redirects. Count requests and demonstrate that build waits use the caller lifetime. Avoid sleeping through timeouts in tests.
- [ ] Use authenticated postNoRedirect and the bounded service reply decoder. Do not apply the 30-second read-call timeout to either build. Bound the short removal call as usual. Preserve service status, code, message and details. Treat ambiguous outcomes as unknown without retries. Do not tell the caller it is safe to retry.
- [ ] Run `go test -race ./internal/modkit -run 'StoreCallback|ImageBuild|StoreRemoved|ReadClient|Import'`. Commit `Call the private Store callbacks from the module client`.

### Task 5 — Connect the callbacks to core behavior

**Files** — `internal/daemon/{phases,modules,module_store_callbacks}.go`, `internal/loop/{manager,tools_facade}.go`, `internal/agentapi/agentapi.go`, relevant constructor fixtures and tests under these packages.

**Interfaces** — Pass a daemon implementation of StoreCallbacks into newModuleAPI once the manager, registry and onboarding service exist. Use the existing manager image builder for both the current tool and callback. Produce AgentImageBuildResult at the source. Keep tag selection and tool JSON fields identical. Translate the existing api.UserError values to bounded service errors in the adapter. Keep internal failures private.

- [ ] Test the actual private client through an authenticated Unix socket and the production callbacks. Verify missing and disabled agents, path resolution from managed workdir when agent Cwd differs, absolute paths, extends, module checks, default and explicit tags, errors and no operation. Check current capability and context when building under the existing lock. Preserve the existing public tool route.
- [ ] Verify a real automatic build via callImageBuild with wait and initiator auto, including an operation failure and a cancelled wait. Check a single durable operation and no replay after losing a response. Reuse existing runner tests where sufficient. Keep the existing scheduler unchanged.
- [ ] Use onboarding.MarkRemoved with the configured default source and the actual removed name and source. Test alias and unrelated Store notifications, failures and absence of a second deletion. Reuse the production onboarding service. Keep public ownership local.
- [ ] Run `go test ./internal/{agentapi,loop,daemon,commands,moduleapi,modkit} -run 'StoreCallback|ImageBuild|BuildImageForAgent|AutoBuild|StoreRemoved|StoreRemove|Onboarding|PrivateAPI'`. Commit `Connect Stores callbacks to the agent builder, operation runner and onboarding`.

### Task 6 — Document the private contract

**Files** — `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`, affected contributor guidance if necessary.

**Interfaces** — Describe the three private POSTs, caller, required and returned fields, supported wait behavior, limits, cancellation and error handling. Clarify current tool and catalog ownership. Include the SDK upload-reader clarification from #415 review in the neighboring transfer deadline paragraph. The client waits for an in-progress local read before returning ownership. Use staged files or independently cancellable readers. No installation changes.

- [ ] Check the private snapshot, actual behavior, docs and rendered links. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Document the private Stores build and removal callbacks`.

## Verification

- [ ] Verify that existing operator schema and generated UI types, installed manifests, prior module API paths and schemas are unchanged. Run targeted race tests across the affected packages and `make check`.
- [ ] Build and verify both CLI version forms. Compare Store CLI and HTTP behavior on two clean bases. Check default source removal under an alias and a restart. Exercise a build longer than the ordinary SDK timeout through the Unix socket.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the resulting tree and remote main.
