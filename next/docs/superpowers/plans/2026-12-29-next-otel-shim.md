# shim tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trace shim control and harness turns back to their host launches.

**Architecture:** Carry the launch policy over stdin and W3C IDs on individual commands. Drain bounded records on a private command from a separate worker during active thread observation.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- Per-command parents are independent, with no context when disabled.
- Session and process drains verify identity and do not touch idle or poll telemetry.
- Name-only records exclude prompt, native IDs and terminal data.
- Measure startup, acknowledgment and asynchronous harness events separately.
- The host never waits for a drain on the scheduler or RPC path.

### Task 1: Trace shim control and harness turns back to their host launches.

**Files:** core/shim, core/internal/execution, core loop, libs/rpckit/observe, libs/logkit/telemetry, dependency pins and support docs.

**Interfaces:** SessionConfig.Telemetry, SessionTarget.Drain(ctx), Client.Drain(), and the existing ProcessPolicy and Collect runtime options.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./core/shim ./core/internal/execution ./core ./libs/rpckit/observe ./libs/logkit/telemetry` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./core/shim ./core/internal/execution ./core ./libs/rpckit/observe ./libs/logkit/telemetry` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
