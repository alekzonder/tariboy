# Assessments and metrics PR 3.2 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Run assessments and metrics in the bundled `tariboy-module-assessments` process and remove their storage and handlers from the daemon.

**Architecture** — Share the verified sibling lifecycle with Tasks. Use the three reads from [#410](https://github.com/alekzonder/tariboy/pull/410) through the private socket. Keep the module's SQLite connection local and release it before any remote call.

**Tech stack** — Go, SQLite, modkit, V2 host, v1 module API, Unix sockets, existing Rust and shell packaging.

**Spec** — [Stage 3](../specs/2026-12-13-assessments-module-design.md), section PR 3.2 and the read order in PR 3.1. Base `8fc98ad0`.

## Global Constraints

- Follow AGENTS.md. Use fresh private base and runtime directories and disable HTTP or use isolated loopback. Keep tests away from the live daemon. Start with a failing focused test before each behavior change.
- The operator supplies an empty installation. No transfer, legacy reader, automatic deletion or reset. Keep the new database across restarts, disable and re-enable. Preserve Scripts and Tasks behavior.
- Keep the operator OpenAPI and generated UI types byte identical, including nullable numeric fields. Preserve help, CLI tables, JSON, statuses, codes, messages and details. No dependency or version changes.
- Each task owns its paths. Inspect the complete staged diff, run `git diff --cached --check` and commit only those paths via a quoted heredoc with no trailers. Tasks 1 and 2 are independent. Tasks 4 and 5 form a single deployment switch. Release only the combined branch.

## Review Focus

- A missing executable at first boot leaves no routes. An enabled broken owner keeps its routes and returns 503.
- An agent without the write grant can read, including after a restart. No body or header can choose the author.
- A Tasks outage permits iteration-only adds and server usage. Other failures must not produce an incomplete report.
- No transaction spans a module call. A full history and the latest scores can legitimately differ.
- Removing one installed module cannot drain, unpin or erase any other module.

---

### Task 1 — Share the verified sibling lifecycle

**Files** — `internal/core/modulehost/{tasks,tasks_removal,host,bundled,modules,store,lifecycle,supervised}.go`, adjacent tests. Keep daemon wiring for Task 5.

**Interfaces** — Keep `PrepareTasks` and `TasksLaunch`. Add `(*Host).PrepareAssessments(ctx context.Context, source BundledModule, coreSocket string) error` for Task 5. Only daemon-supplied pinned sources enter this path. Use the same private API socket for both providers.

- [ ] Add host tests using two distinct sibling fixtures. Announce both, exercise a missing sibling on a fresh and enabled installation, verify restart after a failed launch, and hold a tool or lifecycle reservation on one while serving the other. Test disable and forced removal against a held workdir, enabled startup, changed installation identity and an interrupted removal.
- [ ] Run `go test ./internal/core/modulehost -run 'Supervised|PrepareAssessments|Tasks'`. Expect missing second provider or shared state.
- [ ] Factor the shared verification, digest, declaration, private socket, per-life call drain, process exit and lifecycle state by provider name. Keep the host-issued, pinned V2 identity and recheck before every mint. Preserve enable, restart, repair, disable, tombstones and the existing force rule while starting, running or draining. Use bound names for both owner transactions. Keep Tasks startup polling, deadlines, environment, links, references and registration cleanup specific to Tasks. Do not copy the supervisor or change ordinary installs.
- [ ] Repeat focused tests and run `go test ./internal/core/modulehost`. Confirm no calls, tokens, locks or version selections cross provider boundaries.
- [ ] Commit `Share the verified sibling lifecycle across stateful modules`.

### Task 2 — Own the assessment database and calculations

**Files** — `internal/modules/assessments/{assessment,metrics}` from `internal/{assessment,metrics}` including tests, benchmarks and fixtures, private SQL and database tests under the new module. `internal/apischema/apischema.go` and tests for a nullable closed object helper if needed. Keep the old packages in service until Tasks 4 and 5 remove them.

**Interfaces** — Provide `assessment.OpenDB(workdir string) (*sql.DB, error)`, `assessment.New(db *sql.DB, images Images, subjects taskproto.AssessmentSubjects, clock func() time.Time) *Service` and `metrics.New(db *sql.DB, usage Usage, snapshots taskproto.MetricsSnapshots, now func() time.Time) *Reader`. Images and Usage are single-method interfaces matching `(*modkit.Client).IterationImages` and `AIUsageByIteration`. Pass context as first argument of Add and AgentAction. Keep List, Get, Task and Report and the wire types for Task 3.

- [ ] Exercise an empty private store and a reopen. Check all three tables, final indexes, cascade, atomic failed add, and no unrelated tables beyond schema bookkeeping. Port the original fixtures to separate stores. Check image lookup with one and two IDs and verify no checked-out local connection during any external read. Check the report calls A, B, C then scores with map A, task B then C with map C and empty-key skips. Preserve all outage, alias, missing snapshot and quality cases.
- [ ] Run `go test ./internal/modules/assessments/...` for the missing private store and contracts.
- [ ] Open `assessments.db` through modkit.OpenDB. Define the final schema once from the definitions in 0075 and 0077 with only final indexes. Use the single local writer only after validating the snapshots. Inject the reads and use modkit time helpers. Keep taskproto validation and typed outage checks. Retain the calculations, SQL for latest scores, 33,000-key behavior and precision. Preserve custom JSON schemas using apischema without weakening modkit's import guard. No SDK or module imports of core storage in production.
- [ ] Run `go test ./internal/modules/assessments/... ./internal/apischema ./internal/modkit`. Expect green with the original behavior cases retained.
- [ ] Commit `Back assessments and metrics with private SQLite and projected reads`.

### Task 3 — Serve the module and generate the pinned declaration

**Files** — `cmd/tariboy-module-assessments/main.go`, `internal/modules/assessments/{module,commands,agent,hooks}.go`, adjacent tests, `internal/core/modulehost/assessments-manifest.json` generated by the contract test.

**Interfaces** — Consume Task 2. Provide `assessments.Name`, `Exec`, `Manifest(version string) modproto.Manifest` and `New(version string) *Module` embedding *modkit.Module with `Start(ctx context.Context, env modkit.Env) error` and `Ready() <-chan struct{}`. Follow Scripts. Assert env.Core implements the three client methods in a small local interface. Use taskproto.Services with Call set to that client's CallService. This lets command tests supply a core with the same methods.

- [ ] Test the four typed GETs and three agent routes over real handlers, including spoofed identity, no current iteration, input limits, history parsing and the exact bad_time, invalid_param, invalid_assessment, not_found and module_unavailable cases. Port agent route and maintenance cases. Test snapshot reopen, an existing target, strict cutoff, cascading rows and zero retention. Test the declaration against the live handlers.
- [ ] Run `go test ./internal/modules/assessments -run 'Assessment|Metrics|Snapshot|Nightly'` and observe missing module support.
- [ ] Implement modkit.Main with version flags and manifest. Open under the SDK workdir lock, signal readiness after open and wait for accepted work before close. Request only `iterations.images`, `ai.usage`, `modules.call:tasks`. No hard dependency on Tasks. Serve data.snapshot into a fresh absolute destination using VACUUM INTO and maintenance.nightly with `Deleted["assessments"]`. No agent_data hooks.
- [ ] Port commands from internal/commands and the exact groups from daemon.go with modkit.WithResult, flags and CLIHidden unchanged. Keep 1 MiB agent input, socket identity, GET list/show and POST add in `/tools/assessment/` with capability assessments. Map known domain and typed service errors including details to modkit.Error. Keep other errors internal. Use modkit.ParseInputTime for bounds.
- [ ] Generate the version-neutral pinned declaration via `go test ./internal/modules/assessments -run TestAssessmentsManifestHostContract -update-assessments-manifest`. Run `go test ./internal/modules/assessments/... ./cmd/tariboy-module-assessments ./internal/modkit`. Expect green.
- [ ] Commit `Serve assessments and metrics from a protocol 2 module`.

### Task 4 — Switch operator commands and the offline CLI

**Files** — `internal/commands/{daemon,assessments,metrics}.go`, its assessment, metrics, scripts_module and typed coverage tests, `internal/assessmentcli`, `cmd/tariboy/main.go` and related CLI tests. Task 5 owns agent_rm_test.go, API errors and removal of the old packages.

**Interfaces** — Use Task 3's Manifest and in-process module. Retain the agent CLI entry point. Register the manifest through cli.RegisterModule and skip duplicate disk registration. Keep metrics renderers on the CLI side, outside daemon dependencies.

- [ ] Add offline help, old key, table and JSON cases. Convert typedCallSets for these commands to typedModuleCallSets using an in-process handler through gateway, with a separate private DB and test-only reads. Include the manifest in defaultRegistry. Run `go test ./internal/commands ./cmd/tariboy -run 'Assessment|Metrics|OpenAPI|ModuleCommands'`. Expect duplicate or missing registrations.
- [ ] Remove the two group and two command registrations from BuildRegistry. Keep usage and its TaskServices. Move the metrics CLI local handlers into the CLI path and decorate the registered commands. Preserve help before installation, the assessment socket choice and CLI errors. Use the relocated module types. Preserve coverage for malformed Tasks responses.
- [ ] Run `go test ./internal/{commands,assessmentcli,cli} ./cmd/tariboy ./cmd/tariboyd`. Check unchanged operator snapshot and generated types. Investigate any delta at the Go definitions.
- [ ] Commit `Dispatch assessment and metrics commands through the module registry`.

### Task 5 — Switch the host, agent tools and storage ownership

**Files** — `internal/core/modulehost/assessments.go`, `internal/daemon/{daemon,phases,modules,moduledata}.go`, `internal/{imagecontract/contract,gateway/agent,loop/manager,loop/tools_facade,agentapi/agentapi,api/errors,registry/registry,maintenance/maintenance}.go`, old `internal/{agentapi/assessment.go,assessment,metrics}`, core SQL 0075 and 0077, associated fixtures and tests including `internal/commands/agent_rm_test.go`, `internal/daemon/assessment_socket_test.go` and `internal/store/assessments_migration_test.go`.

**Interfaces** — Consume Tasks 1, 3 and 4. Add `modulehost.AssessmentsManifest(version string) (Manifest, error)` using the pinned JSON. Declare the module before agent reattachment, using the existing private socket. Keep discovery independent of Tasks readiness.

- [ ] Add focused gateway, store and daemon tests for the shipped sibling with Tasks, without Tasks and modules off. Verify reads for an ungranted agent, add refusal, forwarded identity, unknown paths, no tables in core, separate files, retained history on agent purge and disable, restart, and exact nightly count. Run `go test ./internal/{gateway,store,daemon} -run 'Assessment|MergeNightly'` to see core ownership and missing supervision.
- [ ] Select the sibling beside the daemon. Exclude its filename and declared name from ordinary discovery. Keep missing, disabled and modules-off routes absent while an enabled faulty provider returns 503. Keep the two GET exceptions limited to the exact assessment reads of the pinned provider. Handle missing-provider reads through the capability prefix. Keep POST gated, with socket-derived agent and iteration. Do not allow arbitrary modules to opt into grant-free reads.
- [ ] Remove the core agent handlers and dependencies and both superseded domain trees. Retain command and removal coverage through the actual module. Remove the old maintenance DELETE, preserve only the bundled module's exact nightly count. Leave empty core schema sequence slots following Tasks. No drop statements, data handling or activation on a user's existing store.
- [ ] Run `go test ./internal/{api,agentapi,gateway,imagecontract,registry,loop,maintenance,store,core/modulehost,commands} ./cmd/tariboyd` and focused daemon tests. Run full daemon tests at the integration boundary. Check the module dependency guard and zero implementation imports in tariboyd.
- [ ] Commit `Launch the assessments sibling and retire core assessment storage`.

### Task 6 — Ship the sibling in every complete build

**Files** — Makefile, `scripts/{check-alpha-artifacts,package-alpha-contract-test,server-install-contract-test,tariboy-tasks-e2e,remote-provision-smoke,product-alpha-e2e}.sh`, `ui/tests/tasks-e2e-daemon.mjs`, `desktop/src-tauri/src/{bundle.rs,cli_install.rs,provision.rs,remote-install.sh}`, `internal/selfupdate` and corresponding binary list tests.

**Interfaces** — Use Task 3's executable. 12 programs in full source installation, 11 Desktop and server programs. No operator link for the module. Preserve the existing managed links, minimal build, package verification and rollback behavior.

- [ ] Extend the self-update, install, bundle and no-link fixtures, including missing and invalid files and the former-release rollback fixture. Run `go test ./internal/selfupdate` and focused Rust bundle tests for a red result.
- [ ] Add the executable to build, install, desktop, server and update lists. Include the sibling in full-schema E2E and development fixtures, keep Tasks-only fixtures independent. Adapt all binary count and checksum assertions. Do not edit ignored build outputs.
- [ ] Run `go test ./internal/selfupdate`, packaging contract scripts and the Rust suite and clippy from desktop/src-tauri with Rust sourced. Coordinate with Task 5 before running the full-schema E2E. Expect complete packages to include the new binary and exclude it from link creation.
- [ ] Commit `Ship the assessments module in full installations and updates`.

### Task 7 — Document the clean installation and module behavior

**Files** — README.md, docs/internal-alpha-release-runbook.md, relevant `docs/docs` pages on development, binaries, quickstart, support, remote hosts, security controls, module architecture, assessments, module management, state model, metrics and architecture.

**Interfaces** — Describe only the actual process, rights, deployment, tools and backup contracts from Tasks 1–6. Keep historical plans intact.

- [ ] Check the product docs for every reference to core-owned assessments and metrics, program counts, paths, build/registration checks, linked programs and release file lists.
- [ ] Describe a fresh installation prepared by the operator. Cover independent restarts and backup paths, nightly retention, no hard dependency on Tasks, offline CLI, agent read and write rules, four operator routes and disabled versus unavailable providers. Explain the three read calls and the lack of a common snapshot. Use the same names as the code.
- [ ] Run `cd docs && npm run doctor && npm run build` and inspect the rendered documentation checks locally. Do not publish.
- [ ] Commit `Document the private assessments store and module availability`.

## Verification

- [ ] Run focused race tests on the module, lifecycle and gateway. Run API and typed tests, compare the pinned declarations, operator OpenAPI and UI generated types. Verify the daemon dependency test and module import guard.
- [ ] Build all programs. Verify both CLI version forms. Compare real operator CLI, HTTP and agent socket calls with the base, including 33,000 aliases and iterations, Tasks disabled, unavailable provider, independent disable and restart. Inspect empty core schema, backups, retention and purge in isolated fixtures. Run a fresh `make build-core` and confirm agents and mail without modules.
- [ ] Check full build, Desktop and server packaging and verify the installed and archive lists. Run `make full-check` including `make check`. Record any host-only limitations and resolve regressions. Review the entire diff and `git diff --check`, push, verify both GitHub jobs at the final SHA, rebase merge and verify the tree on main.
