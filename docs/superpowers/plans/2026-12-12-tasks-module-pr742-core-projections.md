# Give Tasks authenticated core projections for PR 7.4.2 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Keep the existing agent and group data available to Tasks before publication, during ordinary work and through the last accepted tool call. Remove the direct read from the agent and group stores.

**Architecture:** Reuse the token, permissions, protocol, API handler and SDK. Give the handler a dedicated private Unix listener that lives as long as Tasks. Keep the public listeners, workers and other module clients in their current order. Activate after readiness and callback lifetime tests pass.

**Tech Stack:** Go, net/http, Unix sockets, modkit, moduleapi and the daemon shutdown stack.

**Spec:** [design](../specs/2026-12-12-tasks-module-pr742-core-projections-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-core-projections` from `b400ac3a`. Follow AGENTS.md. Add a failing behavioral test before changing production code. Inspect all staged hunks and run `git diff --cached --check` before committing each task without trailers. Use temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` with `TARIBOY_HTTP_ADDR=127.0.0.1:0`. Never run or probe a live daemon. Use bounded barriers, no sleeps for ordering. Join servers and workers on failures too.
- Keep 0/1/0, version, database schema, rights, snapshots, workflow contract, CLI, prompts and public routes unchanged. Preserve existing Scripts and module configuration and host deadlines. Use only a module token and the standard module handler. Never include a token in diagnostics. Do not mount operator routes on the private socket. No module name special cases in shared code.
- No network calls from a write transaction or a dry-run preview. No client shared across daemon instances. An unavailable projection does not authorize an empty-registry cleanup. Shutdown must keep answering already accepted agent calls through manager close. Embedded Tasks must keep working with `--modules=off`.
- Controller owns aggregate checks. Each task runs its focus, affected package tests with `go test -p 2 -count=1` and focused race tests with `-race -p 1`. Source `. "$HOME/.cargo/env"` before Cargo.

## Review focus

1. A token revocation, absent field or transport error must never remove waiting state. Test an authenticated empty list separately.
2. Opening the core API earlier can allow premature callback work, bypass a readiness failure or leave an API handler running after the store closes. Pin the order on startup, normal shutdown and failure.
3. Changing the operator listener or disabling managed modules must not take away the internal core client. A private endpoint must respect the same permissions and close on all paths.

---

### Task 1: Refuse missing projection lists

**Files:** `internal/modkit/client.go` and `internal/modkit/client_test.go`.

- [ ] RED — use `serveUnix` with 200 and a missing result, a null result, a null entry, a missing or duplicate name and valid empty lists. Pin both `Client.Agents` and `Client.Groups`. Use `newCoreFixture` to prove the real empty stored group projection is a valid list. Check that errors, malformed replies, cancellation and permission failures propagate.
- [ ] Return an error on nil successful agent or group lists. Reject unnamed and duplicate entries before snapshot construction, including JSON null entries decoded as zero values. Keep actual empty arrays, 64-bit revision values and existing timeouts. Avoid changing unrelated envelope decoders or methods with no result.
- [ ] GREEN — `go test -p 2 -count=1 ./internal/{modkit,moduleapi,modules/scripts,modules/tasks}` and focused race tests for list and module API calls.
- [ ] Commit `Require an explicit agent or group list from the module API`.

### Task 2: Separate readiness and worker lifetime from client availability

**Files:** `internal/daemon/{phases,phases_test,lifecycle_test}.go`, `internal/modules/tasks/{runtime,runtime_workers,runtime_test,iteration_events}.go` and targeted tests.

- [ ] RED — hold the main API before its serving function runs and supply an already closed queue sync channel. Fail the main listener and prove the error returns without Ready or AI proxy service. Cover cancellation and the web listener test which intentionally fails after Ready. Retain the current timeout warning for a genuinely pending registration.
- [ ] Wait for the primary API serving function to start after bind, including its hook, or an earlier error or cancellation. Keep web and proxy startup semantics. Preserve listener shutdown, event cancellation and `StopOperations`.
- [ ] RED — bind a real core before starting workers, then invoke a drain through preparation for an agent with a pending completion. Assert that an early call cannot enter the application lock, advance the cursor or wait indefinitely for the customer follower. Cover cancellation after workers start and the normal adopt path.
- [ ] Guard the runtime callback until `StartWorkers` sets lifetime and can make adoption progress. Preserve standalone reader tests and the prior direct `Drain` behavior outside this runtime. No additional permanent worker.
- [ ] GREEN — focused and race tests for early drain, readiness, shutdown, startup failure, and both affected packages. Commit `Keep daemon readiness and event application behind their startup steps`.

### Task 3: Serve the existing module API on a private socket

**Files:** `internal/daemon/{daemon,phases,modules,tasks_module}.go`, focused listener code and tests under `internal/daemon`, `tasks_module_test.go`, `tasks_module_stop_test.go` and `lifecycle_test.go`.

- [ ] RED — on a real daemon capture `modulehost.EmbeddedEnv` in `onTasksModule` and call `modkit.NewClient(env.DaemonSocket, env.Token).Agents` there, while serving and during the manager stop step. Test all three and rejection after shutdown. The existing public Unix path fails the first and third probes. Repeat with custom operator Unix, loopback TCP at a temporary address and `--modules=off`.
- [ ] Create a fresh private directory inside the runtime directory, a short checked Unix path and an owner-only socket. No unlink of an existing address. Use `api.NewHTTPServer` with `pl.modules.api` directly. Start before Tasks binds its client. Provide that address in both client and ServeConfig. Leave all host configuration for other modules unchanged. Refuse operator calls, missing or invalid tokens, lack of rights and revoked tokens. Verify distinct instances, cleanup on failed start and a runtime directory where `/modsock/tasks.sock` just fits `paths.MaxSockPath`. Keep the entire private suffix within the same 19 bytes, including separators.
- [ ] Keep the listener serving until Tasks stops after manager shutdown. Report unexpected listener exit on startup and during service. Unwind in reverse order, revoke the token and stop the module. Bound graceful listener shutdown, close stalled connections, join handlers and remove only the owned directory before the store closes. Exercise API and module serve failure, shutdown with a held request and restart.
- [ ] GREEN — `go test -p 2 -count=1 ./internal/{api,daemon,moduleapi,core/modulehost}` plus focused race tests. Commit `Serve the core module API for the full lifetime of embedded Tasks`.

### Task 4: Load Tasks projections through the authenticated client

**Files:** `internal/modules/tasks/{runtime,runtime_test}.go`, `internal/daemon/{phases,tasks_module}.go`, `internal/modules/tasks/tasks/orphan_waits.go`, affected tests and fixtures, `docs/docs/{architecture/{index,modules,messaging,state-model},security-controls}.mdx` and the roadmap.

- [ ] RED — prove that the configured authenticated module projections control cleanup and command visibility in the embedded service. Test a nonempty registry distinct from a fixture local store. Cover missing principals, disabled agents, group membership, pending customer renames, local Goal overlay with an empty key, failed projections and a truly empty registry. Pin the original orphan cleanup order relative to any writes that could erase a pending wait. A destructive cleanup must never use a partial or unavailable registry.
- [ ] Attach the same real client as the service source once during startup before module publication and before any call requiring registry data. Use the startup context for synchronous cleanup. Preserve the client lifetime through manager close, worker cancellation and the standard RPC timeouts. Keep the early read off the single writer and do not move tag following or subscription order unnecessarily. Remove obsolete direct wiring. Do not retain a store fallback after binding.
- [ ] GREEN — `go test -p 2 -count=1 ./internal/modules/tasks/... ./internal/{daemon,moduleapi,modkit}`. Repeat startup, stop, availability, projection failure, preview, agent calls, adoption and lifetime cases under `-race`. Cover a tool call whose request body arrives after close and preserve `--modules=off`. Verify existing API, CLI and prompt goldens unchanged.
- [ ] Document ownership, socket lifecycle, scope, limitations, readiness and actual rollback. Correct the startup order in the state model, messaging and test comments. Retain the five-second stale-letter retry rule and deferred orphan close intents. Commit `Read the Tasks agent registry through authenticated core projections`.

## Integration and landing

- [ ] Run `git diff --check b400ac3a`, inspect all changes, confirm 0/1/0, unchanged API snapshots, rights and version. Run isolated `make check`. Run the SDK and lifecycle preflight cases against the final code. Exercise actual CLI calls and restart with temporary roots. Apply AGENTS.md full verification if the diff reaches E2E scripts, packaging or Desktop behavior.
- [ ] Run whole-branch review and resolve findings. Push, open a PR, verify both CI jobs on the reviewed SHA before rebase merge, fast-forward and push main, then compare tips. No release.
