# private tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Collect private Go process spans and logs in bounded batches

**Architecture:** Use a separate rpckit/observe subpackage for child processes and the Go client. The daemon owns storage, validates channel-specific records and applies the current policy. Keep autonomous modules independent of daemon and logkit.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- Disabled mode allocates no provider and produces no trace headers.
- Client records use valid OpenTelemetry IDs and correlate logs with their operation.
- Concurrent drain is bounded at 64 records and 64 KiB with no file or network output.
- A receiver rejects service substitution and unapproved operations.
- Independent logs respect levels and do not contain raw errors.

### Task 1: Collect private Go process spans and logs in bounded batches

**Files:** libs/rpckit/observe, libs/rpckit/go.mod, libs/logkit/telemetry/ingest.go, internal/daemon/transport and their tests.

**Interfaces:** observe.New(service, Policy), (*Buffer).Begin(ctx,name) and Drain(). Parent and Extract use Trace Context. Pipeline.Ingest admits private channels only under matching service and action catalogs.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./libs/rpckit/... ./libs/logkit/... ./internal/daemon/transport` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./libs/rpckit/... ./libs/logkit/... ./internal/daemon/transport` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
