# Native thread titles implementation plan

**Goal** — show session names in the Next workspace before and after unload.

**Architecture** — capture native titles at the harness boundary. Carry optional
metadata through shim status and final results. Keep the cached name separate
from the editable thread configuration in the existing metadata JSON.

**Tech stack** — Go, ACP v1, Codex app-server, Claude JSONL, SQLite and Bubble Tea.
The operator TUI design in ../specs/2026-12-21-operator-tui-design.md and
the operator's request for native titles define scope.

## Constraints

Stay inside Next. Use a private HOME and test base and runtime directories.
Do not start a harness from list refreshes. Do not copy prompts or previews,
change permission handling, or publish titles to logs and durable notifications.
Keep builds with the published harnesskit dependency working.

## Review focus

- An editable title always wins, even after a later native rename.
- Missing metadata preserves the cached title. An explicit clear removes it.
- A different session's update or a control sequence cannot change the label.
- Unload, restart and history reads preserve identity without sending a prompt.
- Title changes preserve search by ID, selection and drafts.

## 1. Harness metadata

- [x] Add failing title tests in libs/harnesskit for ACP and Codex session
  binding, idle updates, nulls, matching list entries and control characters.
- [x] Add Session.SessionTitle and capture session_info_update, Codex thread
  names and thread/name/updated. Use advertised ACP list support as a fallback.
  Recover metadata on offline history reads using the same native process
  or Claude log. Treat missing optional metadata as nonfatal.
- [x] Run go test -C libs/harnesskit ./... and inspect the diff.

## 2. Lifecycle and workspace

- [x] Add failing lifecycle tests in core/threads_test.go with private fixtures
  and CLI tests for precedence, clearing, unnamed fallback and ID search.
- [x] In core/shim/session.go include optional native title in status and final
  results. Update core/internal/thread/store.go, core/thread_runtime.go and
  core/threads.go for polling, unload and history enrichment.
- [x] Use manual title, native title, then project and short ID in
  internal/cli/tui_sessions.go. Keep the settings editor bound to manual title.
- [x] Update operator, storage and harness documentation. Run CLI and core
  tests, make check, published-dependency consumer and private tmux checks.
  Inspect git diff --check and commit the tested change in this worktree.
