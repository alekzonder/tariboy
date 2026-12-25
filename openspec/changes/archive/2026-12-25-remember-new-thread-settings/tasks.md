# Tasks

## 1. Web UI preferences

- [x] 1.1 Add failing cases in `next/ui/features/threads/session.test.tsx` and the registered creation form tests for switching harnesses, custom input, clearing, cancellation, failed creation and directory changes. Reproduce the reset with `make -C next ui-test`.
- [x] 1.2 Cover durable server preferences in `next/ui/runtime/workspaces.test.tsx` with failing tests for profile isolation, reload, logout, address changes, corrupt storage and edits during a delayed restore. Implement the dedicated preference key and validated map using the existing profile storage path. Verify these tests pass and message drafts remain independent.
- [x] 1.3 Bind `Launch` and `CreateThread` to the same creation preferences. Save accepted choices immediately and restore by harness. Verify the cases from 1.1 pass, existing thread edits leave preferences untouched and submitting unchanged restored fields sends the displayed values.
- [x] 1.4 Test and implement capability checks for missing harnesses, changed permission lists and delayed inspection. Verify supported `full-access` is visible and unsupported saved policies block both empty creation and creation with a message until explicitly replaced.
- [x] 1.5 Add a browser reload test using a persistent profile in the isolated UI Host suite. Update `next/ui/README.md` with scope, cleanup and permission reuse. Verify the documented cancel, reload and switch-project flow with `make -C next ui-e2e`.

## 2. Terminal preferences

- [x] 2.1 Under `next/internal/cli/`, first add failing tests with temporary HOME, configuration, base and runtime directories and a private RPC fixture. Implement private atomic storage keyed by resolved context, target and verified identity. Verify restart, account changes, unavailable identity, read/write failures and file permissions with isolated Go tests.
- [x] 2.2 Add failing TUI tests and wire New thread form initialization and accepted edits in `tui_forms.go` and `tui_choices.go`. Verify F3, /new and menu entry, picker and keyboard choices, explicit clears, cancelled edits, discard, rejected creation and switching between two harnesses across restarts.
- [x] 2.3 Test and implement safe restoration using current execution mode, harness availability and permission support. Verify restored `full-access` is visible, unsupported policies require a new selection, late replies cannot overwrite edits and untouched restored fields reach the create arguments.
- [x] 2.4 Extend bound-thread and form regression tests to verify supplied blanks take precedence, restoration alone leaves the form clean and other operations leave preferences unchanged. Document the behavior and permission implications in `next/docs/docs/binaries/operator-cli.mdx`. Run `go test ./internal/cli/...` from an isolated `next/` environment and check the documented flow in a private terminal.

## 3. Cross-client verification

- [x] 3.1 With a temporary home, private daemon and isolated browser profile, choose different settings for the same account in both clients. Close both forms without creating threads, restart both clients and verify each restores its own four fields without sending a prompt.
- [x] 3.2 Run `make -C next check` with isolated test paths and `git diff --check`. Inspect the diff to confirm there are no daemon, RPC contract, generated client or legacy distribution changes.
