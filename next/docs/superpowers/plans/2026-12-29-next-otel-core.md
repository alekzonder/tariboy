# core tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trace thread and agent operations in embedded Core

**Architecture:** Inject a provider through Options. Scope named spans to actual work, measure contention and preserve the original outcome. Use short independent traces for later completion with stable entity IDs.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- TestRuntimeTelemetry preserves parentage, separate runtime providers and safe error classes.
- Thread creation and send produce trace children for actual waits, state reads, ensure and delivery. A busy mutation skips wait.
- History, cancel, unload, process or agent routing do not leak text or native identifiers.
- Agent creation, lifecycle, reservation, preparation, launch and completion preserve IDs, errors and cancellation.
- Restarts and disabled tracing leave control, locks and existing logs intact. Empty polls produce no spans.

### Task 1: Trace thread and agent operations in embedded Core

**Files:** core/options.go, core/core.go, core/telemetry.go, core/{threads,thread_runtime,thread_process,thread_fork,agent_thread,agent,loop,iteration,iteration_session}.go, core/*telemetry_test.go, core/README.md and affected Go module files.

**Interfaces:** Options.TracerProvider trace.TracerProvider. (*Runtime).begin(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)). Use a named error result with deferred completion. core.thread.*, core.iteration.* and core.agent.* are constant operation names. Pass trusted entity IDs only.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test -tags=tmux ./core/...` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test -tags=tmux ./core/...` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
