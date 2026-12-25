# Resilient Web UI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Keep the workspace usable when a server stops streaming updates.

**Architecture:** Runtime preserves the profile and successful query snapshots while its single connection retries. The SDK reports freshness independently of values. Threads uses Conversation Store for cached navigation and guards sends while recovering.

**Tech Stack:** React, TanStack Query, Zustand, TypeScript, Vitest and Chromium.

**Spec:** [Web UI при потере связи](../specs/2026-12-25-web-ui-reconnect-design.md)

## Global Constraints

- Work in next/ with isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and loopback ports. No live data or listeners.
- Keep RPC data in memory, existing IndexedDB draft scope, upload limits and API versions.
- Verify installation and principal before restoring subscriptions. Never replay a write automatically.
- Run Vitest from next/ with at most two workers.

## Review Focus

- A temporary identity timeout must preserve a draft without sending old filters.
- Logout during backoff must stop subsequent retries.
- A successful empty snapshot must replace cached rows.
- A cached conversation opened without a socket must receive live updates after recovery.
- A completed upload must never silently send an edited draft.

### Task 1: Runtime and SDK recovery

**Files:** ui/runtime/{connections,queries,workspaces}.ts, provider.tsx, modules/catalog.ts, libs/ui-sdk/src/data.ts, ui/runtime/{drafts,workspaces}.test.tsx.

**Interfaces:** Extend ReadResult with optional stale boolean. Expose stale server IDs in useWorkspaceWatch. Keep ConnectionState.profileId and apis for the same disconnected profile. Preserve reconnect(server) as immediate retry.

- [ ] Extend the reconnect test with `expect(await screen.findByText("offline/online/")).toBeTruthy()`. Exercise empty replacement, per-server failure, draft edits through identity timeout, retry cancellation, revocation and changed identity.
- [ ] Run `npm test -- ui/runtime`. Expect missing cached data and no retry.
- [ ] Separate query keys from network readiness. Keep the last snapshot on transport loss. Preserve module scope and draft access locally. Schedule one retry per server from 1 second up to 30 seconds. Gate RPC until verified and invalidate retired profiles.
- [ ] Run `npm test -- ui/runtime`. Expect all runtime tests green. Commit runtime and SDK changes.

### Task 2: Workbench and Threads continuity

**Files:** libs/conversation/src/{index,store}.ts, ui/features/threads/{conversation,source,attachments}.ts*, ui/workbench, ui/playground/scenarios.test.tsx, ui/features/threads/attachments.test.tsx.

**Interfaces:** Consume stale snapshots from Task 1. Suspend conversation subscriptions independently of rendering. Use the existing profile and thread cache for returning to a conversation. Keep completed batches for explicit Send.

- [ ] Replace unavailable-screen expectations with checks for retained messages, scroll, draft edits and disabled actions. Navigate offline and recover. Interrupt upload and assert `expect(send).not.toHaveBeenCalled()`, edit the draft and check one upload and one explicit send.
- [ ] Run `npm test -- ui/playground ui/features/threads libs/conversation`. Expect disconnect cases to fail.
- [ ] Keep the view mounted, show Reconnecting… and Retry now, require fresh targets for actions and restart streams at their applied cursors. Keep in-flight uploads on socket loss. Display Files uploaded. Review and send. Reuse an unexpired matching batch only.
- [ ] Run the same Vitest command. Expect all green. Commit the workspace changes and tests.

### Task 3: Browser regression and delivery

**Files:** ui/e2e/{threads,playground,workspace}.spec.ts, ui/README.md and docs/docs/modules/ui.mdx.

**Interfaces:** Exercise the production export with the isolated daemon fixture and the public SDK from Tasks 1 and 2.

- [ ] Adapt the old disconnect checks. Close the RPC socket during a 22 MiB upload, hold reconnection, assert HTTP 200 and `expect(sends).toHaveLength(0)`. Restore the socket, send explicitly and compare the fixture digest. Cover POST failure separately.
- [ ] Verify on the isolated Chromium suites, comparing against the pre-change failure. Fix any gaps exposed by browser tests. Document stale reads, recovery, limits and retry behavior.
- [ ] Run `make check` and `make full-check`. Expect passing checks. Inspect the diff, commit tests and docs, review the branch, push a PR and rebase merge after CI.
