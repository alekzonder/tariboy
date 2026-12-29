# modules tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trace calls, events and callbacks for private module providers

**Architecture:** Make private transport instrumentation opt-in at launch. Export batches over the authenticated peer, rechecking launch identity. Put host spans around service invocation and module lifecycle. Verify a real provider with moduleproto and a traced host.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- The same per-call W3C IDs link the host, provider invocation and callback.
- Disabled hosts and providers produce no telemetry.
- Reject submissions from stopped providers and enforce per-launch limits.
- Do not include arbitrary method names, tokens, params, names or error text.
- Verify independent module builds and real provider transport using isolated state.

### Task 1: Trace calls, events and callbacks for private module providers

**Files:** core/{options,modules,services}.go, core/internal/module, libs/moduleproto, internal/daemon and dependency pins, docs/docs/architecture/modules.mdx.

**Interfaces:** core.Options.ProcessPolicy observe.Policy, Collect func([]byte,string) error. Host injects TARIBOY_MODULE_TELEMETRY as JSON policy. moduleproto.ServeWithClient sends core.telemetry on private RPC with params {records: [...]} only. Observer clears or extracts traceparent and never traces ingestion.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./core/... ./libs/moduleproto/... ./internal/daemon/...` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./core/... ./libs/moduleproto/... ./internal/daemon/...` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
