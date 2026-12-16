# Stores PR 4.11 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and review each task in the combined diff.

**Goal** — Turn on the supervised Stores program in a full installation. Run one catalog and one scheduler. Remove the catalog, archive handlers and agent route from core while preserving operations, image publication, CLI help and API contracts.

**Architecture** — The daemon selects the sibling from the build. Its gateway proxies the Stores commands and routes. Core opens sources on the selected module socket and holds them through publication. Tasks continues using the existing workflow protocol. The onboarding worker uses the gateway setup client. Only the module opens stores.db. The daemon keeps the existing image service and callback listener.

**Tech stack** — Go, SQLite, SDK, gateway, supervised Unix sockets, tariboy CLI, Make, Rust Desktop host, shell and browser integration suites.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Включение поставляемого процесса». Base `bed480e2`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. Use local repositories and fake installers. No live daemon or user data. The operator supplies a clean installation. No conversion, release, version change or publishing.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- One ownership switch for the whole PR. Land only when the old handlers, duplicate schedule and core table are gone. Preserve the existing CLI and API shapes, snapshots and generated UI types. Leave the standalone registry server and the CLI registry client intact.
- Use existing private calls and pinned source connections. Never repeat a mutation on connection failure. Keep the module implementation out of the daemon dependency graph. Share test fixtures only in tests.

## Review Focus

- Verify dependency boundaries and the installed sibling list. A missing sibling is normal in a core-only installation. The installed provider must survive normal restarts and remain the only route owner. Disabled, removed and configured-but-down providers have distinct behavior.
- Check long-running builds, cancellation while waiting for the image name lock, publication rollback, the last tag and provenance. Do not drop a committed result on a late cancellation. Preserve workflow lease identity through process replacement.
- Verify typed responses through a real module gateway. Keep empty arrays, defaults, help, statuses, public diagnostics, limits and capability checks. A failed setup must preserve other onboarding information.

---

### Task 1 — Build, supervise and package the Stores program

**Files** — `cmd/tariboy-module-stores/main.go`, `internal/modules/stores` manifest test, `internal/core/modulehost/{stores,supervised,host}.go`, embedded manifest and host tests.

**Interfaces** — Follow Assessments. Use New with version.Version and the absolute modules directory supplied by the supervisor via TARIBOY_STORES_MODULES_DIR. Keep version and manifest inspection free of I/O. Register a fixed host manifest and prepare via the existing supervised host. Return whether a child is expected. Do not activate from daemon startup in this task.

- [ ] Generate the committed declaration from code with version blanked in the fixture. Verify exact commands, group, routes, image-creator, permissions, setup services and snapshot hook. Verify installed metadata, grants, checks and deadlines on the real sibling. Version or manifest mismatch must behave as it does for the other supervised modules.
- [ ] Use the actual absolute installed modules path only for the selected Stores process. Use existing shared supervisor tests for lifecycle behavior. Add focused tests for the new manifest and launch path. Prepare the sibling once. Keep agent capability ownership coordinated with Task 3.
- [ ] Run `go test -race ./cmd/tariboy-module-stores ./internal/{core/modulehost,modules/stores} -run 'Store|Manifest|Bundled|Supervised'`.

**Files** — `Makefile`, `desktop/src-tauri` bundle and remote installation, `internal/selfupdate`, `scripts` package, install and artifact contracts and corresponding tests.

**Interfaces** — Add tariboy-module-stores next to tariboy-module-assessments. Preserve tariboy-store, the standalone registry. Keep the minimal build and all CLI aliases unchanged.

- [ ] Check the full build, install and server-install including missing program, unlinked binary and failed copy. Verify the Desktop bundle and server tarballs for every configured architecture. Do not expose a new command link or commit build outputs.
- [ ] Update self-update, Desktop bundle selection, remote installation validation, alpha and provision fixtures. Test missing and invalid entries and preserve rollback. Check real program lists against the packaging scripts. Keep release-only and remote checks local to fixtures.
- [ ] Run the local package and install contracts, self-update tests, Rust tests and clippy.

- [ ] Commit `Ship the supervised Stores program with server and Desktop installations`.

### Task 2 — Build Store images and serve Store commands through the module

**Files** — `internal/commands/{image,image_autobuild}.go`, `internal/registry/registry.go`, command build tests, test-only Store socket fixture for the command package.

**Interfaces** — Supply a storesource client through the command context. Use OpenImage for a working copy and OpenAuto for a commit export. Use the runner context, never the operator's wait context. Bind the actual host at startup in Task 4.

- [ ] Keep name and tag validation before confirmation. Stream installation logs into the operation and close the writer for its last line. Freeze once, recompute default tags, record the correct working path, lock digest and commit. Preserve former user error status, code, auto prefix and unavailable responses. Keep internal errors private.
- [ ] Hold the source through publication. Check after freeze and while holding the image lock before BeginPublication. Exercise withdrawal while waiting on the name and during publication. Restore all changed tags if the source is lost before commit. No remote call under a SQL writer and no rollback after successful commit. Directory builds still work without a provider.
- [ ] Adapt the existing command and automatic-build tests to open the real private source endpoint. Test invalid preflight, prepared path, inherited prompts, lost acknowledgement, foreground wait cancellation and rollback. Run `go test -race ./internal/commands -run 'Store|ImageBuild|Operation|AutoBuild'`.

**Files** — `internal/commands/{daemon,stores,stores_types}.go`, command and onboarding tests and contract fixtures, `cmd/tariboy`, the CLI and HTTP contract tests. Task 3 owns the shared PR 4.9 gateway fixture.

**Interfaces** — Use the verified manifest for offline CLI help and registration. Remove the core command group and seven handlers. Keep the online registry driven by the gateway. Reuse the same isolated catalog test fixture for onboarding, Store build and command tests.

- [ ] Move Store typed calls to typedModuleCallSets. Drive every handler through the module and check exact schemas, help, status and JSON against recorded fixtures. Replace tests depending on direct core handlers, including the comparison introduced in PR 4.9, with tests against the retained contract. Preserve behavioral checks. The module catalog fixture owns the managed clone and delete-failure trigger. The core marker test still fails a core configuration write.
- [ ] Exercise empty results, repeated parameters, explicit ref reset, local Git, refresh, automatic selection and errors. Keep the seven operator schemas and golden payloads unchanged. Normalize only the generated managed checkout location, commits and timestamps.
- [ ] Run `go test ./internal/commands ./cmd/tariboy -run 'Store|Image|Onboard|Module|OpenAPI|HTTPCommands|ConsistentComponents|TypedResponses|Role'`.

- [ ] Commit `Use supervised Store commands and pinned image build sources`.

### Task 3 — Bind workflow sources and switch archive and agent routes

**Files** — `internal/moduleapi/{api,workflow_source,workflow_source_test}.go`, `internal/modkit/workflow_source_test.go`, `internal/modules/tasks/workflow_image_test.go`, `internal/daemon/modules.go` and direct callers of newModuleAPI. Coordinate the call site in `phases.go` with Task 4.

**Interfaces** — Use the storesource client's OpenWorkflow for the module API and keep the external Tasks open and check contract. Supply a provider bound to the host. Define the narrow image artifact interface needed by moduleapi without importing the module's imageportable service. Avoid test import cycles with modkit.

- [ ] Exercise the real protocol with the shared test fixture or a local socket. Cover inaccessible providers, wrong owner, lost source before and after ready, busy response, replacement while a check is in flight, client cancellation, operation and daemon stop. Keep the existing 10-second busy response for Tasks. Do not retry failure after opening.
- [ ] Bind the lease to its owner and held source. Cancel on either lifetime ending. Compare the lease before clearing it. Check the source outside the mutex and compare again before returning success. A stale release must have no effect on a newer lease.
- [ ] Run `go test -race ./internal/{moduleapi,modkit,modules/tasks,daemon} -run 'WorkflowSource|WorkflowImage|StoreSource'`.

**Files** — `internal/{api,agentapi,loop,imagecontract,core/modulehost}`, archive and tool tests, module gateway fixtures, `ui/src/types/images.ts` comment if necessary.

**Interfaces** — Remove the core archive routes and direct agent build tool registration. Assign the image-creator route prefix to Stores, retaining the existing built-in skill and the manager's build callback. Keep the image artifact service and core module checks.

- [ ] Verify raw route ownership and capability checks with a real gateway and the pinned declaration. Check manifest validation, installation, disable and re-enable, optional skill handling and stale module route withdrawal. Remove obsolete direct tool plumbing. Retain the agent callback and verify current-agent identity at the point of use.
- [ ] Keep Team upload and other core endpoints intact. Exercise export, renamed and reused import, absent modules, validation and lost reply. Retain or port the public behavior checks for agent tools, image directories and inheritance. Use the module tests from PR 4.9 for coverage of handler behavior.
- [ ] Run `go test -race ./internal/{api,agentapi,loop,imagecontract,core/modulehost,modules/stores} -run 'Image|Archive|Route|Gateway|Capability|Manifest'`.

- [ ] Remove the external module setter call in `internal/daemon/phases.go`. Leave module supervisor and packaging files to Task 1. Adapt the PR 4.9 gateway fixture including its old command comparisons using the new manifest and retained golden responses.
- [ ] Commit `Route workflow sources, image transfers and agent builds through Stores`.

### Task 4 — Start Stores, remove core catalog state and exercise both installations

**Files** — `internal/daemon/{daemon,phases,modules}.go`, daemon integration tests, `internal/store` initial schema sequence and tests, remaining private catalog fixtures including `internal/onboarding`.

**Interfaces** — Select the provider before cleanup and agent reattachment. Exclude its name and executable from ordinary discovery. Wire the host source client and moduleSetupCatalog to the active daemon. Set CatalogStartupWait only for an expected provider. Remove the core RunAuto worker. Keep the callback listener active until shutdown of accepted calls. Retain the core preference and existing BuildAutoImage and BuildAgentImage callbacks.

- [ ] Test fresh core schema without image_stores, module activation with and without Tasks, normal restart, missing executable, failed start, disabled and removed states. Verify the same workdir after re-enable, nightly snapshot, route withdrawal, metadata, cancellation and SDK lock handoff. No fallback catalog, duplicate scheduler or duplicate module declaration.
- [ ] Remove the Store SQL from the fresh core initialization sequence. Preserve initialization numbering and unrelated schema. Adapt every remaining fixture that assumed a table on the core database. No opening or reading a previous installation.
- [ ] Exercise the real setup worker with a local source and a long build. Verify the first-run status with a missing or disabled sibling, no delay for ordinary readiness, explicit removal by alias after restart and one successful default image build. Verify real Tasks workflow reads and shutdown through both modules and direct directory builds in minimal mode.
- [ ] Run `go test -race -p 1 ./internal/{store,onboarding,daemon} -run 'Store|Onboard|WorkflowImage|ModuleShutdown|Snapshot|ModulesOff'`.

**Files** — `internal/cli` Compose integration fixtures, `scripts/{compose-e2e,tariboy-tasks-e2e}.sh`, `ui/tests/tasks-e2e-daemon.mjs`, other affected smoke and test setup scripts and their contracts.

**Interfaces** — Supply the sibling in fixtures which use its capabilities and wait for the actual Store route where needed. Keep independent and minimal fixtures minimal. Use explicit isolated directories. No user state or external services.

- [ ] Verify Store-backed workflows, imports and builds in both Compose daemons, the agent tool through the existing stub harness, disabled provider behavior, and Tasks without Stores. Keep the offline pack checks. Use readiness checks instead of arbitrary sleeps. Do not mask failures with a static success response.
- [ ] Run the focused CLI and affected shell contracts on a fresh build.

- [ ] Commit `Run the private Stores catalog and remove core catalog state`.

### Task 5 — Document the installed boundary

**Files** — `README.md`, `docs/docs/development.mdx`, architecture and affected operator, module, image, workflow, onboarding and packaging pages.

**Interfaces** — Explain responsibilities, installed programs, paths and snapshots, setup behavior, stable commands, disabling and removing the module, recovery after a failed provider, directory builds and registry client independence. Update the roadmap for the next stage.

- [ ] Replace intermediate descriptions of the installed owner. Check examples against the real help and API. Run `cd docs && npm run doctor && npm run build` locally without publishing.

- [ ] Commit `Document the installed Stores module and core image boundary`.

## Verification

- [ ] Run focused race tests. Verify the production daemon no longer depends on the catalog, imageportable, modules or registry client and the Stores binary does not depend on the daemon, commands, main store or publication code. Confirm identical operator and module API snapshots, UI types and CLI version forms.
- [ ] Run the installed CLI, HTTP, Git, automatic build, onboarding, archive and agent fixtures. Compare against recorded results. Check core-only, modules off, unavailable and restart behavior. Verify release package contents locally with no release or remote deployment.
- [ ] Run `make full-check` including `make check`. Inspect failures against the existing host baseline and rerun affected checks. Confirm the Rust tests and clippy passed in Task 1. Review all task reports and the combined diff.
- [ ] Run `git diff --check`, push, verify CI at the exact reviewed head, rebase merge and verify the resulting tree and remote main.
