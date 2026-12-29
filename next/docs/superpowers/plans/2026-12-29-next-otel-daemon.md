# daemon tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Connect tariboyd to the host pipeline and operator transports

**Architecture:** Start per daemon under exclusive base ownership. Configure static destinations in YAML. Extract W3C traceparent on each authenticated HTTP or WS call and validate finished client records on the operator listener.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- No tracing by default. Configuration is static and settings edits cannot expose or retarget credentials.
- Only start after ownership. Close providers after Core and before releasing the base. Maintain log levels and rotation.
- Test independent W3C trace context on concurrent calls and ignore malformed input.
- Enforce operator auth, disabled mode, size and rate limits. No telemetry on recovery or admin.
- Strictly validate remote service catalogs, parent IDs, dates, numeric bounds, attributes and log levels before writing or exporting.

### Task 1: Connect tariboyd to the host pipeline and operator transports

**Files:** internal/config, internal/daemon, internal/daemon/transport, libs/logkit/telemetry, libs/rpckit, go.mod, docs/docs and focused tests.

**Interfaces:** Config.TelemetryOptions() (telemetry.Options, error). transport.Settings.Telemetry *telemetry.Pipeline. GET and POST /telemetry on the existing authenticated operator channel for policy discovery and ingestion. Pipeline.Ingest(data []byte, channel string) error with strict service-specific catalogs. Allow the legacy system log reload only.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./internal/config ./internal/daemon/... ./libs/logkit/... ./libs/rpckit/...` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./internal/config ./internal/daemon/... ./libs/logkit/... ./libs/rpckit/...` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
