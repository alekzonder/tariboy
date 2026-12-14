# Stores PR 4.9 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Serve the seven catalog commands, three image archive routes and agent build tool in the Stores process. Verify parity before turning the provider on.

**Architecture** — The catalog and import staging live in the module workdir. The existing typed SDK client talks to the core for latest tags, artifact reads and publication, agent and automatic builds and registration removal. Keep the daemon on the existing routes until it can switch every owner and every caller together.

**Tech stack** — Go, SQLite, modkit, modproto, the operator and agent gateways and the existing catalog and portable archive services.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Команды и маршруты Stores». Base `aa563f30`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator supplies a clean installation. No conversion or release. No changes to installed manifests, schemas, API snapshots, UI types, builtins or installer.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Keep the production daemon free of the Stores module implementation. The module must not depend on the daemon, commands, main database or publication package. Mount every new handler under the existing module lifecycle. Keep callbacks outside catalog locks. No retries on a lost response.
- Do not select the new handlers in production yet. Use test-only fixtures to compare old and new handlers. Delete the old handlers when the ownership switch lands.

## Review Focus

- Preserve parameter names, order, empty strings, omitted fields, arrays, detailed errors, export headers, archive limits and the exact callback count.
- Check ordered command and route metadata, generated schemas, counts and help. The agent identity comes from the gateway. A dropped response cannot turn into a second installation, build or deletion.
- Hold lifecycle admission until the last use of the database or import directory. Cancellation during an upload or callback cannot obstruct the next process start.

---

### Task 1 — Port the catalog commands

**Files** — `internal/modules/stores/{commands,types,commands_test}.go` and the module declaration.

**Interfaces** — Declare store.add, store.list, store.show, store.refresh, store.auto, store.ref and store.remove with modkit.Command, modkit.WithResult and the existing group. Use the precise parameter and schema names of `internal/commands/{stores,stores_types}.go`. Attach the handlers to the existing Stores module. Bind StoreRemoved from the SDK and adapt the test client as needed. Use m.begin for lifecycle admission and release. Update TestModuleManifestAndFailedStart to check the new metadata. Do not copy the Assessments read exemption.

- [ ] Pin all seven commands and schemas against the existing CLI and HTTP declaration. Verify registration and listing, missing names, refresh, automatic selection and reset, explicit empty ref, bad ref, duplicate names and local removal. Use modkit.Params to preserve strings and list conversions.
- [ ] Share existing catalog operations, state access and error mapping. Preserve arrays including empty results. Confirm exactly one removal callback carrying the actual source and name after success, none after failure. The callback must see the row already gone. Surface callback failure and do not replay deletion. Serialize the setup-only catalog read with this delete and its callback so onboarding cannot see a deleted default Store before the core records the removal. Keep lightweight status independent. Do not hold the catalog lock across the callback or while awaiting the setup gate.
- [ ] Run `go test -race ./internal/modules/stores -run 'Command|Remove|Catalog|Manifest'`. Commit `Serve the seven Store commands from the module catalog`.

### Task 2 — Serve portable image archives on the module socket

**Files** — `internal/modules/stores/{archive,archive_test}.go`, `internal/modkit/importguard_test.go`. Task 3 wires handlers to the running module.

**Interfaces** — Supply the existing three raw routes and a handler using imageportable.Service with StagingRoot under the module workdir and the SDK as Artifacts. Permit the exact imageportable package only to Stores among modules and modkit. Test both import directions and similar sibling names.

- [ ] Follow the current export, preview and apply contracts in `internal/api/server.go`. Cover export headers, invalid ref, interrupted responses, unknown or excessive upload length, truncated or invalid archives, staging and cleanup. Keep the known 64 MiB limit and bounded apply request. Preserve the existing empty-body apply and optional ref. Keep the response envelope and status codes.
- [ ] Exercise export, preview, same-version restart, apply to a new name, reuse and invalidation. An error after requesting installation must never trigger automatic replay. Do not retain open files across requests.
- [ ] Run `go test -race ./internal/{modules/stores,modkit,imageportable} -run 'Archive|Import|Portable|Artifact'`. Commit `Handle portable image archives in the Stores workdir`.

### Task 3 — Connect the agent tool and archive routes

**Files** — `internal/modules/stores/{tools,tools_test,module,module_test}.go`, related module fixtures and tests.

**Interfaces** — Use modkit.Identity for the authenticated agent, the existing SDK BuildAgentImage callback for publication and imageportable.Artifacts for archive requests. Declare image-creator, its POST /tools/image/build with that capability, the three raw archive routes and images.portable. Keep private source and service ownership intact.

- [ ] Pin the manifest and verify actual method, path and capability. Bind the Task 2 handlers in the same lifecycle as the agent tool. Stage in the module's image-imports. Reject requests when unavailable. Preserve the 1 MiB request limit and the existing missing_args, bad JSON and build errors. Accept an omitted tag. Never trust a body-supplied agent name.
- [ ] Cover both relative and absolute source paths, an explicit tag and default publication, service refusal and lost reply. Verify one build per accepted call. Cancel and join in-flight requests before closing module resources.
- [ ] Run `go test -race ./internal/modules/stores -run 'Tool|Agent|Image|Manifest|Runtime'`. Commit `Connect the Stores image tool and archive routes to core`.

### Task 4 — Compare published contracts through the gateway

**Files** — External test files under `internal/modules/stores` and test-only adapters in `internal/commands` when needed.

**Interfaces** — Reuse the real SDK, gateway and private socket fixtures from runtime_test.go. The isolated registry and router must have no existing Store or archive owner, so no change to the installed capability mapping or route-ownership checks is required. Reuse the repository's existing Store response fixtures, catalog service, local Git and temporary image service. Compare the command descriptions, schemas, statuses and payloads against the installed handler. Do not mount both sets of public handlers in one router.

- [ ] Exercise all seven commands. Verify the setup services remain core-only and the source routes are private. Compare a local registration, ref reset, duplicate, missing, schedule and failed callback. Account only for generated temporary paths, commits and timestamps.
- [ ] Test a tool call through the agent gateway with a missing capability, successful calls and typed errors. Check the caller and operation count. Verify a real export, preview, restart and application through the raw routes with matching digest, content type and filename.
- [ ] Run `go test -race -count=3 ./internal/modules/stores -run 'Gateway|Contract|Parity'`. Commit `Compare Store commands and image routes through the gateway`.

### Task 5 — Document module route ownership

**Files** — `docs/docs/architecture/modules.mdx`.

**Interfaces** — Describe the module handlers, permission set, published catalog shapes and core artifact ownership. Keep installed behavior clear.

- [ ] Check the actual manifest and route tests. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Document the Stores command and archive handlers`.

## Verification

- [ ] Check production dependencies, manifests and public contracts. Run targeted race tests, `make check`, build and verify both CLI version forms. Repeat the CLI and HTTP, agent and portable image baselines.
- [ ] Review the combined diff, run `git diff --check`, push and verify CI on the exact tip. Rebase merge and verify the resulting tree and remote main.
