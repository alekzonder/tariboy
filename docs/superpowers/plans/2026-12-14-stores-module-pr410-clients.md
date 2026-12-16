# Stores PR 4.10 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and review each task.

**Goal** — Allow long-running Store calls to complete while keeping status, uploads, replies and shutdown bounded. Ensure an onboarding result arriving after explicit removal cannot reverse that decision.

**Architecture** — The host supplies deadlines for its verified provider. Reuse the gateway transport, existing supervised reservations, the typed setup services and core-owned marker. Route the new behavior only in isolated tests until the production switch.

**Tech stack** — Go, HTTP/1 on Unix sockets, gateway, modkit, modproto, storeproto and onboarding.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Долгие запросы и остановка». Base `2d0eb386`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator supplies a clean installation. No conversion or release. No changes to installed manifests, API snapshots, UI types, builtins or installer.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Keep production owner selection and the agent's current core route until the next PR. Use short deterministic test deadlines instead of real 30-second waits. No new public SDK, manifest flags, agent route rights or retries of an uncertain mutation. Reuse the current error mapping and cancellation behavior for unrelated modules.

## Review Focus

- A caller choosing a long deadline must be trusted code. Preserve ordinary service and agent timeouts. Avoid stale HTTP deadlines during execution. Bound both directions when a peer stalls. Shutdown has to finish if an agent never consumes a reply.
- Avoid holding any mutex or writer across a network request. Do not lose activity tracking while an accepted tool is still using the callback listener.
- Keep boot waits out of status. Preserve complete errors and all other onboarding data on provider loss. Do not add a delay to startup when Stores is missing or disabled.

---

### Task 1 — Preserve onboarding decisions and call the catalog through the gateway

**Files** — `internal/gateway/{service,service_test}.go`, a focused Stores file if needed.

**Interfaces** — Provide typed access to the existing catalog.read in setup mode and catalog.add, with a caller deadline. Keep the lightweight read on ordinary CallService. Channel both through the shared admission, encoding and strict response path.

- [ ] With a shortened service timeout, show a slow setup read and add completing. Confirm the worker context can still cancel each. Status, other services and module callers keep their previous deadlines or refusal.
- [ ] Cover unavailable providers, oversized requests and responses, malformed replies, typed Store errors and a lost acknowledgement with an exact one-call assertion. Do not offer a generic public timeout override.

**Files** — `internal/onboarding/onboarding.go`, relevant setup tests, `internal/daemon/module_store_callbacks.go`, `internal/commands/{onboarding,stores}.go` and callers as needed.

**Interfaces** — Preserve the core-owned onboarding marker through concurrent removal and completion. Status and the immediate retry response observe request cancellation while an accepted background job uses the daemon context.

- [ ] Hold a successful or failed setup reply, record removal of the default registration or the same source under an alias, then complete setup. The removal must remain effective over restart. Cover unrelated removal, rejected SQL writes and failed callbacks. Use a short serialized marker update and guard it against StateRemoved. After removal during an outstanding add, neither late success nor lost acknowledgement may re-register the source at the next startup. Do not retain a writer or state lock across List, Add or Build.
- [ ] Pass the operator context into the read portion of status and retry. Keep the existing default selection order, configuration, cached harness and agent behavior. Verify current installed behavior with the local catalog.

**Files** — `internal/daemon` or `internal/onboarding` setup adapter and its tests. Reuse the consumer-side Catalog interface and the typed setup methods above.

**Interfaces** — Implement List, Registrations and Add. Translate the lightweight response to registrations with only names and sources. A bounded readiness wait is allowed for initial setup only if a verified provider is expected to start. Never wait for readiness in status or start a second concurrent automatic job.

- [ ] Start an isolated Stores handler using the private workdir and a controlled activation. Cover an empty installation, duplicate sources in reverse order, registration success or failure, slow Git, cancelled status, explicit retry, deletion while setup runs, loss of confirmation and startup failure.
- [ ] Wait only by polling a side-effect-free readiness read. Report pending during an expected start and a clear failure for absent or disabled modules. Preserve other onboarding information when status cannot obtain the registrations. A missing module must not delay daemon startup. No production wiring yet.

- [ ] Run targeted onboarding, setup and status tests with race detection. Commit `Preserve explicit Store removal and use the worker deadline for setup`.

### Task 2 — Let supervised image builds outlive the upload deadline

**Files** — `internal/core/modulehost/supervised.go`, `internal/gateway/{agent,socket_backend}.go`, `internal/daemon/modules.go` as needed, and all callers and tests of the internal admission function.

**Interfaces** — Expose the lifetime of the exact admitted activation along with its socket and release. Ordinary resolution, unavailable replies, previous release accounting and active tool callbacks stay intact. The call context can be cancelled before the host waits on the active tool count.

- [ ] Exercise parent cancellation, withdrawal and replacement while one tool is active. Verify a later activation does not inherit the accepted call and admission does not increment a rejected request. Confirm previous agent deadlines and upload behavior without a Stores provider.
- [ ] Keep pinning a source separate. Preserve the active-tools exception and shutdown order. Do not take a host lock across network I/O or waiting for the user.

**Files** — `internal/gateway/agent.go`, related transport and tests, `internal/core/modulehost/stores.go` for the pinned operator deadline list and its tests.

**Interfaces** — For a successfully admitted supervised Stores process only, give POST /tools/image/build independent upload and reply deadlines and let computation run until caller cancellation or bounded withdrawal. Return a fresh host-only list of operator deadlines for the seven commands and three raw routes, modeled on Tasks.

- [ ] Use a temporary Unix transport and short controllable limits. Test success after the usual deadline including a call with a nonempty JSON body. Bound the 1 MiB request, clear upload deadlines before computation, set a fresh deadline on response including error writes and cover a stalled body in either direction. Do not start a build after cancelled upload.
- [ ] Cancel during computation, allow a prompt accepted result during shutdown and bound a call that never answers. Keep admission until completion. Stop any cancellation callbacks before releasing. Verify other routes, ordinary modules and inactive providers do not get the exception.
- [ ] Cross-check the operator map against the actual method and path pairs.

- [ ] Run targeted tests for agent admission, supervision, upload and reply deadlines with race detection. Commit `Keep supervised Store builds attached to the admitted provider`.

### Task 3 — Document the integration

**Files** — `docs/docs/architecture/modules.mdx`, related first-run paragraphs as needed.

**Interfaces** — Cover the setup deadline, lightweight status, agent upload and reply limits, activation scope, graceful shutdown, explicit removal and the current installed owner.

- [ ] Verify against the actual handler and adapter tests. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Explain Store caller deadlines and onboarding state`.

## Verification

- [ ] Confirm the affected tests, unchanged public contracts, provider boundaries and both CI suites. Use temporary short deadlines for slow operations. No repeated broad test runs when the same commit has passed.
- [ ] Inspect the combined diff, run `git diff --check`, push, rebase merge after successful checks and verify main.
