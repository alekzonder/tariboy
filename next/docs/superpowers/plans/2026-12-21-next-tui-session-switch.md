# Next TUI session switching implementation plan

**Goal** — Open a thread or agent from any workspace page and ask before
discarding form edits. Return to the session list with Left on an empty composer.

**Architecture** — Keep the existing Bubble Tea page stack and the separate
conversation drafts. Share one navigation decision for keyboard and mouse.
Compare each form with its opening values, including the active field.
Use the existing menu renderer for a two-choice confirmation.

**Stack** — Go, Bubble Tea v2, Bubbles and Lip Gloss. See
[operator TUI](../specs/2026-12-21-operator-tui-design.md).

## Constraints and review focus

- Use an isolated HOME, base, runtime and tmux socket. Keep credential locks.
- Left must move the caret in a nonempty message, including whitespace.
- Nested searches and choice menus must not hide edits underneath.
- Defaults and reverted changes must not trigger confirmation.
- Enter on the default choice or Esc must keep edits. An affirmative choice
  must open the original target even if a refresh reordered the list.
- Keep the session cursor visible without color and on narrow terminals.

## 1. Pane navigation

- [x] In internal/cli/tui_navigation_test.go fail TestTUIComposerLeft and
  TestTUINestedSwitch for empty and nonempty input, both targets, session
  search, filtered nested menus, Tab, Enter and the visible cursor.
- [x] Route Left in internal/cli/tui.go, update switchPane in tui_navigation.go
  and mark focus in tui_status.go and tui_view.go.
- [x] Run go test ./internal/cli -run TestTUI and check the new tests pass.

## 2. Unsaved forms

- [x] Fail tests in tui_navigation_test.go for typed, chosen, reverted and
  prefilled fields, a covered form, mouse selection, cancel and confirm.
- [x] Capture opening values in tui_forms.go separately from command defaults.
  Join session selection paths in tui.go and tui_navigation.go. Preserve
  the page stack while deciding and keep the safe choice first.
- [x] Check Esc, Cancel, quit and one-time credential handling. Update F1 and
  docs/docs/binaries/operator-cli.mdx. Run go test -race ./internal/cli/...
  and an isolated terminal smoke test. Inspect the diff and commit.

## 3. Integration and release

- [ ] Include the Codex history fix, run make check, push the branch, open
  a PR and rebase merge after all checks pass.
- [ ] From merged main use bash scripts/set-version.sh for the next minor,
  update docs/docs/releases.mdx, run make full-check and the standalone
  consumer check, then verify both version flags and merge the green release PR.
- [ ] Tag merged main. Check the five assets, checksums and stable Latest.
  Check operations, update the managed installation on this server and
  verify the daemon, CLI and installed payload.
