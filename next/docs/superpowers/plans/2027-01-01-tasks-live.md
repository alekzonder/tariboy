# Tasks Queue Ledger live updates Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal** — Implement approved A in the existing Next Tasks workspace, release it and verify the managed installation.

**Architecture** — Watch an operator-only change token via the existing daemon WebSocket. A successful write invalidates the operator view, even if the first row stays the same. Reconcile from the existing paged reads. Retain the selected key, draft and connection feedback. A new connection always reads current state.

**Tech Stack** — Go module provider and generated clients, React UI SDK, Vitest, Storybook, Playwright.

**Spec** — [Queue Ledger A](../../design/tasks/live/BRIEF.md), [interactions](../../design/tasks/live/INTERACTIONS.md), [decision](../../design/tasks/live/APPROVALS.md).

## Global Constraints

Only next/. Keep Tasks UI inside modules/tasks/ui and Task goal in agent settings. Priority first, Importance ascending within priority. No polling, per-row watches, demo controls in production, new agent capabilities or automatic retries of writes. Tests use private HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and isolated listeners. No use of live data in tests. One green rebase-merged PR per stage. The lead owns GitHub actions, browser evidence and deployment.

## Review Focus

Unchanged first row, authorization, duplicate and concurrent notifications, stale reads, reconnect after lost writes, keyboard selection and drafts. Verify independent provider build and version compatibility. Preserve existing actions and workflow.

### Task 1: Notify operators of changes

Files in next/modules/tasks — contract.go, server and command/delivery code, internal/cli manifest, module.json, generated api and sdk, focused Go tests. Update next/docs/docs/modules/tasks.mdx for the contract.

- [ ] Add failing tests for operator-only tasks.items.revision({}), unchanged reads, successful edits outside the first row, queues, comments, goal changes and failed writes. Run go test ./modules/tasks/... from next.
- [ ] Expose a watchable opaque revision via Tasks API 1.2.0. Advance after committed changes including visible goal reconciliation, no read loop. Publish a payload-free invalidation through existing core.event.publish with retry and coalescing. A new provider launch must not reuse stale state. Preserve current list/show and delivery semantics. Avoid new persistence.
- [ ] Generate the manifest and clients with existing generators. Run go generate ./internal/cli/remote, make generate-clients, go test ./modules/tasks/..., GOWORK=off go test ./... inside the module. Inspect diffs, commit only owned files. Lead runs make clients-check and submits PR.

### Task 2: Connect Queue Ledger A

Files in next/modules/tasks/ui/src — workspace, agent-goal, screen, layouts, conversation, related components, CSS and tests. The lead owns next/ui/e2e/tasks.spec.ts, design evidence and user documentation.

- [ ] Write failing component tests for a changed non-leading task and draft retention, connection states, external goal update. Run Vitest for modules/tasks/ui.
- [ ] Replace list.watch(limit 1) with shared items.revision.watch({}) using the generated SDK. Keep existing paged reads, coalesce changes, ignore stale responses, refresh on reconnect. Keep stale data only for a transient disconnect, clear on access loss or identity change. Disable writes while offline or recovering, keep drafts and allow explicit retry on failure. No replay.
- [ ] Match A from docs/design/tasks/live/screenshots/final/A1440.png and A390.png in the existing host. Show Live, Offline or Syncing, the latest change in a restrained teal strip, selected task, status and counts. Keep all existing actions. Preserve selection across resort, input focus, caret, discussion reading position and draft. Announce once. Update agent settings on the same signal. Respect reduced motion.
- [ ] Run module tests, lint, formatting and typecheck. Commit owned files. Lead proves external edits, comment, reorder, queue and goal changes over two real clients in isolated Chromium, compares desktop and mobile images with A and runs integration checks.

### Task 3: Release Next

Files in next — version pins managed by scripts/set-version.sh, docs/docs/releases.mdx.

- [ ] Verify current pins, run bash scripts/set-version.sh 0.933.0 then bash scripts/set-version.sh --check, document new behavior, commit and check the clean release build with both CLI version commands.
- [ ] Lead verifies published dependencies and full checks, waits for all required jobs and rebase merges only the reviewed SHA.
- [ ] Lead confirms clean main, trusted origin, inactive operations and managed paths, runs make install from next with its backup and restart safeguards. Confirm CLI and daemon revision, enabled and running modules, desktop/mobile Tasks route and WebSocket subscription read-only. Retain backup for rollback.
