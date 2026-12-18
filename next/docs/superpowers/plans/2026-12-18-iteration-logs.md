# Iteration diagnostics Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Explain failed Codex iterations and show a time-ordered journal by default.

**Architecture:** Pass safe failure details through the final snapshot and durable iteration result. Merge timestamped core and shim lines with indexed process output at read time.

**Tech Stack:** Go 1.26, SQLite JSON records, tmux, JSON-RPC.

**Spec:** docs/superpowers/specs/2026-12-18-codex-iteration-errors-design.md

## Global Constraints

- Work inside next only. Isolate HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and listeners.
- No raw protocol frames, prompts, secrets or URLs in diagnostics. One line, at most 1024 UTF-8 bytes.
- Keep explicit streams intact. Limit combined output to 512 KiB and respect the RPC budget.

## Review Focus

- Stale or retried Codex errors must disappear after success.
- A malicious message must never reach durable diagnostics.
- Restart must retain errors without exposing them in lists.
- Missing timestamps must never imply invented chronology.
- Long and partial lines must not stop log collection.

---

### Task 1: Codex failure details

Files under libs/harnesskit (codex.go, session.go), core (shim/iteration_session.go,
shim/protocol.go, internal/iteration/store.go, iteration_session.go, iteration_session_test.go)
and docs/docs/architecture/iteration-loop.mdx.

- [ ] Add TestCodexIterationFailure with an App Server fixture and adapter tests.
  Assert `it.ErrorCode == "model_not_found" && it.Delivery == "accepted"`,
  the exact spec message in get and both logs after reopening, no details in
  List/ListPage or daemon events. Exercise missing, unsafe, unrelated, retried and cancelled errors.
- [ ] Run `go test ./libs/harnesskit ./core -run Codex` and confirm failure.
- [ ] Add ErrorCode and ErrorMessage strings on Snapshot, shim.IterationResult and
  iteration.Iteration (optional error_code, error_message). In codexUpdate match
  turn.error.codexErrorInfo=modelNotFound or final error notification for the same
  turn. Restrict text to the verified template with a safe matching configured model.
  Keep outcome and delivery intact. Use final status in waitIterationTurn, persist
  through sessionResult and omit details from list results. Verify CLI rendering.
- [ ] Document scope and run `go test ./libs/harnesskit ./core/... ./internal/api` to green.
- [ ] Commit the failure diagnostics and focused tests.

### Task 2: Default chronological log view

Files under core/shim (main.go, shim.go), libs/harnesskit/terminal.go, core/iteration.go,
core/iteration_logs.go, core/iteration_logs_test.go, internal/api/{commands,core}.go,
internal/cli/remote and docs/docs/{reference/commands.md,architecture/iteration-loop.mdx}.

- [ ] Add TestCombinedIterationLogs for empty stream in session, exec and tmux.
  Assert `strings.Index(log, "[stdout] one") < strings.Index(log, "[stderr] two")`
  with both present. Cover ties, legacy and missing files, long/partial lines, raw
  stream identity, tail cap, RPC and CLI omission. Include the Task 1 failure in default logs.
- [ ] Run `go test ./core ./internal/api -run 'Combined|CodexIterationFailure'` and see failure.
- [ ] Use io.Writer for exec and a shim pipe-pane consumer for tmux. Keep raw
  bytes and index receive time by offset per write in private sidecars. Bound
  index reads to the tail. Preserve process cleanup and exit status.
- [ ] In Iterations.Logs(ctx, id, stream) branch on empty stream. Merge by UTC
  receive time, stable within streams, ties core/shim/stdout/stderr. Label untimed
  blocks «время неизвестно». Skip missing files only. Remove CLI and RPC stdout
  defaults, retain explicit choices, update help and document script compatibility.
- [ ] Run `go generate ./internal/cli/remote` and `make check`. Verify green tests,
  generated changes and diff. Commit the combined journal.
