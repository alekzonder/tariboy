# Stores PR 4.1 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Remove the registry client from the daemon and give Compose and onboarding a small Store contract before moving the catalog.

**Architecture** — Keep one set of CLI descriptors. Supply registry execution from the CLI entry point. Use a neutral registration record and shared name validation. Give onboarding a catalog interface with a cheap registration query.

**Tech stack** — Go, SQLite, existing command registry and dependency guards.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section PR 4.1. Base `d0c03939`.

## Global Constraints

- Follow AGENTS.md. Use a temporary base and runtime directory and disabled HTTP or isolated loopback. Keep tests away from the live installation. Use TDD and capture the failing and passing result.
- Keep the operator OpenAPI and generated types, existing help output, caller errors, command names, version and public behavior. No schema, deployment or installation changes.
- The operator prepares a clean installation. Preserve existing restarts and explicit exchange commands. Keep all existing Store workflows operational while these callers are being decoupled.
- Tasks 1 and 2 can run concurrently. Task 3 uses Task 2. Task 4 describes the combined result. Review the full staged diff, run `git diff --cached --check` and commit only owned files using a quoted heredoc with no trailers.

## Review Focus

- The CLI can call a remote registry with the local daemon stopped. The daemon still reserves all three names and advertises the same command descriptors without linking the client.
- Store names reject separators, case changes, tags and the two directory names. Image tags still accept valid semantic versions.
- The UI can request onboarding status without waiting for a Git operation. The default may have a different name. Removing it prevents automatic registration on the next start.

---

### Task 1 — Run registry commands only in the CLI

**Files** — `internal/commands/{daemon,registrycmd,registrycmd_test}.go`, `cmd/tariboy/{main,registrycmd,registrycmd_test}.go`, `cmd/tariboyd/links_test.go`.

**Interfaces** — Keep `commands.BuildRegistry()` for daemon callers. Add a constructor taking named push, pull and login handlers for the CLI. Keep HTTP nil, normal registry handlers and one description per command.

- [ ] Extend the daemon dependency test to detect `internal/regclient` and run it against the current binary's package graph. Add a test of the daemon-side handlers returning a local-only error before any filesystem or network work. Verify the three registry help entries agree between CLI and daemon and real CLI dispatch still handles JSON, local validation and error codes in an isolated home.
- [ ] Move client creation, local paths, command execution and login output to the CLI. Supply a single error-returning handler for all three daemon descriptors. Register real handlers before CLI module discovery. Avoid global state, command replacement and duplicated metadata. Map image.ParseRef failures to the same bad_ref error as commands.parseImageRef. Keep input sources and output formatting. Preserve the existing standalone registry and its local client.
- [ ] Run `go test ./cmd/tariboyd ./cmd/tariboy ./internal/commands ./internal/regclient ./internal/cli`. Check command docs, CLI-only registration and the daemon link test. Expect no HTTP command or snapshot changes.
- [ ] Commit `Keep registry transfer execution in the operator CLI`.

### Task 2 — Share Store registrations and name rules

**Files** — `internal/storeproto/registration.go` and tests, `internal/stores/stores.go` and tests, `internal/compose/{file_stores,file_queues}.go` and tests, `internal/image/ref.go`, shared name helper in `internal/imagecontract` and related tests.

**Interfaces** — `storeproto.Registration` has the same five string fields and JSON names as `stores.Store`. Keep `stores.Store` as an alias. The shared name predicate accepts the exact previous grammar. Preserve `commands.StoreView` as a named result type.

- [ ] Add a test detecting the production Compose dependency on Stores and cover valid Store names and invalid names in both Compose declarations and workflow selectors. Add parity cases for image refs, dot components and semantic version tags. Run the tests and confirm the coupling.
- [ ] Move the five-field record to the neutral package. Extract the simple component rule from `image.ParseRef` into the neutral image contract and share it with Store validation. Keep refstore.CheckName calls for filesystem checks and exclude dot and double-dot from the simple predicate and preserve separate version-tag validation. Use the shared predicate in Compose. Keep public errors and selector lock ordering. Remove the old exported Stores wrapper once no callers remain.
- [ ] Verify non-test dependencies of storeproto omit core state, image, commands and module implementations. Run `go test ./internal/{imagecontract,refstore,image,storeproto,stores,compose}` plus the Store and OpenAPI tests of `./internal/commands`.
- [ ] Commit `Share Store registration and name rules with catalog consumers`.

### Task 3 — Keep the onboarding status query in the catalog

**Files** — `internal/onboarding/{onboarding,onboarding_test}.go`, `internal/stores` registration query and tests, related onboarding fixtures in `internal/commands` and `internal/daemon` if needed.

**Interfaces** — The consumer in onboarding needs `List`, `Add` and `Registrations(ctx context.Context) ([]storeproto.Registration, error)`. The existing catalog passed to the service implements all three.

- [ ] Start with a failing dependency check or a fake registration reader that returns a distinct error. Cover lookup by configured source, failure reporting and avoidance of List from Status. Retain the real held-lock test and keep a concrete catalog in the fixture for PrepareBuild and Remove.
- [ ] Move the existing name/source query from onboarding to the catalog. Keep it independent of the catalog mutex and Git. Preserve context cancellation, row errors and missing database handling. Keep setup on List, match default name and sources as before and retain the explicit removal marker. Use the shared registration type in onboarding. Remove its production dependency on Stores and its direct SQL query.
- [ ] Run `go test ./internal/{stores,onboarding}`, `go test ./internal/{commands,daemon} -run 'Store|Onboarding'` and repeat `TestStatusDoesNotWaitForTheCatalogLock` under the race detector. Check that onboarding no longer imports the catalog in production.
- [ ] Commit `Read onboarding status through the Store catalog`.

### Task 4 — Describe the boundaries for contributors

**Files** — `docs/docs/binaries/store.mdx`, relevant command registry and onboarding paragraphs in `docs/docs/architecture/index.mdx` or `docs/docs/development.mdx`.

**Interfaces** — Document current ownership from Tasks 1–3. Keep the existing product behavior and paths. Leave future module deployment to its own change.

- [ ] Check the actual command registration and status path. Explain which process executes registry transfers and how the daemon exposes help. Distinguish the standalone registry UI from Desktop. Document how to keep onboarding status cheap during builds.
- [ ] Run `cd docs && npm run doctor && npm run build` locally and inspect changed links. Do not publish.
- [ ] Commit `Explain registry command ownership and onboarding reads`.

## Verification

- [ ] Check the package graph, CLI and HTTP help, local Store operations, onboarding and the existing registry round trip in an isolated installation. Compare the operator schema and generated UI types with the base. Run `make check`.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI checks at the tip. Rebase merge and verify the resulting tree and remote main.
