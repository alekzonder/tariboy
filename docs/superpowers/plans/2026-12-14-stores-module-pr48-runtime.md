# Stores PR 4.8 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Run the catalog in a private module workdir. Exercise first launch, restarts, snapshots, registration for onboarding, automatic builds and shutdown through the real SDK.

**Architecture** — The Stores process owns the database, managed clones and automatic schedule. The module supplies the existing private source handlers and two core-only setup services. The daemon keeps the image operation, the published images and the onboarding marker. Leave the installed daemon on its current catalog until every public route can change owner together.

**Tech stack** — Go, SQLite, modkit, modproto, storeproto, the catalog and the private source stream.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Модуль каталога и его запуск». Base `5c0cf1e8`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator supplies a clean installation. No conversion, release, module deployment or public API changes.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- One controller per workdir under the SDK module.lock. Use the same wiring for local tests and production. Keep setup reads and operation ownership distinct. The daemon must not link the Stores module, and the module must not depend on the daemon, commands, main database or publication package.
- Keep existing operator responses and installed manifests unchanged. No binary installation or enablement from this PR. No new operator, agent or callback routes. No parallel production scheduler.
- A caller can cancel a service wait without a duplicate mutation. No automatic replay. Use local Git and controllable local installers. Use deterministic time in scheduler tests.

## Review Focus

- The module can answer health before its database opens. Do not serve an empty success before readiness or admit work once draining begins. A held source can depend on follow-up calls. Do not wait on handlers while holding an exclusive lifecycle lock.
- The scheduler has to call back into core, which acquires an image source in the module. Avoid holding the catalog lock across the callback, cancel pending lock acquisition and join the loop before closing the database.
- Keep automatic results, configuration and source ownership on restart. The operator's local tree stays in place. A failed snapshot cannot modify a preexisting file.

---

### Task 1 — Initialize the private catalog and snapshot it

**Files** — `internal/modules/stores/catalogdb/{database,database_test}.go`, schema file in that package, `internal/modkit` database helper and `internal/modules/assessments/hooks.go` if sharing the snapshot implementation.

**Interfaces** — Provide `catalogdb.OpenDB(workdir string) (*sql.DB, error)` for the module and its tests. Open `stores.db` in the SDK workdir. Use the existing SDK database initializer and one fresh CREATE TABLE statement for image_stores with the seven final columns and defaults consumed by the catalog. No import or reset code. Provide a snapshot to an empty absolute directory using the same SDK envelope as Assessments.

- [ ] Test empty open, add a local registration, set a schedule, close and reopen and verify every persisted field. Use the real catalog with a temporary local source. Check a cancelled snapshot and failed or occupied destination, file mode and contents of a successful copy, and refusal to overwrite it. A snapshot of the catalog omits local sources, managed checkouts, archives and temporary build files.
- [ ] Prefer extracting the small snapshot helper from Assessments into modkit over duplicating the handler. Keep target reservation, absolute directory and emptiness checks, cleanup on failure and the same public errors. Preserve existing Assessments behavior and hook registration.
- [ ] Run `go test -race ./internal/{modules/stores/catalogdb,modules/assessments,modkit} -run 'Catalog|Database|Snapshot|OpenDB'`. Commit `Store the catalog and its snapshots in the module workdir`.

### Task 2 — Cancel catalog waits during shutdown

**Files** — `internal/stores/{stores,auto}.go` and adjacent tests.

**Interfaces** — Use catalogMu.LockContext for waiting on a busy catalog from operations and scheduler methods taking a caller context. Keep the existing single catalog lock, operation-specific error mapping and independent lightweight registration reads.

- [ ] Hold a workflow source, cancel a waiting List, Add, Refresh, Detail, Remove, SetRef, SetAuto and automatic cycle. Each must return before releasing the source without starting Git, installer or callbacks. After release the catalog must work normally.
- [ ] Cancel an automatic cycle after its first callback. It must not dispatch another selection or move the schedule again. Other genuine per-image errors must still allow the cycle to continue. Keep the existing mark-before-refresh order. Do not retry an uncertain build.
- [ ] Run `go test -race ./internal/stores`. Commit `Cancel catalog operations waiting on held sources`.

### Task 3 — Implement the two setup operations

**Files** — `internal/storeproto/{catalog,catalog_test}.go`, `internal/modules/stores/{catalog,catalog_test}.go`.

**Interfaces** — Use neutral names and named wire types for `catalog.read` and `catalog.add`. The read request has a boolean setup field, its result contains a non-null array of name and source pairs. The add request has name, source and ref and returns the registration. Implement the operations on the real catalog. Task 4 registers the handlers on the module.

- [ ] Pin serialized requests and results for caller and provider. Use the existing Registration for the add result. Reject malformed, missing and null input fields at the wire boundary. Preserve the catalog's diagnostics for invalid names and source paths.
- [ ] Test empty reads and two names for one local source added in reverse alphabetical order. Read with setup=true uses List, including normal Git resolution. Read with setup=false uses Registrations and succeeds quickly while a source is held, without invoking Git. Verify setup cancellation against a held catalog, normal add, duplicate add and failed add. Reuse the catalog's error mapping. Do not retry.
- [ ] Run `go test -race ./internal/{storeproto,modules/stores} -run 'Catalog|Registration'`. Commit `Serve registration reads and setup requests for core onboarding`.

### Task 4 — Start and stop the Stores module

**Files** — `internal/modules/stores/{module,module_test}.go`, related hooks and routes in the same package as needed.

**Interfaces** — Follow Assessments. Provide New(version, modulesDir string), FullManifest via the embedded modkit.Module, Ready and Start. Declare the module `stores`, executable `tariboy-module-stores`, permissions images.latest and stores.callbacks. Bind env.Core to stores.LatestReader and BuildAutoImage. Use only a configured absolute modules directory when serving. Derive a manifest without opening files. Register the setup operations with modkit.ServiceOf as core-only services, the data.snapshot hook and the private source routes.

- [ ] Test that manifest inspection does no I/O. Exercise the handler before start, after a failed open, when ready and after stop. Return the standard module_unavailable envelope when unavailable. Verify startup with a real SDK client or equivalent typed test core. Keep a single source route handler across requests and an independent catalog per workdir. Route POSTs only at the declared paths. Do not expose source actions as services.
- [ ] Create the catalog in env.Workdir with its private database. Run the existing RunAuto loop exactly once under the Start context. Keep the existing minute interval. Use BuildAutoImage for the callback. Test the scheduler without real minute waits, using a local deterministic clock or a controlled cycle. A callback can request a held source from the same catalog without deadlocking.
- [ ] Stop admitting work on cancellation, cancel in-flight calls and held streams and join them and the scheduler before closing the database. Keep state locks out of I/O and waits. Verify shutdown with both a held source and an operation waiting to open, plus a pending callback. Do not require the remote caller to cooperate. A new process must be able to reopen the same workdir.
- [ ] Run `go test -race -count=3 ./internal/modules/stores`. Commit `Run the private Stores catalog and automatic builds under modkit`.

### Task 5 — Exercise the module across restarts

**Files** — New external tests under `internal/modules/stores` such as `runtime_test.go`. Catalog-only test fixtures in `internal/stores/{stores,latest_images,registrations}_test.go`, `internal/modules/stores/sources_test.go` and `internal/storesource/exchange_test.go`. Use modkit.Serve, real sockets and the existing module handler.

**Interfaces** — Cover the production server with an isolated SDK workdir and short private socket paths. Use a temporary local Git repository and controlled callback server. Use the existing private protocol and gateway where possible. No public registration, daemon process or new binary.

- [ ] Use catalogdb.OpenDB instead of the daemon test database for fixtures that need only a catalog. Update openCatalog's return type to *sql.DB, keep explicit close and reopen coverage and use the exact same schema as the module. Leave tests with an existing daemon dependency until the consumer switch.
- [ ] Start with a clean workdir. Verify health, service access from core, denial through the gateway from a module and a usable source via the private socket. Exercise setup, snapshot, cancellation and restart. Keep the same workdir through a normal stop. Verify the registration and external tree, plus the absence of unexpected data from another workdir.
- [ ] Exercise the SDK workdir lock with a second instance, a real source held through shutdown and reacquisition by the replacement. Verify the old ID can no longer be used. Ensure the private database and its snapshot can be opened independently and the module never opens the core database.
- [ ] Run `go test -race -count=3 ./internal/{modules/stores,stores,storesource}`. Commit `Exercise the Stores module on a private socket across restarts`.

### Task 6 — Document the module lifecycle

**Files** — `docs/docs/architecture/modules.mdx`.

**Interfaces** — Describe the module workdir, catalog setup, service scope, automatic callbacks, shutdown and database snapshot boundaries. Distinguish the module implementation from the currently installed catalog. Complete the private stream paragraph with the exact commit and lock-digest formats and valid error events from storeproto (PR 4.7 review).

- [ ] Verify route names and availability against tests. Preserve the current operator and installation instructions. Run `cd docs && npm run doctor && npm run build` locally without publishing.
- [ ] Commit `Document the private Stores runtime and setup services`.

## Verification

- [ ] Run the affected tests with race detection. Verify long-running setup cancellation, callback reentry, sources and snapshots. Verify the daemon and the module remain independent via go list, and installed manifests, API snapshots and generated UI types have no diff.
- [ ] Run `make check`, build and verify both CLI version forms. Compare Store behavior on the installed daemon against the previous identical fixtures.
- [ ] Review the combined diff, run `git diff --check`, push and verify CI on the exact tip. Rebase merge and verify the resulting tree and remote main.
