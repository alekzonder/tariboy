# Go HarnessKit Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver, publish and install next 0.903.0 with one Go interface for native harnesses, verified proxy routing and discoverable settings.

**Architecture:** One standalone harnesskit owns all adapter decisions, process and terminal primitives. The shim supervises each execution, enforces deadlines and guards IPC. The host owns policy, operator authorization, ephemeral credentials and the capability cache.

**Tech Stack:** Go 1.26.3+, native Claude Code stream-json, Codex App Server, OpenCode ACP, tmux, JSON-RPC and WebSocket.

**Spec:** [Approved design](../specs/2026-12-18-harnesskit-adapters-design.md)

## Global Constraints

- Paths relative to next/. No old-tree imports, UI, tbox changes, migrations, delivery queues, automatic transport fallback or separately installed adapter dependencies. No shell interpolation of user input.
- For each task use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private listeners. Never test against live data, credentials or port 9990. Use local upstream doubles for real client probes.
- One reviewed PR per stage. Include tests and corresponding docs. Run git diff --check, make check in next and root make module-names-check before merging code. Wait for all required CI jobs. Rebase merge only, fast-forward main, verify trees. Publish library changes before pinning them in downstream Go modules. Split prerequisite fixes where necessary.
- For native sessions preserve single ownership, unknown outcome safety, permission handling, conditional resume, fresh credentials and explicit reset. Never put private frames, prompts, terminal bytes or credentials in ordinary logs or public errors.
- Before any proxied prompt require provider, verified version, mode and lease. Deny unknown combinations. Cache contents cannot authorize routing. Real harnesses remain external executables.

## Review Focus

1. A streamed Claude reply with a duplicate final message must display once, including Unicode.
2. Model aliases absent from discovery must survive input validation and provider rejection must remain visible.
3. Literal terminal input named Enter must stay distinct from a keystroke. Two attached clients must survive independent resize and detach.
4. Requests racing a cancellation, process exit or daemon restart must not be replayed or target a replacement run.
5. Cached discovery must never cross provider or project boundaries, override a new binary version or leak access.

---

### Task 1: Direct Claude sessions in Go

**Files:** libs/harnesskit/{claude,catalog,wire,session,acp}.go, session_test.go, claude_test.go, README.md, docs/docs/architecture/iteration-loop.mdx.

**Interfaces:** Preserve Open(ctx, Config) (*Session, error), Session methods and ReadHistory(ctx, Config) ([]Event, error). Implement native initialization and control behind them, no dependency on the old adapter.

- [ ] Add TestClaudeStreamJSON with a direct CLI double checking two turns, split Unicode, one copy of streamed + final text, fallback final-only text, permission/deny, cancellation, explicit rejection and process loss. TestClaudeResume must reject unsafe IDs, retain native ID and read without an extra model call.
- [ ] Run GOWORK=off go test -C libs/harnesskit -run Claude. Expect missing direct invocation.
- [ ] Implement direct claude print with bidirectional stream-json, native ID before prompt, native history, version inspection and managed environment. Probe real CLI with private HOME, no npm or Node on PATH and fake Anthropic. Gate settings, resume, approvals, cancellation and steering on actual support. Preserve Codex and OpenCode behavior.
- [ ] Run GOWORK=off go test -C libs/harnesskit -race ./... and verify real proxy and native paths. Document limitations. Commit the adapter and regressions.

### Task 2: One Harness contract and catalog

**Files:** libs/harnesskit/{harness,catalog,session,wire,codex,claude,acp,discovery}.go and associated tests, README.md.

**Interfaces:** New(Config) (Harness, error), Config.Mode (exec, tmux, session), Status and KeyItem per spec. Discover(context.Context, Config) (Capabilities, error) returns even partial settings. Supply mode, provider, offline history, acceptance and verified route metadata through the catalog and Status.

- [ ] TestHarnessContract asserts New starts nothing, one Start, repeatable Close, support states and no side effects on unsupported methods. TestDiscover checks pagination, unknown model and effort strings, model-specific effort, strict permission settings, no prompt or persistent session.
- [ ] Run go test -C libs/harnesskit -run 'HarnessContract|Discover' and confirm missing API.
- [ ] Implement the shared interface for session and catalog lookup for every supported mode. Keep adapter protocol dispatch internal. Snapshot current request and acceptance atomically. Distinguish initial agent prompt, active-only iteration steering, and thread Send. Retain Open compatibility. Query all Codex model pages, available Claude metadata and OpenCode provider choices on demand. No cache in library.
- [ ] Run standalone race tests and exercise model discovery with real clients. Commit contract, capability docs and tests.

### Task 3: Process and terminal backends

**Files:** libs/harnesskit/{process,terminal,launch,skills}.go, Go dependencies, tests and README.md. Sources to extract from core/internal/execution/harness and core/shim/shim.go. Switch consumers and delete duplicates in task 4.

**Interfaces:** Implement task 2 Harness for exec and tmux. Supply Config with prompt, pinned skills, output destinations, startup lease and optional supervisor integration. Keep command generation in library. Expose preflight for verifying actual executable, mode, provider and proxy route.

- [ ] TestProcess and TestTerminal assert initial prompt, cwd, exit status, close/cancel, lifecycle events, unsupported input in exec, literal Enter, Unicode, multi-line paste, one final Enter, explicit key sequences, two PTYs and detach. TestRoute rejects unknown versions before input.
- [ ] Run go test -C libs/harnesskit -run 'Process|Terminal|Route'. Verify failures on absent backends.
- [ ] Reuse existing launch, native skills, process control and private tmux primitives in harnesskit. Preserve stage ownership and inherited startup locks. Implement literal paste without shell interpolation. Keep deadlines, resource accounting, durable results, supervisor IPC and recovery in shim. Validate routes against local providers in each mode, including background requests. Leave unverified routes disabled.
- [ ] Run standalone race tests and tmux integration. Commit implementation, tests and documented supported combinations.

### Task 4: Switch core and shim to the shared object

**Files:** core/{agent,prepare,iteration,iteration_session,threads,thread_runtime,loop}.go, core/internal/execution, core/shim, internal/daemon/daemon.go, libs/aiproxy as needed, go.mod pins and consumer tests.

**Interfaces:** Consume New, Discover and catalog metadata. Produce Iterations.Screen(ctx, id) (string, error), Iterations.SendKeys(ctx, id, []harnesskit.KeyItem) error and existing Send for tmux and active session iterations.

- [ ] Add TestUnifiedExecution checking exec, tmux and session across restart, late steering, cancellation before handshake, ID preservation and terminal targeting. TestProxyGate must deny missing keys, unknown route and failed lease before prompt in all modes including stored agents.
- [ ] Run go test ./core/... ./internal/daemon/... and confirm expected failures.
- [ ] Pin merged libraries. Delegate all native modes to Harness, remove duplicate adapter code and name switches from core/shim and host routing. Preserve thread guards and binding checkpoints. Retain shim watchdog, supervisor token and active process identity. Enforce verified routing on launch and restore. Keep agent image and tool ownership in core. Update architecture pages.
- [ ] Run focused race tests, private restart integration and bash scripts/core-consumer-test.sh --published-deps. Commit host integration and tests.

### Task 5: Operator commands and discovery cache

**Files:** internal/api/{threads,commands,core}.go, internal/daemon, internal/cli, generated catalog, scripts/threads-test.py, relevant guides and tests.

**Interfaces:** Extend harness inspect NAME --mode MODE --model MODEL --refresh, iteration screen ID and iteration send-keys ID --items JSON. Existing iteration send ID TEXT handles tmux. RPC and CLI use the same schema.

- [ ] TestDiscoveryCache checks 5 minute expiry, refresh, failed refresh with stale notice, no cached empty failure, provider, version, mode, cwd and model isolation. TestTerminalCommands covers private authorization, exact text, keys, size, inactive run, resize and unsupported mode.
- [ ] Run go test ./internal/api/... ./internal/cli/... ./internal/daemon/... to see missing commands.
- [ ] Implement bounded in-memory cache in host, safe context keys and partial results, no cached credentials or live state. Wire typed operator-only terminal calls, help, JSON and error mapping. Update docs and run go generate ./internal/cli/remote.
- [ ] Run focused tests and python3 scripts/threads-test.py, verify generation clean, commit.

### Task 6: Distribution, release and installation

**Files:** next version pins through scripts/set-version.sh, go.mod, docs/superpowers/2026-12-18-harnesskit-adapters-report.md, scripts as needed.

**Interfaces:** Four existing binaries, next-v0.903.0 GitHub Actions prerelease and tariboy update 0.903.0.

- [ ] Verify all spec acceptance scenarios against native CLIs without adapter runtimes. Record actual matrix, unsupported operations, checks and paths. Address gaps with regressions and reviewed prerequisites. Confirm published Go dependencies with workspace disabled.
- [ ] Run bash scripts/set-version.sh 0.903.0, bash scripts/set-version.sh --check, make full-check and both version commands. Review full change, commit release, merge after green CI.
- [ ] Push tag next-v0.903.0 at verified main, wait for both Linux builds, validate manifest, checksums and unchanged stable Latest. Inspect active operations. Install via update and confirm process, symlinks, CLI and RPC. Preserve previous release.
- [ ] Remove only the known obsolete user-local adapter and exact symlink after checking ownership and active users. Preserve user CLI and data. Repeat isolated tests on exact installed binary copies. Record deployment evidence and risks.
