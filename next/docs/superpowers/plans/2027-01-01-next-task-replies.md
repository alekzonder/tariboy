# Tasks reply tracking Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Identify outstanding replies on each task and optionally pause and restore work by queue policy.

**Architecture:** Tasks owns active requests and the return status in tasks.db. The comment transaction applies the final recipient set before evaluating status. Clients consume the Tasks contract.

**Tech Stack:** Go, SQLite, goose, goqu, OpenRPC, React, Storybook.

**Spec:** [Approved design](../specs/2027-01-01-next-task-replies-design.md)

## Global Constraints

Work inside next/ only. Isolate HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and listeners for tests.
Keep the six statuses and existing access checks. No history backfill. No automatic replay of writes.
Use manual, semi (default) and automatic queue modes. Keep the existing Mail notice semantics.

## Review Focus

- Replaying an old comment must preserve a later request.
- A single reply that mentions someone else must keep the task paused.
- A manual pause with no requests must survive a discussion.
- A reused login must never inherit an old request.
- A stale dismissal must never erase a new request.

---

### Task 1. Store and lifecycle

Files in modules/tasks/internal/store. Consume Store.Do and the existing mention parser.
Expose Task.WaitingFor []string, Task.ReplyRequests []ReplyRequest (recipient, comment_id, created),
Queue.ReplyMode string and optional Input.WaitingFor, Input.ReplyMode strings.

- [ ] In replies_test.go add TestReplyModes and TestReplyLifecycle using setup, create, run and show.
  Assert `task.Status == "waiting" && slices.Equal(task.WaitingFor, []string{"bob"})`
  after customer answers mentioning Bob. Cover all five review cases, both return statuses,
  closure, subtasks, transfer, access loss, mode changes, concurrent replies and rollback.
- [ ] Run `go test ./internal/store -run Reply` in modules/tasks and confirm missing fields.
- [ ] Add migrations/sqlite/00003_replies.sql and extend store_test.go for upgrade, restart and empty lists.
  Add reply_requests keyed by task and instance, queues.reply_mode and tasks.return_status.
- [ ] Implement replies.go, types.go, comments.go, tasks.go and access.go changes.
  Apply the spec transition table once per transaction, version changes once and reuse durable events.
  Implement queue-mode(queue,reply_mode), dismiss(key,waiting_for,version) and list(waiting_for).
  Check write rights, operator-only policy and visibility before pagination. Reconcile revocations and Goal.
- [ ] Run `GOWORK=off go test ./internal/store` and confirm all tests pass. Commit store changes.

### Task 2. Public API and tools

Consume the store fields above. Produce Tasks API 1.3, ttasks and generated Go and TS clients.

- [ ] In modules/tasks/contract_test.go and internal/cli tests check
  `ttasks list --status waiting --waiting-for customer`, `ttasks dismiss DEV-1 bob`
  and `ttasks queue-mode DEV automatic`, including stale versions and invalid modes.
- [ ] Run `go test ./...` in modules/tasks and confirm the new commands are missing.
- [ ] Extend contract.go, commands.go, main.go, module.json and internal/cli bindings.
  Keep existing arguments optional and old request IDs compatible. Update docs/docs/modules/tasks.mdx
  and store/skills/tasks with the three flows and warning about comment-only participants.
- [ ] Run `make generate-clients`, `make clients-check` and module tests. Commit API and documentation.

### Task 3. Workbench and delivery

Consume regenerated Tasks client via modules/tasks/ui/src/api.ts and data.tsx.

- [ ] Create modules/tasks/ui/stories/replies.stories.tsx with realistic queue modes, waiting list,
  source link, dismissal and filter. Verify keyboard, narrow layout, disabled, empty, error and loading states.
  Present Storybook for explicit design approval before application changes.
- [ ] In ui/src/workspace.test.tsx and management.test.tsx assert the filtered list shows DEV-1,
  the source opens the correct comment, stale dismissal refreshes without losing drafts and mode saves.
  Run the package tests and confirm missing controls.
- [ ] Connect workspace.tsx, layouts.tsx, detail.tsx, conversation.tsx and management.tsx.
  Refresh through revision watches. Verify older provider compatibility and passing UI tests.
- [ ] Run `make check` and `make full-check` in next with isolated test paths. Inspect the diff,
  run `git diff --check` and commit. Push the branch, open a PR, wait for required checks,
  rebase merge and verify the merged revision before managed installation and health checks.
