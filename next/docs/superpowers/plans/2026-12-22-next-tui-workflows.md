# Next TUI workflow implementation plan

**Goal** — Keep the conversation visible when deciding permissions, make frequent actions direct, and reduce clutter on small terminals.

**Architecture** — Reuse the Bubble Tea workspace, command catalog, harness events and existing RPCs. Keep English labels and the complete CLI available. Do not change storage, permission policy or automatic retries.

**Stack** — Go 1.26, Bubble Tea v2, Bubbles and Lip Gloss. See [operator design](../specs/2026-12-21-operator-tui-design.md).

## Scope and verification

Work in a separate worktree under next/. For each task add failing tests to internal/cli, run the focused tests, implement and rerun. Use a fresh HOME, base, runtime and private tmux socket.

- [x] In tui_actions.go, tui_sections.go and tui_navigation.go filter F2 by thread state, active iteration and transport. Open reads without ID forms. Keep rare commands searchable in Ctrl+K. Check completed and live runs and short pages.
- [x] In tui.go and tui_view.go review pending thread permissions with the matching tool and directory. Default to a safe choice, reject stale IDs and display outcomes. Test concurrent approvals and missing context.
- [x] In tui_forms.go and tui_choices.go require explicit removal/reset, simplify creation and settings, distinguish defaults and edits. Verify keyboard and mouse, dirty forms, JSON and loaded threads.
- [x] In tui_view.go and tui_forms.go clean terminal previews, restore after detach and improve tool and Markdown presentation. Preserve redaction, Unicode, literal code and exact expanded commands.
- [x] In tui_status.go and tui.go preserve title suffixes, open a search match on Enter, switch groups, collapse the sidebar and navigate tools by keyboard. Check drafts, focus and narrow sizes.
- [x] Update F1 and docs/docs/binaries/operator-cli.mdx. Run go test -race ./internal/cli/..., make check and a private tmux smoke. Inspect git diff --check and changes before committing.

## Delivery

- [ ] Open the feature PR, wait for checks, rebase merge.
- [ ] From merged main use scripts/set-version.sh for the next minor, document changes, verify make full-check and CLI versions. Rebase merge the green release PR.
- [ ] Tag the merged release, verify prerelease assets, checksums and stable Latest. Check active operations before the managed server update and verify the installed CLI and daemon.
