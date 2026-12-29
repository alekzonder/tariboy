# web tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trace web actions and their HTTP, WebSocket and subscription calls for each server profile.

**Architecture:** Keep TypeScript transport free of runtime dependencies. Discover policy after authentication, lazily load a per-connection WebTracerProvider, propagate each RPC parent and upload bounded sanitized batches through the same transport. Extend daemon settings with static controls.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- No tracing or OTel initialization without explicit policy.
- Never mix credentials or destinations between profiles, including on reconnect.
- Separate parents for concurrent calls and no diagnostic recursion.
- Only fixed component, action and outcome names reach the operator endpoint.
- Render server controls without exposing the host endpoint or credentials.

### Task 1: Trace web actions and their HTTP, WebSocket and subscription calls for each server profile.

**Files:** sdk/typescript/client and runtime tests, ui/runtime, ui/workbench/daemon, ui/package.json, workspace lock, docs, isolated browser verification.

**Interfaces:** Options.telemetry factory receives the public policy and submit function. Begin returns a per-call handle. Reset and reconnect invalidate pending batches. Use existing config keys and save/restart flow.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `npm run test -w @tariboy/client-tests` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `npm run test -w @tariboy/client-tests` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
