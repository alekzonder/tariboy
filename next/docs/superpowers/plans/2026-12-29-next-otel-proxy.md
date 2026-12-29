# proxy tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Measure AI proxy calls and latency to the first response without collecting model data.

**Architecture:** Bind observation to the verified lease for each HTTP request and each accepted WebSocket turn. A narrow optional callback reports the first payload and final counters to the existing host pipeline.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- Keep default-off routing and accounting unchanged.
- Report first nonempty upstream bytes once, plus total bytes on completion.
- Use a separate span per accepted WebSocket turn.
- Join using generated thread or iteration ID only.
- Test errors, cancellations and redaction of model, credentials, URLs, agent and payload.

### Task 1: Measure AI proxy calls and latency to the first response without collecting model data.

**Files:** libs/aiproxy, internal/daemon, libs/logkit/telemetry, support docs, Go pins.

**Interfaces:** aiproxy.Config.Observe func(thread, iteration string, socket bool) func(Progress) and Progress{First bool, Bytes int64, HTTPStatus int, Status string}. The host filters outcomes and never passes trace headers to upstreams.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./libs/aiproxy/... ./internal/daemon ./libs/logkit/telemetry` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./libs/aiproxy/... ./internal/daemon ./libs/logkit/telemetry` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
