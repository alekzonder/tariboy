# Prepare workflow environments over the module API for PR 7.4.3 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the two direct environment callbacks in embedded Tasks with an authenticated, bounded call to core. Preserve scripts, cancellation, queue precedence and redaction, including after adoption.

**Architecture:** Keep the existing manager, profile behavior, identity and private API listener. Isolate the exported variables from shell output, add one privileged right, endpoint and SDK method, then switch the existing callbacks. Separate a failed setup from a transient loss of core before making a claim.

**Tech Stack:** Go, Unix processes, moduleapi, modkit, OpenAPI and the current Tasks supervisor.

**Spec:** [design](../specs/2026-12-12-tasks-module-pr743-runtime-environment-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-runtime-environment` from `5e1d0b9d`. Follow AGENTS.md. Use a failing behavioral test before changing production code. Inspect staged hunks and run `git diff --cached --check` before committing without trailers. Source `. "$HOME/.cargo/env"` before Cargo. Use isolated temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR`, `TARIBOY_HTTP_ADDR=127.0.0.1:0`, isolated Unix sockets, synthetic values and bounded cleanup. Never run or probe a live daemon.
- No raw environment, token, secrets or shell output in diagnostics, request metadata, argv or manifests. Never expose an arbitrary shell, command, file path, profile or working-directory selector. Never query core under a database transaction or single writer lease. Adopt running work without obtaining a new environment or launching another process. Keep the existing authority and behavior of `agents.runtime`, harness launch, Scripts, other modules, CLI, prompts, versions, schema and public API.
- Preserve 0/1/0. Only the module OpenAPI snapshot may grow. Run each focus and affected package tests via `go test -p 2 -count=1`. Run focused race tests with `-race -p 1`. Controller runs aggregate checks.

---

### Task 1: Isolate and bound the output of the workflow shell

**Files:** `internal/loop/runtime_env.go`, tests including `manager_test.go`, the existing agent store reads and tests if required.

- [ ] RED — reproduce the profile writing a line on stdout, failing after writing a synthetic marker to stderr, or exporting a reserved credential. Exercise global only and agent mode. Test duplicate overrides, empty and opaque values, values containing equals signs and newlines, an oversized export, a sleeping descendant, authorization removal before lookup and cancellation. Cover relative base and working directories. Resolve the workflow provider's cwd, profile paths and agent bin against the daemon working directory before starting the process. Preserve the normal harness and Scripts paths. Exercise early `exit 0` before the dump, extra stdout from `BASH_ENV` and exported `n`. A dump must be demonstrably complete. Keep sourcing in the ordinary errexit context. Check cancellation and bounded cleanup of inherited pipes, including any descriptors outside os/exec's control.
- [ ] Execute the existing global and agent prelude with its ordinary output separated from the final environment dump. Preserve the shell timeout, deadline inheritance, group kill, wait delay and normal harness launch. Do not retain an unbounded output stream. Return a sanitized setup failure and no partial list on overflow or invalid framing. Keep cancellation distinct and distinguish a missing agent from a transient store error. Read agent and secrets together through a short cancellable read-pool transaction. Test a racing replacement, a held writer and cancellation. Close the transaction before sourcing. Avoid starting a shell after cancellation. Discard daemon access variables before and after the profile. Retain the separate final filter in Tasks.
- [ ] GREEN — verify the same failures, profile output isolation, harness parity and all ordinary affected packages. Commit `Isolate workflow profile output from exported variables`.

### Task 2: Authorize one prepared environment in the core API

**Files:** `internal/modproto` protocol and constants, `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/moduleapi` endpoint and tests, its generated snapshot, and `internal/daemon/{modules,phases}.go`.

- [ ] RED — cover protocol, permission, on-disk manifest abuse, an external token with the permission, revoked identity, unknown identity, invalid selector and malformed input. Test incomplete, missing, duplicate, null, oversized and unknown fields. Prove the provider remains untouched. Hold the request body and revoke before completing it. Then revoke or stop during sourcing. Test early rejection and response deadlines.
- [ ] Require bundled registration and active bundled identity with `runtime.environment`. Register `POST runtime/environment` on the shared module handler. Verify both operations stop and daemon cancellation even if projection reads still work over the private listener. Use strict decoding, pre-auth IO bounds and scope validation. Limit provider work and release core resources before sourcing. Recheck request cancellation, revocation and daemon stop before dispatch and immediately before sending a result. Return only confirmed missing-agent and sanitized setup errors as permanent under their specified codes.
- [ ] Return a single canonical base64 string carrying a NUL-delimited working directory and environment as specified in the design. Cap the binary data at 8 MiB including the directory and cap the response at 12 MiB. Reject embedded NUL in any original directory or variable before joining, even without profiles. Bound variables to 65,536 on both sides before allocating a slice. Keep nonempty opaque names up to the first equals sign. Test exact and excessive limits, non-UTF8 round trips, filtering and absence of sensitive material from diagnostics. Generate the module snapshot from types. Confirm operator snapshot, UI types and unrelated module schema unchanged.
- [ ] GREEN — run module permission, module API, daemon and contract tests, including Unix requests. Commit `Serve a bounded prepared environment to authorized bundled modules`.

### Task 3: Decode prepared environments without losing bytes or cancellation

**Files:** `internal/modkit/client.go` and a small dedicated SDK method and Unix tests alongside `workflow_source.go`.

- [ ] RED — use a fake Unix handler for redirects, transport errors, missing and malformed replies, arrays in place of a string, incorrect base64, extra body data, oversize limits, a missing final separator, invalid names, reserved credentials, a relative agent directory and a nonempty global one. Confirm a short caller deadline and cancellation win. Exercise real global and agent replies including opaque bytes.
- [ ] Use the existing authenticated transport with redirects explicitly disabled for this call and preserve cancellation. Check the projection decoder for reusable envelope handling while keeping its existing behavior and preserving the tighter reply limits and failure classification here. Limit the call to 40 seconds or the earlier caller deadline. Bound error reads at 64 KiB and successful responses at 12 MiB, checking the byte after each cap. Validate the framing and number of fields before constructing the final list. A missing, truncated or unrecognized response is a transient error. Reject duplicate and case-folded fields, mixed success/error and trailing data. Keep even a valid remote failure message out of diagnostics. Use fixed local text after validating the status and code. Only complete typed `422 launch_failed` and, for an agent, `404 agent_not_found` are confirmed setup failures.
- [ ] GREEN — verify the SDK, endpoint and their Unix tests under race. Commit `Decode prepared execution environments in the module SDK`.

### Task 4: Defer claims when preparation is unavailable

**Files:** `internal/modules/tasks/workflow_{supervisor,supervisor_source,observe}.go` and tests, `tasks/workflow_{runs,sources}.go` and tests under the same module as needed.

- [ ] RED — a transport failure or cancellation during an environment lookup must leave checks and watches pending and sources due. Exercise a stale job after unbind, change of digest or replacement of a pending request, and the same job after a successful retry. Exercise a suspended preparation while unrelated jobs and existing recorders finish. Ensure active work is still observed and cancellation and shutdown remain prompt.
- [ ] Checks and watches already prepare before claiming. Move only source lookup before insertion. Run the cancellable remote read off the observer loop, include it in the wait group and concurrency accounting. Claim only on the observer loop. Start watch spacing at a successful claim. Keep the pending and cancellation guard on script claims. Recheck the bound digest, script and due time inside the source insert transaction. Derive ID-dependent paths afterwards. Retain the source name check at completion and pass the same queue-secret snapshot to the launch and redaction code. Avoid duplicate lookups and persist actual setup failures under the current failure and redaction rules. Keep the bounded shared work budget, reserved check slot, per-workflow spacing, task and source exclusion and launch fence. On temporary unavailability retry on the existing schedule without blocking unrelated work, spinning or rereading environment for adopted runs. Repeated wakes must not bypass the per-job retry interval. Cover fairness after a transient failure even with one slot.
- [ ] Replace the synchronous assumptions in `workflow_observe_test.go` with barriers. Check there is no source row during a blocked remote call and retain independent post-claim coverage of the launch fence during handoff. Update `fakeSources.StartSourceRun` to reject stale jobs. Select the next due job after the source interval when retrying after interruption.
- [ ] GREEN — supervisor, recorder and service tests, including precise failure classification, ordinary shutdown, upgrade, slow profile, restored results, removed holder and no stale publication. Commit `Leave workflow jobs unclaimed while core preparation is unavailable`.

### Task 5: Use the authenticated client for profiles and environment names

**Files:** `internal/modules/tasks/{runtime,runtime_workers,module}.go`, `tasks/workflow_images.go` and tests, `internal/daemon/{phases,tasks_module}.go` and tests, `internal/moduleapi/moduleapitest` fixtures, the owning operator and architecture documentation and roadmap.

- [ ] RED — verify absent rights and an intentionally different profile on a real authenticated client. Check startup tag following, publication, administrative calls, source creation after tag change, deadlines, cancellation, rollback and visibility after a restart. Demonstrate agent and global scripts use the intended directories and values without receiving any daemon credentials.
- [ ] Bind the new SDK calls before all uses. Move startup tag following to the authenticated window while keeping file recovery and local resolution before activation. Keep the PR 7.3 cancellation and PR 7.4.1 rollback tests. Carry the caller context across publication and import outside the registry lock. Verify cancellation reaches the Unix handler without expecting the exact Go deadline to cross the socket. Keep the ten-second completion context. Preserve the request context through names-only lookups, avoid the single writer during every remote call, keep startup cancellation and manager shutdown order. Remove direct host callbacks. Update exact permission tests and document the new authority, limits, errors and deployment order.
- [ ] GREEN — run affected packages and focused race suites, including the first binding update and graceful shutdown. Commit `Prepare Tasks workflow launches through the authenticated module API`.

## Integration and landing

- [ ] Run `git diff --check 5e1d0b9d` and inspect all changes. Verify 0/1/0, exact new module snapshot delta, stable operator contract, UI types, prompts, other module privileges, CLI and version. Check profiles, environment transfer and failure behavior with isolated real binaries, including 7.3 handoff. Run `make check`, `make build`, both version forms and Workflow and Compose E2E. Apply AGENTS.md full verification if the diff reaches E2E scripts, packaging or Desktop behavior.
- [ ] Complete whole-branch review, address findings, push and open the PR. Verify both jobs on the reviewed SHA before rebase merge, fast-forward and push main, compare tips. No release.
