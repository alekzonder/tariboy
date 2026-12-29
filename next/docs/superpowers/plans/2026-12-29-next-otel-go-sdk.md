# go-sdk tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Propagate operator traces across the Go SDK and submit sanitized records to the selected daemon.

**Architecture:** An opt-in SDK option reads the daemon policy during catalog discovery. Bind diagnostics to a single account and daemon generation, use the existing observe buffer and bounded HTTP calls. Keep the low-level frame limit unchanged.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- No authorizations or redirects outside the original target and no recording for admin or when disabled.
- HTTP, WebSocket and subscription setup link to distinct client spans and logs.
- Never include RPC names from outside the action catalog, payloads, errors or credentials.
- Telemetry failure cannot trigger a retry or alter credentials, RPC result or protocol output.
- Parent metadata must never displace a valid request at the message size limit.

### Task 1: Propagate operator traces across the Go SDK and submit sanitized records to the selected daemon.

**Files:** libs/rpckit/sdk, libs/rpckit/protocol.go, focused transport tests and libs/rpckit/README.md.

**Interfaces:** Options.Telemetry enables discovery. DiscoverTelemetry(ctx, client) returns a nil-safe *Telemetry with Begin(ctx, method), usable from raw CLI transports. Reload with Refresh and Reconnect. A refused batch disables only the affected telemetry instance.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test -race ./libs/rpckit/...` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test -race ./libs/rpckit/...` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
