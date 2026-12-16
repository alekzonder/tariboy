# Stores PR 4.7 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Hold a real image or workflow source over a private Unix stream, test it with a local catalog and stop using the source when the serving process goes away.

**Architecture** — One open request holds the catalog lock, temporary directories and transport. A second request confirms that core has validated the target refs. After installation the client can check the same source before publishing. Workflow sources are ready immediately. Bind each conversation to one supervised Stores lifetime. Keep the current in-process catalog in production until all consumers are ready.

**Tech stack** — Go, HTTP/1 over a Unix socket, modkit.Module.Routes, modproto, the existing catalog and supervisor.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Источник сборки на сокете Stores». Base `c0e1b18b`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator supplies a clean installation. No conversion, release, module deployment or public API changes.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Keep the module implementation out of the daemon dependency graph. No new public routes, gateway service, grants, manifest, executable or ordinary SDK client methods. No change to the caller contract in Tasks.
- The owner of the open request holds and closes the source. Never let a disconnected or repeated confirm start another installer. Never wait for the installer while holding a mutex used by control requests. Only a complete 409 store_busy at open permits a retry.
- A single source can outlive the 30-second service timeout. Bound request bodies, messages and control replies. Bound blocked writes separately from Git, lock wait and installation time. No scanner limit on the combined log. Caller cancellation or loss of the serving instance must end the held stream.

## Review Focus

- Verify preflight before installation, the exact source ID and phase at each step, partial installer output, ordered writes, held directories through Check and cleanup after cancellation. A successful confirm acknowledges a signal. Only the ready event indicates that files can be used.
- Keep response buffering in one reader. A complete newline ends a message. Truncation, invalid fields, unexpected messages, EOF after ready or extra bytes invalidate the lease. Verify provider lifetime on return from short calls, including a replacement using the very same socket name.
- No current supervised instance means Stores is unavailable. An ordinary module at the same path does not qualify. Source use cannot grant an active agent tool exception or block shutdown.

---

### Task 1 — Define the source protocol

**Files** — `internal/storeproto/{source,source_test}.go`, `internal/modkit/importguard_test.go`.

**Interfaces** — Use three private POST paths `/sources/open`, `/sources/confirm` and `/sources/check`. JSON requests are `OpenRequest{Kind,Selector string}` with kind image, auto or workflow, or `SourceID{ID string}` for the two controls. A control returns the same ID in a success envelope. The open response is `application/x-ndjson`. Use lower snake case. All messages have an event and an ID. One line per event.

| Event | Additional fields | Meaning |
| --- | --- | --- |
| preflight | name, path, source_path, commit, lock_digest | Image selected. Empty commit and lock_digest for manual mode. |
| log | data | A nonempty byte slice in standard JSON encoding. |
| ready | path | Absolute directory held by Stores. |
| error | status, code, message | Preparation failed after preflight. |

- [ ] Pin exact wire samples. Reject invalid UTF-8, unknown, missing, duplicate and null fields, malformed IDs, non-absolute or NUL paths, invalid status codes and wrong event shapes. Use existing strict JSON helpers. Require a full Git commit and sha256 lock digest for auto and empty values for manual. Preserve arbitrary installer bytes across writes. Keep the existing selector validation in the catalog. Use the same ID format on both sides. Prefer crypto/rand.Text.
- [ ] Use 128 KiB per encoded line including the newline. Use at most 32 KiB of original bytes per log message. Reuse modproto service body and error limits. Share constants and types. No dependencies on module implementation or daemon.
- [ ] Permit only the exact neutral storeproto contract among new shared module imports. Permit the existing internal/stores catalog implementation only inside internal/modules/stores. Restrict imports of the Stores module tree to itself like Tasks. Test the positive case, siblings, SDK, unrelated subpaths and similar names.
- [ ] Run `go test -race ./internal/{storeproto,modkit} -run 'Source|Import'`. Commit `Define the held Store source protocol`.

### Task 2 — Pin the serving instance

**Files** — `internal/core/modulehost/supervised.go` and adjacent tests. A small peer file for the source connection is fine.

**Interfaces** — Provide a small `Host` method for obtaining the supervised Stores socket and its lifetime. Return unavailable for a missing, stopped, ordinary or cancelled provider. Return a context tied to caller, activation and identity lifetimes with an idempotent release function. Permit a synchronous liveness check against the same instance.

- [ ] Exercise the host before activation, after cancellation, during draining, on token replacement and on a second activation at the same path. Verify that an old pin cannot cross into the new life. Exercise both caller cancellation and explicit release. Test a host without any Stores registration.
- [ ] Use the current supervised calls record under moduleMu and check its activation context as well as running process and token lifetime. Do not call AgentSocket or affect the active tool count. Avoid taking any host mutex through I/O. Reserve only the Unix dial while resolving and opening a connection, or drain pending source socket I/O before path reuse. A connected socket cannot be rebound to a different process. Account for source calls separately from active tools. Cancel them before draining. Never rely on the caller eventually releasing a forgotten handle. Stop any watchers on release. Keep Tasks and Assessments activation behavior.
- [ ] Run `go test -race ./internal/core/modulehost -run 'Supervised|StoreSource|AgentSocket|ActiveTools'`. Commit `Pin source calls to the current supervised Stores process`.

### Task 3 — Serve one held source

**Files** — `internal/modules/stores/{sources,sources_test}.go`, `internal/stores/errors.go` and tests, existing error adapters in `internal/commands/{stores,image_autobuild}.go` as needed.

**Interfaces** — Register the three POST handlers on a mux through modkit.Module.Routes. Construct with a catalog and the absolute modules root. Use the existing module socket, without public exposure through the manifest. The same handler serves every request in one module instance.

- [ ] Use a temporary catalog with local Git and a controlled installer. Cover auto, manual, workflow, malformed input, wrong caller, invalid selector and missing item. Verify that opening an image does not install. Cover partial and multi-frame output, preflight disconnect, cancellation during installation, wrong or expired IDs, repeated confirm, early checks, cleanup and another successful open.
- [ ] Require the modproto.HeaderCaller value `core`, bounded complete JSON, the declared kind and exact fields. Keep catalog lock acquisition cancellable. Reuse OpenImageSource for images. Use PrepareWorkflowBuildContext with its 10-second lock wait for workflows. Return its explicit 409 store_busy before starting the stream. Preserve the existing precise Store errors and bad_imagefile diagnostics. Share the Store error classification instead of copying a second list. Return generic internal errors for unexpected failures.
- [ ] Generate a fresh random ID per opening. Store the one current source under a mutex for short control calls. Confirm signals once. The request owning the open stream calls Prepare, streams the installer output and handles cleanup. Mark ready before sending the ready message. Only a live ready ID can pass Check. Clear the same source before releasing the catalog lock.
- [ ] Flush each newline and use separate I/O deadlines, resetting them across waits. Propagate a failed log write to the installer and release the source on stream loss. Never mix a JSON error envelope into an established stream. Keep the active directory available until the client closes or the request is cancelled.
- [ ] Run `go test -race ./internal/{modules/stores,stores,modkit,commands} -run 'Store|AutoBuild|Source|ImportGuard'`. Commit `Serve held image and workflow sources on the Stores socket`.

### Task 4 — Read held sources from core

**Files** — `internal/storesource/{client,client_test}.go`, closely related transport and test files in the same package as needed.

**Interfaces** — A concrete provider bound to the Task 2 host opens image, auto and workflow sources. Expose preflight metadata or the ready workflow path, `Prepare(ctx context.Context, out io.Writer) (string, error)` for image sources, `Check(ctx context.Context) error` after ready, and idempotent Close. The provider receives its modules directory from its own configuration. No core path is sent to Stores.

- [ ] Use a temporary Unix server. Test strict framing, split and coalesced writes, exact limits, invalid events and IDs, malformed content type, partial acknowledgements, wrong ID on a control, trailing bytes, blocked wait cancellation, EOF and extra data after ready. Count requests on redirects and lost responses. Verify a fresh request only after a complete 409 store_busy at open. Deliver that error to the workflow caller for its existing retry policy.
- [ ] Use only the admitted socket, no redirects, no replay, no stale pooled connection to a different life. Set the core identity header. Keep one pin through opening, confirmation and checks. Bound short controls with the existing service timeout. Cancel pending I/O on pin or caller loss. Keep the open request tied to the caller's operation context through Close. A shorter control call deadline must not expire a successfully held source.
- [ ] Read a bounded line including its delimiter. Validate shape and sequence and match the original selector and kind. Preserve complete typed service errors. Copy each log chunk to the writer before waiting for the next. Propagate writer failure, closing the stream. Check the control acknowledgement and the pinned life before returning. Release on every error and explicit Close. Watch the remaining stream through the same reader after ready.
- [ ] Run `go test -race -count=5 ./internal/storesource`. Commit `Consume held sources from the pinned Stores socket`.

### Task 5 — Exercise the complete exchange

**Files** — External tests under `internal/storesource`, focused lifetime tests under `internal/core/modulehost` as required.

**Interfaces** — Exercise the client and the actual modkit routes using a temporary Unix socket with the same production handler and catalog. Use local Git and a controlled local skills installer. Use test doubles only at process launch and installation.

- [ ] Verify image metadata, manual working copy, automatic HEAD, inherited source assembly, workflow path, control errors, hook output before ready and final bytes without a newline. Keep temporary directories and lock until Close. Verify cleanup by acquiring a second source. Repeat with failed setup, lost confirm and disconnect during setup.
- [ ] Cancel during acquisition, install, idle after ready and during Check. Stop and replace a life at the same path. A stale release must not affect a replacement. A stale opener or control must never reach the replacement. Ensure graceful drain finishes even when the caller fails to close. Test workflow contention with a short controlled wait. Avoid sleeps as synchronization.
- [ ] Run `go test -race -count=3 ./internal/{storesource,modules/stores,core/modulehost} -run 'StoreSource|HeldSource|Supervised'`. Commit `Exercise held Store sources across cancellation and process replacement`.

### Task 6 — Describe the private protocol

**Files** — `docs/docs/architecture/modules.mdx`, related Stores paragraphs if necessary.

**Interfaces** — Document the supported request sequence, phase transitions, replies, caller, lifetime, cancellation, error behavior, limits and ownership in the current release. Explain that the installed catalog still runs in core and that these are module socket routes with no public manifest entry.

- [ ] Verify the prose against the actual routes and tests. Run local `cd docs && npm run doctor && npm run build` without publishing. Check affected links.
- [ ] Commit `Document the private Store source stream`.

## Verification

- [ ] Verify cold and cancelled opens, slow preparation past the normal RPC timeout, unmodified manifests, public and callback snapshots and UI types. Run targeted race tests and `make check`.
- [ ] Verify production dependencies exclude the Stores module from the daemon and the daemon from the provider. Build and verify both CLI version forms. Compare manual, automatic and failed builds against the prior fixtures.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the resulting tree and remote main.
