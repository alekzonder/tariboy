# Next TUI navigation and thread history

**Goal** — make the workspace navigable from the keyboard and open a conversation
with its available history, including after unloading the thread.

**Scope** — Next CLI, Bubble Tea v2, existing thread watch and history RPCs.
Keep drafts and history in memory. Preserve the CLI attach and JSON watch contracts.
Use a private HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and tmux socket for tests.

## Review focus

- Switch panes during a filtered nested menu or partially edited form without losing position.
- Search must never submit a command, corrupt a path or write into a hidden field.
- Actions must be explicit, including commands without fields and destructive commands.
- A late history read must not overwrite live input or another thread.
- An incoming batch must not pull the reader to the bottom or duplicate replayed turns.

## 1. Menus and focus

- [ ] In internal/cli/tui_navigation_test.go fail TestTUIMenuNavigation on
  Up from row 0, Down from the last row, filtered Enter and Esc with no results.
  TestTUIPaneFocus checks Tab and Shift+Tab with an open nested page and a draft.
- [ ] Update workspace.key, pageKey, click and View in tui.go and tui_view.go.
  Keep side focus independent of the page stack. Both Tab keys switch panes.
  Give the active pane a visible focus mark and preserve each pane's search.
- [ ] Share / search, arrow wrap, Home, End and mouse hit testing through
  page navigation in tui_navigation.go. Match labels case-insensitively.
  Apply the same rules to F2, Ctrl+K, nested menus and F7 choices.
- [ ] Run go test ./internal/cli -run TestTUI and commit after the tests pass.

## 2. Forms

- [ ] Fail TestTUIFormNavigation on arrow movement, field search, editor
  cancellation, literal slashes, the last Save or Cancel rows and Super+S.
- [ ] In tui_forms.go and tui_choices.go separate selection from text editing.
  Enter opens choices or edits. Typing starts editing, Ctrl+J adds a newline,
  Enter accepts a field, Esc reverts it. Keep custom values and pasted paths.
  Save the current draft when switching fields or submitting.
- [ ] Render explicit Save changes, Create, Send, Delete or Run and Cancel
  rows. Reuse submit and its validations for Enter, click, Ctrl+S and Cmd+S
  when sent by the terminal. Guard pending one-time credentials.
- [ ] Run go test ./internal/cli -run TestTUI and commit the passing changes.

## 3. History and reading position

- [ ] Fail TestTUIHistory and TestTUIScroll on unloaded and active history,
  repeated events, stale epochs, new threads and return to a scrolled thread.
- [ ] In thread.go and tui_sessions.go subscribe before reading history.
  Pin active reads to the current run. Reconcile the initial watch snapshot,
  live tail and native history in tui_history.go. Keep live output on error.
  Expose loading, empty, unsupported and retry states. Retain F2 history.
- [ ] In tui_view.go and tui.go add Ctrl+Home/End, Shift+Up/Down, wheel and
  page scrolling. Show reading position and new-message indicators. Restore
  per-thread offsets and follow the tail only when already at the bottom.
- [ ] Run go test -race ./internal/cli/... and verify no races or failed tests.

## 4. Tool details added during implementation

- [ ] In libs/harnesskit test Codex, Claude and ACP events for useful command
  summaries, paths, tool names and exit status. Exclude credentials, arbitrary
  arguments, environment values and raw output.
- [ ] Merge summaries from start and completion in tui_events.go and render
  concrete actions above IDs in tui_view.go, including in history.
- [ ] Verify go test -C libs/harnesskit ./... and go test ./internal/cli.

## 5. Integration and release

- [ ] Update F1 and docs/docs/binaries/operator-cli.mdx. Exercise a private
  ACP double and tmux, including panel switches, history after unload and resize.
  Run make check. Inspect git diff --check and the complete feature diff.
- [ ] Push the feature PR, wait for all checks and rebase merge it into main.
- [ ] From merged main use bash scripts/set-version.sh for the next minor
  release. Update docs/docs/releases.mdx. Run make full-check and
  bash scripts/core-consumer-test.sh --published-deps. Verify both CLI version flags.
- [ ] Merge the green release PR by rebase. Tag the verified main commit,
  verify five assets, checksums and stable Latest. Check active operations
  before the managed server update. Verify CLI, daemon and installed binaries.
