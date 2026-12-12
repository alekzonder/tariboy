# Read Tasks inputs outside writes and previews for PR 7.4.1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prepare the Tasks read paths for one bounded call per required projection. Keep workflow previews offline and keep the only writer available while reading the environment.

**Architecture:** Keep the existing runtime, agent source, global shell and local tag resolver. Reuse an actor for a title batch. During preview use only the validated preparing agent projection for read-only access. Retry one completely rolled-back operation if following a changed tag needs environment names, passing those names to the next attempt.

**Tech Stack:** Go, SQLite, modproto projections, existing Tasks services and workflow fixtures.

**Spec:** [design](../specs/2026-12-12-tasks-module-pr741-read-boundaries-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-read-boundaries` from `e52ec185`. Follow AGENTS.md. Use a failing behavioral test before changing production code. Inspect all staged hunks and run `git diff --cached --check` before committing without trailers. One task per commit. Use only tests under temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` with `TARIBOY_HTTP_ADDR=127.0.0.1:0`. Never run or probe a live daemon.
- Module files are in `internal/modules/tasks`. The service lives in its `tasks` subdirectory. Keep 0/1/0, version, database schema, rights, error messages, prompt bytes, snapshots, script files and CLI unchanged. No new transport yet. No shared caches across requests. No remote lookup or shell call with the single writer occupied.
- Run the named focuses and `go test -p 2 -count=1` on affected packages. Use `-race -p 1` on the new tests. The controller handles aggregate checks.

---

### Task 1: Check orphan recovery with and without process proof

**Files:** `workflow_observe_test.go`, `workflow_supervisor_test.go` only.

- [ ] Reproduce the deferred PR 7.3 test issue on Linux without changing production files. Use a temporary Go overlay replacing the `procRoot` default in `workflow_supervisor.go` with a nonexistent directory. Run `go test -count=1 -overlay "$overlay" ./internal/modules/tasks -run '^TestSupervisor(ShutdownRecoversReleasedRecorder|TerminatesOnlyProvenOrphans)$'` in isolation. RED — both tests expect the group gone even though identity verification is deliberately unavailable.
- [ ] Keep both tests exercising recovery on every platform. When the test process cannot access `procRoot/self`, verify the unproved group stays alive until fixture cleanup. When available, preserve the current group disappearance assertion, ownership checks and unrelated process assertion. Avoid depending on the production proof function to choose the expected outcome. Keep deadlines, tested code and process guards unchanged. Preserve existing explicit no-proof and protected-PID coverage.
- [ ] GREEN — repeat the overlay test and run ordinary and focused race suites for the module. Commit `Respect process proof availability in workflow recovery tests`.

### Task 2: Keep workflow previews offline

**Files:** `prepare.go`, `goal_prompt_workflow.go`, `prepare_test.go`, `goal_prompt_adapter_test.go`, `tasks/agent_snapshot.go` and tests as needed.

- [ ] Use `newPrepareEnv`, `workflowTask`, `request` and a recording agent source which fails every read. Preview the actual workflow Goal with and without a pending customer question. Compare the full result with the same fixture before losing access. Without a wait require the exact status instructions. In a separate case call `askCustomer` to select the Goal before asking. Check the original holder-specific wording instead of the instructions. Both previews must perform no drain, Core call or write and return zero labels. Verify group-only access and holder-only read rights directly with the adapter or service. Retain the missing and mismatched name failures and group visibility checks. RED — `go test ./internal/modules/tasks -run PrepareDryRun` shows the workflow preview calls the agent source and silently loses instructions.
- [ ] After `agentViewFor` validation, carry a read-only actor using that same name and group through the two workflow reads. Use `NewAgentSnapshot` or the existing equivalent to avoid fetching the full directory. Keep normal preparation, child and letter attribution, former-holder restrictions, customer access and Goal changes on their existing authorization paths. No context globals or viewer override for other agents.
- [ ] GREEN — repeat the focus, workflow prompt and labels goldens, affected suites and race focus.
- [ ] Commit `Render workflow previews from the validated agent configuration`.

### Task 3: Read one visibility snapshot per title batch

**Files:** `tasks/task_titles.go`, `tasks/task_titles_test.go`.

- [ ] Reuse `fakeAgentSource` to count projection reads. Test original keys, aliases, a missing or hidden and broken row, duplicates and the 500-key bound. Verify an empty input or oversized input triggers no reads. An unavailable directory yields the same empty best-effort map. RED — `go test ./internal/modules/tasks/tasks -run TaskTitles` counts multiple pairs.
- [ ] Resolve the requesting actor once before the first lookup with `s.actor`. Pass it by value to every `GetTask`. Keep title filtering and existing errors. No different authorization for cached credentials or previous holders.
- [ ] GREEN — repeat the focus, run the service and module suites and race focus.
- [ ] Commit `Resolve agent visibility once per task title batch`.

### Task 4: Move global environment reads outside queue transactions

**Files:** `tasks/{workflow_binding,workflow_upgrade,workflow_secrets,service,requeue,workflow_sources}.go`, `tasks/{workflow_follow,workflow_upgrade,workflow_secrets,requeue,workflow_sources}_test.go`.

- [ ] Run the real resolver with `workflowFixture`, `seedBindingImage` and a callback that must be able to issue a bounded `SELECT 1` on the same single writer. Cover the next new task after tag movement, startup and publication tag following, upgrade, requeue and a source result with two new keys. Confirm one environment read per changed queue per operation (a sweep considers queues independently) and none when creating with an unchanged, pinned, unresolved or missing tag, on a replay, or without any workflow. Keep the existing binding and upgrade preflights. RED — `go test ./internal/modules/tasks/tasks -run 'Follow|Requeue|SourceItems|Upgrade'` cannot reacquire the writer.
- [ ] Make `followQueueWorkflowTx` consume the names when available and ask the caller to roll back when they are needed. Do this only after checking the local resolver, candidate digest and manifest. Forward the names already passed to `upgradeTargetTx`. Pass a non-nil empty map for a successful empty environment and do not cache it across operations.
- [ ] Keep retries local. Return an internal signal from the first transaction, close and roll it back, read names from the existing callback, retry once from the top of the write. Ensure all three `createTaskTx` callers and the standalone `followQueueWorkflow` use this logic. Keep eager closes local to one attempt. Re-enter with the original actor so retry refreshes the group projection. Re-read the dispatch snapshot too, including for a requeue and source completion. Keep forwarding the operation context to the callback. Check cancellation before starting the retry. Recheck the queue, binding, tag, image, revision, request, dedupe and keys inside the second transaction. Preserve handling for blocked follows, invalid source items and missing images. The signal never escapes through the API. Do not retry cancellation, shell or database errors.
- [ ] Force callback failure and change a tag, queue revision or source binding during the lookup. Move the tag on the second unseen source item so the first task, event and key must roll back. Test loss of parent access during callback. Assert no duplicate event, task, request, source key, notification or eager close. Batches either commit once or roll back. Verify the old task stays open on requeue failure. Add bounded tests before production code and repeat them after implementation.
- [ ] GREEN — repeat the focuses and affected package suites. Run focused race tests and the implementation's complexity checks.
- [ ] Commit `Release the Tasks writer before resolving global environment names`.

## Integration and landing

- [ ] Check the full diff and `git diff --check e52ec185`. Verify 0/1/0, exact wire and prompt snapshots, an offline preview containing the actual status instructions, the two title read counters and successful single-writer reentry. Repeat workflow and queue client tests. Run `make backend-check` for Go-only changes and `make check` for mixed changes. Build before Workflow and Compose E2E and verify both version forms. Follow AGENTS.md full verification if scope expands into end-to-end scripts, packaging or Desktop behavior.
- [ ] Complete branch review, resolve findings, push and open the PR. Verify both jobs on the reviewed SHA before rebase merge, fast-forward and push main, compare tips. No release or version bump.
