# Autonomous Tariboy core Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the coupled daemon and client with a standalone Go runtime, a four-program distribution and a real optional Echo module.

**Architecture:** Build reusable libraries and core at their final paths. Exercise them via next/ applications before switching the root commands. Keep the existing distribution operational until cutover.

**Tech Stack:** Go 1.26.3, SQLite, Unix sockets, JSON-RPC 2.0 over HTTP and WebSocket, Make.

**Spec:** [Approved autonomous core design](../specs/2026-12-17-autonomous-core-design.md)

## Global Constraints

- Each numbered stage is a separate linear PR. Run focused failing tests first, implement, repeat to green and commit by path. Run local make check at each integration boundary and wait for green PR checks before rebase merge and the next stage.
- No dependency on previous application code, SDK, named product extensions or their schemas in the new runtime or apps, including tests and transitive imports. Only approved independent libraries. No UI, Desktop, old module adaptation, data migration, global module links, npx skills or automatic daemon start.
- Use isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR, tool stubs and private listeners for tests. Never touch live state. Support Linux and macOS. Leave release versions alone.
- Reuse proven code with its tests and validation. Each nested module has go.mod, explicit local wiring for development, gofmt, vet and test coverage in CI. Keep old checks running until their inputs are replaced. No permanent next/ imports.

## Review Focus

- Concurrent writers on an empty root publish one complete VERSION. A nonempty root without it remains byte-for-byte unchanged.
- Mail reply racing a deadline cannot both close the request and fire a late notice.
- A restart between shim exit and result commit must produce one completion and no duplicate run.
- A subscription losing access during a read must not deliver the stale response.
- A slow client or crashed provider must not stall unrelated calls or consume unbounded memory.

---

## Stage 1 — Guard the boundary and storage format

- [ ] In libs/imagekit/paths/format_test.go test concurrent first use, marker symlinks, invalid, missing, older and newer formats, config-only roots, images symlink and repeated opens. Assert no mutations on refusal and exact "1\\n" on success. Run (cd libs/imagekit && go test ./paths).
- [ ] Implement paths.EnsureFormat(base string) error in format.go with directory locking and atomic publication. Fail before writes to incompatible roots. Include path, required/actual format and manual recovery guidance. Defer activation in tbox to stage 7 to keep this release usable.
- [ ] Test forbidden direct, indirect and test imports with fixtures in scripts/test-core-boundaries.py. Implement scripts/core-boundaries.py using go list -deps -test across module roots and explicit allowed project paths. Verify no named provider contracts in new code, including SQL. Exercise the checker on real and synthetic graphs.
- [ ] Add Makefile target autonomous-check, include in backend-check, verify check reporting and run make autonomous-check. Deliver the spec, plan, working guard and storage package.

## Stage 2 — Shared communication libraries

- [ ] In libs/rpckit/registry_test.go and transport_test.go test typed calls, schema discovery, invalid requests, request IDs, errors, parallel replies, bounded clients and cancellation. Run go test ./... inside the module. Implement registry.go, protocol.go, http.go, websocket.go and client.go around Registry, Register, Call(ctx, method, params, result) error and notifications. Keep authorization with callers.
- [ ] In libs/moduleproto/manifest_test.go reject unsafe binaries, collisions, unknown permissions and malformed declarations. Implement Manifest, Handshake, permission and service types in manifest.go and protocol.go. Use rpckit for calls over a private local connection. Verify without importing SDK.
- [ ] In libs/mailkit/mail_test.go test per-recipient delivery, request/reply, read state, deadline vs reply, deduplication and rollback. Implement Open(db *sql.DB), transaction-aware Send, Reply, List, Read and deadline operations in mail.go, store.go and deadline.go. Add client and cli with Run using injected args, streams and environment. Test through a local fake endpoint.
- [ ] Run make autonomous-check and publish all three independent modules with tests and usage examples.

## Stage 3 — Embeddable runtime

- [ ] In core/core_test.go exercise Open(Options), Start(ctx), Shutdown(ctx), Close(), ownership contention, restart, transaction rollback and event replay. Implement core.go, options.go, internal/storage and internal/events. One SQLite owner, transactional append, cursor acknowledgment, bounded journal, reset and ephemeral delivery.
- [ ] In core/image_test.go build a local source with prompt and skill, inspect the published digest through imagekit and run from a pinned tag. Implement image.go and internal/image. Extract missing shared build logic into libs/imagekit with cross-consumer fixture tests.
- [ ] Implement internal/agent, internal/mail and public agent.go/mail.go after tests of address ownership, creation, settings, removal, wake and deadline handling. Use the same DB connection in mailkit. Prove commit-before-notify.
- [ ] Port shim watchdog, terminal and harness adapters into core/shim and core/internal/execution. Build next/cmd/tariboy-shim and tariboy-mail. Test active restart, interrupted completion, lost process, timeout, cancellation, terminal reattachment, PATH and per-agent tools with isolated stub harness in core/execution_test.go.
- [ ] Test the public runtime from a separate Go consumer, including two agents, a letter exchange, manual and interval runs, switching images and persistent history. Run make autonomous-check.

## Stage 4 — Module host and example

- [ ] Test core/internal/service and core/internal/module with denied access, stale session, revoked capabilities, blocked provider, malformed package, restart limits and registry cleanup. Implement owner-qualified registry, checked dispatch, scoped mail, process supervision, install, enable, disable, restart, logs, inspect and uninstall behind core.Modules and core.Services.
- [ ] Test an agent tool and module event subscription through authenticated local RPC. Exercise tool removal, stable IDs on replay, expired cursors and cross-module calls with an independent fixture. Expose only approved metadata, own mail, iteration request and explicit events.
- [ ] Implement examples/modules/echo/{go.mod,module.json,main.go,README.md} plus generic make build-module echo, using validated names. Verify package in bin/modules/echo, ping, tool and exactly one greeting through actual host in core/module_test.go. Verify make autonomous-check without a bundled module.

## Stage 5 — Daemon and live transports

- [ ] In libs/aiproxy/proxy_test.go exercise provider requests, streaming, expense attribution, budgets, redaction and restart with fake providers. Extract proxy, own DB and token handoff. No task, epic or group fields. Run standalone go test ./....
- [ ] Test next/internal/config and next/internal/daemon for flags, env, YAML, defaults, external config, format errors, binary lookup, runtime paths, shutdown and exclusive startup. Implement next/cmd/tariboyd and application wiring including optional proxy hooks.
- [ ] Test next/internal/daemon/transport for HTTP/WS parity, Unix default, Origin, TCP auth, cancellation, terminal stream, service discovery and module routing. Bind typed core operations to application schemas and CLI descriptors. Expose JSON-RPC without SSE.
- [ ] Test watch races, revoked access, overflow and reconnect. Implement opt-in reads, subscribe before snapshot, coalesce, suppress identical results, resync and bound queues. Exercise make autonomous-check on real isolated daemon.

## Stage 6 — Operator CLI and full next distribution

- [ ] Test next/internal/cli/local for version, help, completion, daemon start/stop/status/restart/logs, config show/validate, paths and doctor with missing, inaccessible and unresponsive daemon. Implement PID identity checks, preflight errors and explicit startup only.
- [ ] Test next/internal/cli/remote for offline catalog, machine-readable output, dynamic discovery, collisions, watch and rpc methods/describe/call/watch. Generate built-in commands from the stage 5 descriptors. Wire next/cmd/tariboy.
- [ ] Add make build-next and scripts/autonomous-e2e.sh. Assert exactly four executables in an empty directory, local source build, two agents, terminal, mail, abrupt and graceful restarts, disabled and enabled proxy, CLI watch, real module install, enable, ping, greeting, logs, disable and removal. Run the E2E and make autonomous-check.

## Stage 7 — Cutover and verification

- [ ] In tbox/cmd/tbox and relevant tbox/internal entry points test both launch orders, concurrent start, private overrides and refused writes. Activate paths.EnsureFormat before writes. Verify tbox and daemon see identical published images, tags, prompt, skills and digests.
- [ ] Replace superseded cmd and internal implementations with next/cmd and next/internal. Keep unrelated consumers outside the new build and preserve their sources. Remove next and its temporary targets. Recheck final imports, public consumer and minimal build.
- [ ] Update Makefile, scripts, PR workflow, README.md, AGENTS.md and contributor/architecture docs for the delivered distribution. Replace checks tied to retired functionality with independently runnable component, integration and consumer checks. Keep unaffected checks. Document incompatible clean startup, trusted modules, proxy outage and loss of replay history.
- [ ] Run make build-core, make check, applicable full-check and isolated smoke scenarios. Check version outputs, real harness execution, final PR head, rebase merge, remote main and fresh consumer dependency resolution. Audit the spec against results and record limitations.
