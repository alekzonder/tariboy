# tools tracing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Follow agent mail and module commands through the private iteration API.

**Architecture:** Use the existing Unix HTTP transport with per-iteration authentication and active grants. Discover policy before a tool call and return bounded records after it. Trace the server method and keep the original result and output unchanged.

**Tech Stack:** OpenTelemetry, W3C Trace Context, structured JSONL and OTLP.
**Spec:** [Tracing design](../specs/2026-12-29-next-tracing-design.md)

## Global Constraints

- Work in next/ on a dedicated branch from the prior merged stage.
- Default off, static configuration, no old-version support, no raw payloads or credentials.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.

## Review Focus

- Wrong credentials, ended launches, missing and revoked grants cannot submit records.
- Carry a different parent for each command only when tracing.
- Limit reads, batch rate and delivery time. Preserve original command failures.
- Never capture mail contents, arbitrary tool names, agent names or command output.
- Tool records and host operations correlate with the verified iteration.

### Task 1: Follow agent mail and module commands through the private iteration API.

**Files:** core/tools.go, core/shim/tool.go, cmd/tariboy-mail, modules/tasks/internal/cli, libs/rpckit/observe, daemon catalog and support docs.

**Interfaces:** GET /telemetry and POST /telemetry over the private socket with the existing bearer and X-Tariboy-Grant (mail, core.tool.list or the concrete granted module.tool). The body is observe.Policy on discovery or a batch of tool records on submission. Use observe.NewToolClient(socket,token) with Call and Close.

- [ ] Write focused tests for the five behaviors above against the public entry points.
- [ ] Run `go test ./core ./core/shim ./cmd/tariboy-mail ./modules/tasks/internal/cli ./libs/rpckit/observe ./internal/daemon` and confirm missing or incorrect traces.
- [ ] Implement the interfaces above and document usage and limits alongside the owning component.
- [ ] Repeat `go test ./core ./core/shim ./cmd/tariboy-mail ./modules/tasks/internal/cli ./libs/rpckit/observe ./internal/daemon` and run `make check`. Expect passing tests.
- [ ] Commit this stage separately. Open a PR and rebase merge only after all checks succeed.
