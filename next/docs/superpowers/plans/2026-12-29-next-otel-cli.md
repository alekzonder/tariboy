# cli tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trace operator commands in tariboy including the built-in TUI, raw RPCs and subscriptions.

**Architecture:** Enable the Go SDK policy on operator connections shared by workspace commands. Wrap raw command calls and subscription handshakes with the same SDK observer, leaving admin, recovery, local files and terminal payloads outside collection.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- Follow the server policy per operator and exclude root admin.
- Cover raw HTTP and WebSocket requests as well as typed workspace calls.
- Preserve JSON and terminal output and never replay writes.
- Check real linked CLI, daemon and core thread and agent records in private files.
- Include no prompt, role text, error message or bearer credential in exported diagnostics.

### Task 1: Trace operator commands in tariboy including the built-in TUI, raw RPCs and subscriptions.

**Files:** internal/cli/remote, scripts/threads-test.py, go.mod, docs/docs/support.mdx.

**Interfaces:** Use sdk.Options.Telemetry and sdk.DiscoverTelemetry for one authenticated invocation. Never add CLI flags or write diagnostic records to protocol outputs.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./internal/cli/...` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./internal/cli/...` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
