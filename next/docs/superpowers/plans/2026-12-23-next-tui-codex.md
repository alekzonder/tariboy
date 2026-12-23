# Codex-style next TUI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give operators the approved Codex CLI interaction model across Tariboy sessions and ship it on the next channel.

**Architecture:** Keep the Bubble Tea workspace and existing watches. Derive list rows, action targets and mouse hits from the same ordering. Render activity independently of conversation output.

**Tech Stack:** Go 1.26.3+, Bubble Tea v2, Bubbles, Lip Gloss, Goldmark and Chroma for formatted replies.

**Spec:** [Approved design](../specs/2026-12-23-next-tui-codex-design.md)

## Global Constraints

Work from next/ in this worktree. No root changes, RPC changes, session storage or automatic retries of writes. Keep English labels and terminal-controlled background. Preserve redaction, destructive confirmations and credential locks. Use a fresh HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR, private tmux socket and private listener for all tests. Run each named test with `go test ./internal/cli -run NAME` before production edits and again after. Expect failures on the behavior named in each step and PASS after the change. Inspect diffs and commit only the listed files.

## Review Focus

- A pasted path or an arrow in a whitespace-only draft must not invoke a command.
- Project paths with identical basenames must stay distinct across live reordering.
- An old send may finish after another chat opens. Its warning belongs to the sender.
- A stream may split inside a table or code fence and then resize.
- A confirmation or narrow form must retain its target and keyboard priority.

### Task 1. Conversation content

Files in internal/cli are tui_markdown.go, tui_chat.go, tui_chat_test.go and tui_markdown_test.go. Dependency files are go.mod and go.sum.

- [ ] Fail TestTUIRichMarkdown on a table, nested list, quoted link, strike, fenced Go, literal control characters, wide glyphs and split deltas.
- [ ] Implement chatMarkdown(text string, width int) string. Use Goldmark with table and strikethrough extensions and bounded Chroma rendering. Preserve literal text and use display widths. Check that the final accumulated stream matches a single render at each width.
- [ ] Verify and commit the rendering change.

### Task 2. Sessions and input

Files in internal/cli are tui.go, tui_navigation.go, tui_sessions.go, tui_status.go, tui_view.go, tui_center.go, tui_commands.go and their tests.

- [ ] Fail TestTUICommandCenter and TestTUIShortcuts on the 100-column boundary, by Type default, Ctrl+G, equal basenames, by Project ordering, filter counts, left/down/right, Esc, drafts and mouse hits.
- [ ] Keep filtered() []sessionRow as the source for visible order. Use project(row sessionRow) string from server CWD, and stable target identity. Draw Command Center at 36 columns for 120, full width for 78. Give each pane its own footer and focus.
- [ ] Route context help, slash menu, Ctrl+X A/O, group jumps, Tab filters and n creation before ordinary editor input. Preserve form switching, literal paste, unsaved edits and locked pages. Use a common page offset for mouse and drawing.
- [ ] Verify and commit navigation and interaction tests.

### Task 3. Activity and safe delivery

Files in internal/cli are tui_activity.go, tui_activity_test.go, tui_watch.go, tui_sessions.go, tui_actions.go, tui_navigation.go, tui.go, tui_view.go and tui_status.go.

- [ ] Fail TestTUIActivity and TestTUIDeliveryWarning on loading, stale results, idle tick shutdown, elapsed time, approval priority and a timed-out send followed by a switch.
- [ ] Drive lightweight animation ticks only while visible work is pending. Format activity independently of renderFeed. Preserve elapsed time on navigation, handle reconnect separately and guard Esc with stopAction.
- [ ] Track unknown delivery by target, keep later drafts, provide F2 dismissal and check permission identity before accepting. Expose status near the composer without stealing focus.
- [ ] Verify and commit the activity and delivery change.

### Task 4. Layout and integration

Files in internal/cli are tui_view.go, tui_chat.go, tui_sessions.go, tui_history.go, tui.go, tui_forms.go and affected tests. Update docs/docs/binaries/operator-cli.mdx.

- [ ] Fail TestTUICodexLayout on conversation markers, thread and agent restoration, running and completed commands, compact confirmations, scroll anchors and dimensions 120 × 32, 78 × 32 and 30 × 14.
- [ ] Connect chatMarkdown to eventLine, format tools with status and bounded previews, keep tool hits in sync. Update conversation, editor, actions and workspace views. Preserve reader position and per-target tool expansion.
- [ ] Update F1 and operator documentation. Run go test -race ./internal/cli/... and make check. Exercise private tmux transitions and review the complete diff.
- [ ] Commit and push a feature PR. Wait for checks, address findings, rebase merge only the verified head.

### Task 5. Release and deploy

- [ ] From merged origin/main cut the next minor with bash scripts/set-version.sh, update docs/docs/releases.mdx, inspect pins, run make full-check and bash scripts/core-consumer-test.sh --published-deps. Verify both CLI version flags.
- [ ] Commit, push, check and rebase merge the release PR. Tag its merged commit next-vX.Y.Z. Verify CI, both archives, installer, release.json, SHA256SUMS and unchanged stable Latest.
- [ ] Check the managed installation and active operations. Update this host with tariboy update X.Y.Z. Check the version, daemon identity, RPC and installed files. Preserve rollback.
