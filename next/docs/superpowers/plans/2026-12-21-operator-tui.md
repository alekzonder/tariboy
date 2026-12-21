# Operator TUI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver tariboy tui with direct conversation, iteration control and dedicated operator screens.

**Architecture:** Keep the Bubble Tea model in internal/cli. Reuse options, the command catalog, remote client and thread observer. Route all UI updates through the message loop.

**Tech Stack:** Go 1.26.3, Bubble Tea v2, Bubbles v2, Lip Gloss v2.

**Spec:** [Design](../specs/2026-12-21-operator-tui-design.md)

## Global Constraints

Only next/. English labels. No implicit daemon launch or automatic write retries.
Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private sockets.

## Review Focus

- Reject redirected input and JSON before connecting.
- Hide tool payloads and escape terminal control sequences.
- Prevent stale updates and drafts from crossing conversations.
- Keep unsupplied settings intact when clearing a field.
- Distinguish running exec and idle agents even when auto-start is enabled.

### Task 1: Tool presentation

Files in libs/harnesskit and internal/cli. Consume Event, produce safe Text and Status.
- [ ] Fail TestToolLabels on missing names for Codex, Claude and ACP. Assert no raw input leaks.
- [ ] Set known categories in codex.go, claude.go and acp.go. Merge results by turn and item in tui_events.go.
- [ ] Verify go test -C libs/harnesskit ./... and the CLI timeline test.

### Task 2: Workspace

Files in internal/cli. cli.go and catalog.go call runTUI with the active options and config.
- [ ] Fail TestTUICommand on missing offline help and redirected/JSON handling.
- [ ] Add dependencies to go.mod. Implement model in tui.go, presentation in tui_view.go and live reads via thread.go and tui_sessions.go.
- [ ] Test narrow layout, drafts, stale events, exec and session input routing in tui_test.go.
- [ ] Verify go test ./internal/cli and regenerate help with go generate ./internal/cli/remote.

### Task 3: Operator sections and forms

Files in internal/cli. Use remote.Catalog and commandkit.Command.Parse.
- [ ] Fail tests for uncovered built-ins and omitted, changed and cleared settings.
- [ ] Implement record selection and command routing in tui_sections.go, editing and execution in tui_forms.go. Keep module approval, password and attachment on native input paths.
- [ ] Document keys and limits in docs/docs/binaries/operator-cli.mdx and link from the command reference.
- [ ] Verify go test ./internal/cli/... and make check, then exercise the built CLI in a private terminal.
- [ ] Inspect git diff --check and the complete changes before handoff.
