# PR 7.4.4 Implementation Plan for Host Control of Audit, Directories and Deadlines

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Keep the serial audit log, approved filesystem roots and operator deadlines under host control as Tasks becomes a separate application.

**Architecture:** Expose one authenticated redelivery audit attempt through the module API. Keep authority over the output event in core. Bind absolute user-selected data paths at embedded startup and retain the current exceptional deadline map exclusively in host code.

**Tech Stack:** Go, modkit, moduleapi, existing audit registry, gateway, modules and OpenAPI.

**Spec:** [design](../specs/2026-12-13-tasks-module-pr744-host-policy-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-host-policy` from `6d8b7b87`. Follow AGENTS.md. Use a failing behavioral test before changing production code. Inspect staged hunks and run `git diff --cached --check` before committing without trailers. Source `. "$HOME/.cargo/env"` before Cargo. Use isolated temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR`, `TARIBOY_HTTP_ADDR=127.0.0.1:0`, isolated Unix sockets, synthetic values and bounded cleanup. Never run or probe a live daemon.
- Keep 0/1/0. Only the module OpenAPI snapshot may grow. Preserve version, database schema, script protocol, CLI, prompts, letters, application events and public API. No new RPC inside a write transaction. No generic event writer, module-specified host paths or timeouts. Do not start a separate executable in this PR.
- Run each focus and affected package tests via `go test -p 2 -count=1`. Run focused race tests with `-race -p 1`. Controller runs aggregate checks.

---

### Task 1: Restrict the audit route to approved redeliveries

**Files:** `internal/modproto` protocol, `internal/core/modulehost/{manifest_v2,permissions,embedded}.go`, `internal/moduleapi` endpoint and tests, its generated module snapshot, the module token identity and tests, and `internal/daemon/modules.go` and tests.

- [ ] RED — prove that valid submissions append a single existing audit record between core writes to the same agent. Assert sequence, agent, type, source, iteration ID, exact keys and no extra SSE. Cover a non-bundled identity and a wrong module with the same right, a bundled disk-backed identity of the same name and right, token revoked before or during a request, daemon stop and a missing agent. Cover malformed, missing, duplicate, oversized and invalid fields including invalid statuses and numeric overflows. Accept nonempty subject and iteration ID up to 256 bytes each without rewriting or imposing a generated-key grammar. Exercise T-1, punctuation, embedded whitespace, escaped characters, imported Unicode keys and cooldowns over 600 seconds. Preserve the existing request cap.
- [ ] Register `audit.redelivery` for approved embedded Tasks only. Check manifest policy before the blanket bundled allowance. At request time require the active v2 identity, permission, approved name, bundled flag and host-issued provenance from embedded token minting. A disk-backed life can set the same bundled flag. Keep the route and protocol reusable. Use the existing guarded endpoint patterns for deadlines, decoding, lifetime and agent validation. Keep the approved mapping between identity, event and field names in host policy. The handler never accepts a path, arbitrary event or free-form metadata. Use `c.audit.For(name).Record` and acknowledge only the attempt with HTTP 200 and a typed `{"attempted":true}` result. Do not infer success from the returned sequence. Test an unwritable log. Regenerate the module snapshot only.
- [ ] GREEN — verify module permission, module API, audit and daemon packages and focused race suites. Commit `Limit redelivery audit attempts to host-approved module identities`.

### Task 2: Replace the direct Goal audit callback

**Files:** `internal/modkit` SDK and tests, `internal/modules/tasks/{module,runtime,goal_reconciler,goal_redelivery}.go` and tests, `internal/daemon/phases.go`, fixtures and manifest tests.

- [ ] RED — verify the sole writer is free at the audit call and the last delivery time already committed. Exercise normal and dead-letter delivery, failure to mark, previously closed mail, a newer failing iteration, halted re-delivery, cancellation, an unavailable endpoint and a lost acknowledgement. Prove a failed audit cannot retain an event cursor, create another letter, cause another attempt or expose credentials.
- [ ] Add a two-second authenticated SDK call honoring earlier cancellation. Require the complete attempted=true result. Refuse redirects, bound reads and discard remote diagnostics. Bind once during activation and remove the direct Recorder dependency. Keep fail-open, no-retry behavior, the existing eligibility and order and the latest failed iteration. Check cancellation while waiting for an audit, especially under the reconciler and event reader locks. Update the exact manifest permissions.
- [ ] GREEN — verify modkit, Tasks, moduleapi and daemon suites plus focused race tests. Commit `Report Goal redelivery after commit through the module SDK`.

### Task 3: Bind data roots at startup

**Files:** `internal/daemon/{phases,phases_test}.go`, `internal/modules/tasks/{runtime,runtime_test}.go`, affected fixtures and tests only.

- [ ] RED — use relative host input, operator-selected symlink prefixes, invalid config, poisoned ambient variables, distinct workdir and a separate image root. Assert rejection of missing and relative module configuration before any migration or other write. Test preexisting task and source runs across cwd changes, log access, recovery, purge, adoption, publication and import/export staging paths. Preserve existing refusal of symlinks below trusted roots. Reconcile files before local-only tag resolution and authenticated tag following.
- [ ] Resolve the two nonempty selected paths on the host. Require absolute paths in RuntimeConfig before first use. Supply the workflow store path from that configuration when opening the module. Keep spellings across symlink prefixes, public paths and ownership. Keep local validate/build source path interpretation unchanged. Track relative source paths for process cutover. Do not introduce launch settings or wire fields.
- [ ] GREEN — verify Tasks and daemon suites, workflow image and recovery tests. Commit `Supply explicit Tasks data and image roots from the host`.

### Task 4: Own the seven approved exceptions in host code

**Files:** `internal/core/modulehost` host policy, `internal/daemon/tasks_module.go`, `internal/modules/tasks/module.go`, test fixtures for gateway, daemon, Tasks, metrics, commands and API, product documentation and the roadmap.

- [ ] RED — pin the exact seven methods, patterns and limits at activation. Include normal requests, missing or false wait, wait spoofing, lack of operations permission, a second activation, a disk-supplied policy, and `--modules=off`. Assert the standard 30-second fallback over the full command reply and raw headers only, stream exclusion and current caller deadline propagation. Preserve binding of the string `"true"` for a declared schema-free boolean wait.
- [ ] Move the existing fresh map to host policy and apply it at embedded activation. Keep it out of serialized manifests, the SDK and the gateway's generic dispatch logic. Preserve method-specific conditions and independent map copies. Move the manifest parity test to the host side against the five real commands and two raw routes. Update all test consumers. No new shipping process yet.
- [ ] Document audit attempt semantics and failure window, root selection, deadline authority, permissions, actual limitations and order of future cutover. Verify gateway, module, daemon, module and contract suites and focused race tests. Commit `Keep Tasks operator deadline exceptions in host policy`.

## Integration and landing

- [ ] Run `git diff --check 6d8b7b87` and review all changes. Verify 0/1/0, exact new module snapshot delta, stable operator contract, UI types, prompts, other module privileges, CLI and version. Check actual profiles, directories, deadline behavior and lapse of audit under shutdown with isolated real binaries. Run `make check`, `make build`, both version forms and Workflow and Compose E2E. Apply AGENTS.md full verification if the diff reaches E2E scripts, packaging or Desktop behavior.
- [ ] Complete whole-branch review, address findings, push and open the PR. Verify both jobs on the reviewed SHA before rebase merge, fast-forward and push main, compare tips. No release.
