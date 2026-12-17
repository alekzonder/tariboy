# Operator CLI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make every operator command discoverable and failures actionable, with resumable observation of long work, then release and update this server.

**Architecture:** Standalone kits publish typed metadata, safe diagnostics, structured logging and durable operation state. The runtime shares SQLite, the daemon owns execution and WebSocket observations, and the CLI renders the same contracts used by modules.

**Tech Stack:** Go 1.26.3, slog, SQLite, JSON-RPC 2.0, WebSocket, Bash, Python 3, GitHub Actions.

**Spec:** next/docs/superpowers/specs/2026-12-17-operator-cli-design.md

## Global Constraints

- Paths below are relative to next/. No imports from the old tree. Test every Go module with GOWORK=off. Keep the four server binaries and default installation free of UI and preinstalled modules.
- One PR per numbered stage, rebase merge only after all checks pass on its exact head. Derive published dependency revisions from merged commits. No tags until the release stage.
- Every task starts with a failing test, implements to green, checks the scoped diff and commits by path. Update owning documentation and fixtures with each behavior change. Use isolated HOME, base, runtime, sockets. Never test on live data or 9990.
- Preserve authorization, the 1 MiB RPC limit and redaction before storage or transport. No automatic replay of writes. Keep shim and iteration lifecycle independent of operations.
- Stage integration uses make check in next/, make full-check there for distribution and the final candidate, plus root make check at the integration boundary. No root full-check.
- The operator explicitly authorized release and production update after verification. No data migration, deletion of user state, forced restarts or downgrades.

## Review Focus

- A literal -- or flag-looking value in raw JSON must survive argument parsing.
- A malicious filename or module payload must not leak secrets or emit terminal control sequences.
- Losing the watch between completion and delivery must not cause another execution or hide the final event.
- Cancellation after publication must preserve the committed result.
- Symlink replacement or partial log writes must never redirect cleanup or invalidate successful history.

---

## Stage 1 — shared contracts and libraries

### Task 1: Declarative commands

**Files:** Create libs/commandkit/{go.mod,command.go,parse.go,help.go,command_test.go,README.md}.

**Interfaces:** Standard library only. Define[T any](path string, options ...Option) (Command,error), Arg/Flag with Required, Help, Short, Name, Enum, Default, Summary, Description, Examples, Background, Watchable, Local and Stream. Command has a stable JSON schema, Validate() error, Parse([]string) (map[string]any,error), Help() string. Expose field metadata for completion, documentation and server validation.

- [ ] TestBuildDeclaration asserts source plus --name, named --source, -t a -t b and JSON array produce typed tags. TestInvalidDeclaration rejects conflicting options, unknown fields, wrong defaults, malformed wire metadata. TestUsage checks literal --, duplicates, unknown flag suggestions, missing required values and human help. Run go test ./... in libs/commandkit and observe missing API.
- [ ] Implement reflection on JSON names including embedded fields and numeric bounds. Preserve structured JSON inputs, single boolean flags and typed constraints. Serialize without closures. Test round trips and help sections, then run GOWORK=off go test -race ./... and commit.

### Task 2: Safe diagnostics and system logs

**Files:** Create libs/diagnostickit/{go.mod,diagnostic.go,diagnostic_test.go,README.md} and libs/logkit/{go.mod,handler.go,rotation.go,reader.go,log_test.go,README.md}.

**Interfaces:** Independent standard-library modules. diagnostickit.New(code,message string) *Diagnostic with WithCause, WithField, WithFile, WithLine, WithDetail, WithHint and Unwrap. Public(err error) []Diagnostic projects only explicitly safe data. logkit.Open(path string, options Options) (*Log,error) owns slog handler and Close, WithIDs(ctx context.Context,request string,operation int64) context.Context and Read(ctx context.Context,path string,filter Filter,emit func(Record) error) error.

- [ ] TestPublicChain asserts errors.Is/As and multiple findings, marshaled diagnostics exclude cause and control bytes. TestRotateRead covers levels, IDs, filters, tail, follow through rotation, raw secrets, malformed lines, symlinks, age and five files including current. Run package tests and confirm red.
- [ ] Implement bounded allowlisted diagnostics and slog projection, owner-only JSONL, configurable rotation by age, count and size, streaming direct reader. Preserve cancellation and reject unsafe files. Verify GOWORK=off go test -race ./... in each kit and commit.

### Task 3: Durable operation manager

**Files:** Create libs/operationkit/{go.mod,store.go,manager.go,journal.go,cleanup.go,manager_test.go,README.md} and related tests.

**Interfaces:** Open(db *sql.DB,dir string,policy Policy) (*Store,error), NewManager(store *Store) *Manager, Start(ctx context.Context, spec Spec, run Run) (int64,error), Run func(context.Context,*Reporter) (json.RawMessage,error). Store exposes Get, List, Logs after sequence, Cleanup with dry run and age override. Manager exposes Cancel, Shutdown and Subscribe. Caller supplies safe error projector and result validation. No imports of core or transports.

- [ ] TestLifecycle checks queued/running and exactly one terminal state, detach, capacity, cancel before work, cancellation after commit, shutdown, reopen interrupted and no replay. TestJournal checks ordered paged events, DEBUG output, coalescing, gap marker, malformed tail, symlinks, dry run and concurrent active cleanup. Run go test ./... before implementation.
- [ ] Create tables on shared single-connection DB. Release transactions before executing work or file I/O. Bound queue and output. Default 90 days history, 30 days logs, 1GB total, 50MB per operation across both files, retain head/tail. Report partial storage failures honestly. Run GOWORK=off go test -race ./... and commit.

### Task 4: Workspace integration

**Files:** go.work, scripts/core-boundaries.py, scripts/test-core-boundaries.py, docs/docs/development.mdx.

- [ ] Confirm python3 scripts/core-boundaries.py rejects unlisted modules. Add the four independent modules to go.work and allow only their required dependencies. Verify make check discovers each and negative boundary tests remain effective. Commit and open stage 1 PR.

## Stage 2 — command experience, diagnostics and producer contracts

### Task 5: CLI catalog and execution

**Files:** internal/api/{api.go,core.go,commands.go}, internal/cli/{cli.go,local,remote}, cmd/tariboy/main.go, scripts/{autonomous-e2e.sh,shared-images-test.sh,update-test.py}, docs/docs/{reference/commands.md,quickstart.mdx,images,binaries/operator-cli.mdx}.

**Interfaces:** Use commandkit.Command for built-ins, generated remote catalog and local declarations. Preserve cli.Run signature. ExitCode(err error) int maps usage 2, unavailable 3, interrupted 130, other failures 1. Map safe diagnostics to rpckit.Error.Data.

- [ ] TestOfflineHelp and TestUsageMatrix exercise every built-in with broken config, group help, misplaced arguments, --, raw RPC, flags in any position, --json errors, examples and completion. Run go test ./internal/cli/... ./internal/api and observe old behavior.
- [ ] Replace duplicate parsing and catalog definitions with declarations. Generate embedded metadata and reference docs from definitions. Keep watch and attach semantics. Render usage only for syntax failures, stable JSON stdout/stderr and text hints for ordinary errors. Update all positional image name callers to --name, preserving JSON arrays. Run go generate ./internal/cli/remote twice, assert deterministic generation, run scoped tests and commit.

### Task 6: Image diagnostics and progress

**Files:** libs/imagekit/{build,tfile}, tbox/internal/cli/cmd_build.go, core/{image.go,internal/image/store.go}, internal/api/api.go and tests.

**Interfaces:** Add BuildContext(ctx context.Context,opts Options) (Result,error) and optional stage callback in Options. Expose progress and warnings through core.Images, preserving existing Build entry. Use diagnostickit for safe domain errors.

- [ ] TestBuildDiagnostics checks absent manifest, malformed YAML, schema errors, missing prompt, invalid skill, resolver unavailable, tag/name, access and publish failures with distinct codes, positions when available and no private text. TestProgress checks cancellation, cache hit, ordered real stages and warnings. Run go test ./build/... in imagekit to confirm red.
- [ ] Instrument existing build and resolver path, propagate context to long work and check before publication. Keep shared store semantics and tbox reuse. Check CLI/API fixtures with missing manifest and prompt and successful build. Run affected module tests and commit.

### Task 7: Daemon log integration and module contracts

**Files:** internal/{config,daemon,cli/local}, libs/moduleproto/{manifest.go,README.md}, core/internal/module/package.go, examples/modules/echo, go.mod files, scripts/core-boundaries.py.

**Interfaces:** Use logkit.Open and Read with INFO, 20MB, five files and 14 days. Add optional commandkit declarations, public result schema, stage IDs and private progress messages to moduleproto. Keep command name and service method distinct.

- [ ] TestDaemonLogs checks JSONL, request IDs, CLI filters and follow after rotation and offline. TestBindings rejects duplicate, reserved and malformed schemas. Confirm failures in affected packages.
- [ ] Connect slog, config and daemon logs reader. Preserve private log ownership during CLI redirection. Validate module metadata and handshake capabilities. Wire published stage 1 dependencies into workspace, consumers and isolated smoke scripts. Run make check, inspect generated changes, commit and open stage 2 PR.

## Stage 3 — operations over RPC and module execution

### Task 8: Runtime and operator RPC

**Files:** core/core.go, internal/daemon/{daemon.go,server.go,transport/watch.go}, internal/api/{api.go,operations.go}, internal/config/config.go, Go module pins and integration tests.

**Interfaces:** Runtime exposes operationkit store initialized on its DB. One manager per daemon. daemon.operation.start takes a command and named parameters, returns ID. list, inspect, logs, cancel and cleanup use typed requests and results. inspect is watchable with last sequence.

- [ ] TestOperationRPC proves authorization on both transports, bounded pages, coalesced final update, no duplicate execution, recovery and no deadlock with one SQL connection. Run go test ./internal/api ./internal/daemon/... before registration.
- [ ] Connect lifecycle, hourly and startup maintenance, cancellation, safe errors and event refresh. Keep direct method calls synchronous. Verify restart with active shim, disabled TCP and optional authenticated TCP. Run scoped race tests and commit.

### Task 9: Background executors and client

**Files:** core/internal/module/{package.go,host.go,process.go}, internal/{api,cli/remote}, libs/moduleproto, examples/modules/echo, scripts/{echo-test.sh,operations-test.py}, Makefile and documentation.

**Interfaces:** Map image build, module install/uninstall and declared module operations to authorized executors. CLI follows start ID through watch plus sequence reads or returns --detach. Register operation list, inspect, logs, follow, cancel and cleanup.

- [ ] TestApprovalIdentity rejects swapped packages and replacement uninstall targets. TestModuleProgress rejects foreign IDs, revocation and unsafe results. Isolated operations-test.py checks real CLI detach, Ctrl+C, late follow, watch reconnect, JSON and verbose output, cancellation, restart, log filtering, no modules by default and dynamic example. Confirm red.
- [ ] Bind preview digest to staged install and uninstall instance to approval. Host renders approved stages and validates public results. Integrate command discovery, docs, Bash completion and operation rendering. Verify full suite, commit, open stage 3 PR and merge after CI.

## Stage 4 — integration audit and release

### Task 10: Publish and deploy

**Files:** next module requirements and sums, scripts/set-version.sh managed pins, docs/docs/releases.mdx, acceptance scripts.

- [ ] Check remote consumer against merged code. Pin dependent modules to published revisions, verify go build and tests with GOWORK=off and no dependence on unpublished nested versions. Fix integration gaps with regression tests. Confirm old release pin fails the 0.901.0 candidate assertion.
- [ ] Run bash scripts/set-version.sh 0.901.0, verify both version commands, catalog regeneration, make full-check and root make check. Commit, open stage 4 PR, await all checks, merge and verify identical tree on main.
- [ ] Tag verified main next-v0.901.0. Watch next-release.yml, verify prerelease SHA, five digests, both archives, unchanged Latest and clean install. Test update from 0.900.0 in temporary HOME with real GitHub assets and an active stub iteration.
- [ ] Inventory live daemon identity and work. Use tariboy update 0.901.0, preserve existing data, check status, doctor, CLI, symlinks, RPC and version after deployment. If needed recover via managed rollback. Report PRs, release and operational limits.
