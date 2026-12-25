# Unified Threads Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Route both owners through Threads while keeping Iteration as agent accounting.

**Architecture:** Threads stores context and controls a shim. Agent iteration bookkeeping is transactional with the thread and mail. HarnessKit owns native forks.

**Tech Stack:** Go 1.26, SQLite/goqu, JSON-RPC, TUI, generated Go and TS SDK.

**Spec:** [Unified threads](../specs/2026-12-25-unified-threads-design.md)

## Global Constraints

Only next/. Fresh data at deployment, no legacy data conversion. Each test uses private HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and listeners. Keep one_iteration, native-only fork, existing approvals, grants, mail, budgets and recovery. No added Execution table.

## Review Focus

- Late send must never start another agent iteration.
- Racing mail and manual launch must reserve at most one thread.
- An unsuccessful fork must not overwrite persistent context.
- A module with existing thread grants must not gain agent access.
- Restart must not relaunch a live shim or replay a request.

---

### Task 1: Native adapter

- [x] Add failing Codex fork tests in libs/harnesskit. Assert `thread/fork` receives the original ID, the new ID differs, unsupported transports fail and no fallback request occurs.
- [x] Run `go test -C libs/harnesskit ./...` before and after implementing Config.ForkSessionID string and Capabilities.Fork Support in catalog.go and the Codex handshake. Verify against an isolated CLI.
- [x] Commit adapter and tests once green.

### Task 2: Thread execution

- [x] Add failing standalone process tests to core, check that exec and tmux run without agent records, stream logs, reject stale input, cancel and recover.
- [x] Use core/thread_runtime.go, core/internal/execution and core/shim to share process launch, status and result handling. Store ExecutionMode on thread.Config. Preserve session idle/unload and standalone proxy checks.
- [x] Run `go test -C core -tags=tmux ./...` and commit on success.

### Task 3: Agent integration

- [x] In core tests pin thread ID equality for persistent, inequality for fresh, reset, failed fork, stop/restart and private module access.
- [x] Update core/loop.go, iteration_session.go, agent.go and internal agent/iteration/thread records. Save ThreadID, CurrentThreadID, Agent and instance with lifecycle events, never before mail claim. Use the thread supervisor, reject parallel starts, clean up on agent removal. Add native fork to core/threads.go for both owners, keep original immutable.
- [x] Restrict module access in core/thread_commands.go. Verify `go test -C core -tags=tmux ./...` and commit.

### Task 4: Clients and release

- [x] Add failing operator tests for filter, fork, modes, thread logs/output, explicit starts and stale send. Update internal/api/threads.go, CLI/TUI and operator docs. Keep iteration endpoints.
- [ ] Run `go generate ./internal/cli/remote`, `make generate-clients`, check generated SDK compatibility and exercise scripts/threads-test.py against isolated state.
- [ ] Run make check and make full-check. Resolve failures, review diff, commit and open PR. Wait for successful checks then rebase merge.
- [ ] Prepare next minor with scripts/set-version.sh on merged main. Verify published dependencies, versions and release checks, merge the release PR after CI, tag next-vX.Y.Z and verify published assets.
- [ ] Verify installation and paths, stop the target and its shims, clear only this experimental instance's data, deploy the release and verify its version, status and empty agent list.
