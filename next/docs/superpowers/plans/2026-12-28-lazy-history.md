# Lazy thread history Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Read backwards on demand in Web and TUI while continuing to receive live events.

**Architecture:** Each adapter owns its continuation. The shim and Core carry one page, RPC binds the cursor to operator scope and clients prepend chronological events. Legacy reads remain available.

**Tech Stack:** Go, HarnessKit, JSON-RPC, TypeScript, React, Bubble Tea.

**Spec:** ../specs/2026-12-28-lazy-history.md

## Global Constraints
- Work in next/ on fix/next-history-pages. Isolate HOME, base, runtime and listeners.
- Preserve the 1 MiB RPC and 16 MiB shim limits. Use 50 events maximum.
- Keep Core API 1.14 with id, run_id, cursor and events, next. No absolute count is required from native sources.

## Review Focus
- A new turn arrives between two pages.
- A large turn or a JSONL row crosses the page boundary.
- A cursor is reused after eviction or under another identity.
- A pending read finishes after switching threads.
- A live delta arrives while the viewport is anchored above the tail.

### Task 1. Native adapters
Files in libs/harnesskit include session.go, codex.go, claude.go and new history_page.go and history_page_test.go.
- [ ] Add failing tests for reverse pages, a split turn, multiline session logs, changed boundaries and append while reading. Assert oldest-to-newest page contents and a terminating cursor.
- [ ] Run go test ./libs/harnesskit -run HistoryPage and verify red.
- [ ] Implement HistoryPage{Events []Event, Next string}, (*Session).HistoryPage(ctx,cursor), Config.ReadHistoryPage(ctx,cursor) returning (HistoryPage,*string,error), and PageHistory(events,cursor) for replay. Page readers return (HistoryPage,error) except the config method. Bound native cursors and validate all offsets.
- [ ] Run go test ./libs/harnesskit and commit the adapter changes.

### Task 2. Web
Files in libs/conversation/src include store.ts, index.ts, reconcile.ts and store.test.ts. UI files in ui/features/threads include source.ts, source.test.tsx and conversation.tsx.
- [ ] Assert only the latest page loads, then trigger loadOlder while delivering live data. Test stale results on switch and stable keys without native IDs.
- [ ] Run npm test -- ui/features/threads/source.test.tsx libs/conversation and verify the eager loader fails.
- [ ] Expose optional historyPage, guard concurrent reads, prepend and preserve the viewport. Load near the top within 200 px on upward movement. Provide a short-page and retry control. Keep the existing old-server path.
- [ ] Rerun tests, typecheck and commit.

### Task 3. TUI
Files in internal/cli include tui.go, tui_history.go, tui_sessions.go, thread.go, tui_history_test.go, thread_test.go and tui_watch_test.go.
- [ ] Assert latest-first SDK reads, a live update while older events are pending, offset preservation and discard after selection change.
- [ ] Run go test ./internal/cli -run TUI and verify the old method fails.
- [ ] Use Core.Thread.HistoryPage with fallback for sdk.ErrIncompatible. Dispatch an independent tea.Cmd from keyboard and wheel scroll, guard epoch and cursor, preserve viewport and unread state.
- [ ] Run go test ./internal/cli and commit.

### Task 4. Core and transport
Files include core/threads.go, core/iteration_session.go, core/shim/session.go, internal/api/history.go, internal/api/threads.go, corresponding tests and docs/docs/architecture/index.mdx.
- [ ] Verify missing page support and add assertions for >16 MiB, scoped cursor rejection, cache misses and legacy shims.
- [ ] Add Threads.HistoryPage(ctx,id,run,cursor) returning (harnesskit.HistoryPage,error). Reuse thread guards and agent history access. Pass a page through history-page on the private socket. Check scope for each RPC and regenerate contracts.
- [ ] Run go test ./core ./core/shim ./internal/api and make check. Verify the browser and TUI, inspect diff, commit and update PR #601.
