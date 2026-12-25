# TUI Agent Threads Implementation Plan

> **For agentic workers:** Use superpowers:executing-plans for the steps below.

**Goal:** Keep the session list compact and make every agent thread selectable.

**Architecture:** Derive the two lists from the existing session snapshots.
Save the parent list state while browsing one agent and reuse session selection.

**Tech Stack:** Go, Bubble Tea v2, Lip Gloss.

**Spec:** [Agent threads](../specs/2026-12-25-tui-agent-threads-design.md)

## Global constraints

Only change the next TUI and its docs. Use isolated HOME, base and runtime.
Keep RPCs, session lifetime and approval decisions unchanged.

## Review focus

- Search and project groups cannot expose hidden rows.
- A pending approval counts its owner once.
- A live refresh preserves the focused identity or handles removal.
- A draft survives entering and leaving the list.
- A narrow terminal keeps the count and back action usable.

## Task 1 — Browse one agent's threads

- [ ] In internal/cli/tui_center_test.go add TestTUIAgentThreads covering
  an independent thread, two agents, a pending approval and parent filters.
  Check keyboard and mouse selection, drafts, empty results and live removal.
- [ ] Run `go test ./internal/cli -run TestTUIAgentThreads`. Expect the mixed list to fail.
- [ ] In internal/cli/tui.go and tui_center.go store the parent settings and
  derive visible rows before search and status counts. Use the same rows for clicks.
- [ ] In tui_commands.go and tui_sessions.go handle back, direct opens and
  refresh. Update shortcuts in tui_view.go and docs/docs/binaries/operator-cli.mdx.
- [ ] Repeat the focused test, then run `go test ./internal/cli` and `make check`.
  Review the diff, commit, push and rebase merge after PR checks pass.
