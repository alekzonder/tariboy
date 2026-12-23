# Core reliability and regression tests implementation plan

> This checklist records the implementation and verification in the isolated fix/next-core-review worktree.

**Goal** — Resolve the six reproduced failures and close the test gaps from the file-by-file review of next/core at 2edfa5cb.

**Architecture** — Keep the public APIs. Use the existing SQLite transaction for related state and events, per-agent exclusion for history, and the existing module name reservation for disk recovery. Test through the real store, socket, harness fixtures and a loopback registry.

**Tech stack** — Go, SQLite, Unix sockets, tmux, OCI.

**Spec** — The contracts in docs/docs/architecture/{state-model,iteration-loop,messaging,modules,shim}.mdx and docs/docs/images/index.mdx.

## Global constraints

Work in next only. Isolate HOME, TARIBOY_BASE_DIR and TARIBOY_RUNTIME_DIR. Keep GOWORK=off working. Reproduce each failure before its fix. Commands below run from next/core unless specified.

## Review focus

- An interrupted purge followed by ordinary uninstall must preserve data.
- A failed cancellation must leave the agent and subscriber cursor consistent.
- A blocked history read must allow another agent to stop.
- A split handshake must preserve the first payload byte even when it is a newline.
- A stale thread snapshot must never replace a new run.

## 1. Module lifecycle and delivery

- [x] In internal/module/host_test.go simulate a staged purge and a copied package without a DB row. Run go test ./internal/module and observe lost data and file exists.
- [x] In host.go and package.go recover under the name reservation. Recheck registration and protect retained data, redirections and approval identity. Re-run the package.
- [x] Test reserved names, duplicate operations, 64 KiB log tail, redaction, subscription restart, reset and cancellation in internal/{module,service}. Exercise module addresses, purge, deduplication and reconnect in the core mail and module tests.

## 2. Agent lifecycle and scheduler

- [x] Reject an iteration update with a trigger, lose a persistent session, and block one history reader. Verify partial stop, missing event and delayed cancellation with focused go tests.
- [x] In agent.go, iteration.go, iteration_session.go and loop.go commit cancellation, state and events together, notify after commit and exclude conflicting work per agent. Preserve completed results. Re-run those tests.
- [x] Add loop_test.go for interval boundaries, pending mail, recovery, independent failures and failed delivery budget across reopen. Test ListPage with a real cursor, removal while busy and partial recovery.

## 3. Shim and process execution

- [x] Split the JSON and LF in both directions in shim/protocol_test.go. Run go test ./shim -run Attach and reproduce an extra byte.
- [x] In shim/protocol.go consume the delimiter exactly once and keep buffered payload. Re-run Attach and verify resize dimensions at the receiver.
- [x] Cover binding failure, frame and log bounds, ownership, deadlines, report, exit, command parsing, tools and UTC in shim. Test child groups, results, unknown versions and PATH limits in internal/execution.

## 4. Public contracts and persistence

- [x] Test activity cursor and revision, config validation, prompt patch, harness environment, effort, defaults, cache bypass and image transfers via the public API.
- [x] Test module thread commands, stale reads and snapshots, tool order, calls and token recovery. Replace fragile timer assumptions with observable barriers.
- [x] Exercise store boundaries in internal/{agent,events,iteration,logindex,storage,thread}. Verify cancellation rollback, replay, immutable completion, missing timestamps, page limits and filtering.
- [x] Exercise two distinct session IDs and Codex turn IDs in internal/testdata/{opencode,codex} and TestSessionBindingsByAgent. Assert that each agent reads its own history.
- [x] Drop inherited TARIBOY_PROXY_URL in options.go. Keep the per-run proxy lease out of the child environment. Exercise both cases in TestPrepareEnvironment.
- [x] Preserve an explicit empty harness_options object in ThreadPatch. Exercise a Codex to OpenCode change via the module registry. Regenerate the remote catalog and check for drift.
- [x] Isolate coverage output from child logs. Run go test -count=1 -tags tmux -cover ./..., go test -race -tags tmux ./..., independent module checks, Darwin cross-build and make check from next. Recheck the review mutations and inspect the diff.

## Verification results

On Linux amd64, 171 top-level tests passed individually with the tmux tag.
Merged statement coverage including child processes reached 86.9% (3,273 of
3,766). In loop.go it reached 94.4%, including every statement in poll,
recover and tick. Focused go test overlays caught all 46 original mutations
and the additional failed-delivery mutation. The original suite caught 23
of the 46. These are selected changes, not a general mutation score.

The Darwin arm64 test programs cross-compiled. Native macOS process handling
and live AI providers were outside this Linux run.
