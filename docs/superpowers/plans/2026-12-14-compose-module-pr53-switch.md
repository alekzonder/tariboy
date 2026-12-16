# Compose PR 5.3 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and review the tasks together before merge.

**Goal** — Run team portability and onboarding in one supervised Compose process. Keep the CLI reconciler local and core group operations independent.

**Architecture** — The new program uses the SDK's private workdir lock, the shared Compose file contract and the private services from [PR 5.2](2026-12-14-compose-module-pr52-services.md). No second startup routine or request fallback.

**Tech stack** — Go, protocol 2, modkit, existing CLI, Desktop and server installation.

**Spec** — [Compose](../specs/2026-12-14-compose-module-design.md). Base `65497234`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. Fresh installation. Operator cleans the host. No data transfer or release. No access to operator files, host database or operator socket from the module.
- Use focused TDD, controlled time and existing tests. No duplicate integration runs. Review scoped diffs and git diff --check. Commit only owned files via git commit --only -F - with a quoted heredoc. Keep user commands, status codes, output shapes and help. Only the documented plan command receives a new HTTP binding.
- Task 4 supplies `internal/modules/compose/module.go`, package `compose`, `New(version string) *Module`, Name, Exec, Ready(), Start(ctx, env), embedded *modkit.Module. Shared `state` holds ctx context.Context, core *modkit.Client, imports teamportable.Service, setup *firstRun. Use modkit.WithResult and modproto.Command. Bind handlers via `m.command((*state).myMethod)` where `func (s *state) myMethod(ctx context.Context, p modkit.Params) (any,error)`. Return modkit.Error for public errors. Task 4 maps modproto.ServiceError and other errors.
- Task 1 supplies `func (m *Module) teamCommands() []modkit.Command`, `teamRoutes() []modproto.Route`, `func (s *state) exportTeam(w http.ResponseWriter,r *http.Request)`, `previewTeam(w,r)` with the same signature. Task 4 registers the two handlers with context and lifetime checks. Keep internal/teamportable. Import internal/composefile for YAML. No CLI reconciliation in the module.
- Task 2 supplies `func (m *Module) onboardingCommands() []modkit.Command`, `firstRun` and `newFirstRun(ctx context.Context, core *modkit.Client) (*firstRun,error)`. Initialize the automatic claim before returning. Start any first-run work asynchronously. `func (f *firstRun) wait()` joins work after ctx cancellation and admitted requests drain. The setup path may fail without preventing team use. Team and setup callbacks are concrete modkit.Client methods.
- Task 3 supplies `modulehost.ComposeManifest(version string) (Manifest,error)`, `host.PrepareCompose(ctx, proc.sibling(m), coreSocket) error` and the executable. Task 4 handles calls from the daemon and CLI, common command registry changes, operator schema generation and shared test fixtures. Notify each other when exported signatures are ready.

## Review Focus

- Ensure there is one owner per route, a single ongoing setup per daemon and no startup wait for Git or a build. Enforce operator removal even while Compose is stopped. Keep quick reads independent from setup writes.
- Compare public help and schemas and test real module calls. Include JSON request parameters beyond the path ID. Check group and image conflicts, upload limits, lease expiry and restart. Missing, disabled and unavailable providers leave core commands usable.

---

### Task 1 — Move team commands and archives

**Files** — `internal/modules/compose/team*.go`, `internal/commands/team*.go` and team results from `groups_types.go`, associated tests, `internal/api/server.go` and team archive tests. Coordinate shared golden and typed tests with Task 4.

- [ ] Move the five team commands and their named response types. Keep all existing command names, arguments, summaries and HTTP routes. Give `team.import.archive.plan` the typed GET binding specified in the design. Remove the old unregistered apply-internal indirection. Keep existing group commands in core.
- [ ] Use TeamSnapshot for export, Agents and Groups for planning, TeamImages for the exact required refs before preview and again before apply. Use TeamCreateGroup and TeamRunAgent for mutations. Preserve group lead, settings, unsupported-section errors, YAML editing, refs, update_existing, step records and partial failures. Keep the minute heartbeat and five-minute lease recovery. Never retry a mutation after lost acknowledgement.
- [ ] Move the two raw routes for group export and team import. Preserve content headers, body length requirement, 256 MiB limit, transient file cleanup and failed preview cleanup. Keep upload and JSON preview on the same planner.
- [ ] Move or adapt existing team tests to exercise the SDK. Preserve the existing public fixtures. Commit `Serve team imports and exports in the Compose module`.

### Task 2 — Move first-run behavior and keep core facts in the daemon

**Files** — `internal/modules/compose/onboarding*.go`, `internal/onboarding`, `internal/commands/onboarding*.go`, `internal/daemon/module_setup*.go`, `internal/daemon/module_store_callbacks*.go`, `internal/daemon/onboarding_test.go`, `internal/registry/registry.go` Onboarding field, relevant startup lines in `internal/daemon/phases.go`. Task 4 owns Compose activation in phases.go after your edits.

- [ ] Move the two commands and four typed results. Use the SDK to report the host PATH, agent count, quick Store read, marker and published tags. Preserve the five-minute harness cache and refresh, basic:latest preference, newest fallback and exact status/error fields.
- [ ] Preserve the automatic claim, disabled setup and explicit Retry. Coalesce retries, keep the setup loop independent of operator cancellation, wait only for an expected Stores provider on automatic startup and never replay a write. Preserve partial status if Stores is unavailable. Test restart, cancellation and removal.
- [ ] Remove the daemon's automatic setup loop. Keep only the facts and core actions backing the callbacks in the daemon. Move those out of the old onboarding service and registry context if practical. Keep the existing source, flag precedence, marker and conditional update. Keep automatic removal tracking without the module. Coordinate changes to modules.go with Task 4. Adapt existing fixtures and tests for the real module. Commit `Run first-time setup and retry in Compose`.

### Task 3 — Supply and supervise the Compose program

**Files** — `cmd/tariboy-module-compose`, `internal/core/modulehost`, manifest fixture and its tests, `Makefile`, Desktop host and bundle, server installation, update and release packaging contracts in scripts and tests. Task 4 owns Compose activation, CLI discovery and integration fixtures.

- [ ] Follow the supervised Stores and Assessments pattern. Build the versioned program and pin its declaration with version blanked. Use only agents.read and compose.callbacks. Preserve the command groups team, team.import, team.import.archive and onboarding, seven commands and two raw routes. Let imports and exports use caller deadlines. Verify launch, permissions, exit, disable and a missing sibling without adding a capability, tool or symlink.
- [ ] Add the program next to Stores in full builds, local and remote installers, updater, Desktop and the three server archives. Keep build-core independent. Check the actual manifest and sibling. Run focused Go and shell tests, Rust tests and clippy. Task 4 runs the aggregate checks and verifies server archives. No publishing. Commit `Ship the supervised Compose program`.

### Task 4 — Activate Compose, verify the boundary and update the guides

**Files** — `internal/modules/compose/module*.go`, `internal/commands/daemon.go`, command contract tests and fixtures, daemon activation after Task 2 in `internal/daemon/phases.go`, CLI registration, module import guard, integration fixtures, API snapshots, generated UI types, documentation and roadmap.

- [ ] Supply the module lifecycle and declaration, shared admission and error handling. Keep manifest inspection free of I/O. Use a single private staging root in env.Workdir. Cancel and join accepted work before leaving the SDK lock. Keep SDK and module imports within permitted shared contracts. No provider package or teamportable in tariboyd.
- [ ] Remove old command registrations and groups. Prepare the sibling once, after Stores preparation. Register builtin CLI descriptions for offline help. Preserve local Compose operation without server-side Compose. Adapt typed calls and active gateway fixtures. Verify the group export and team import responses, setup, CLI, core-only build and disabled provider. Check raw route handling and unknown outcome behavior.
- [ ] Generate the operator snapshot and UI types via AGENTS.md. Compare old operations and schemas. Only GET /api/team-imports/{id}/plan is additive. Update owner docs, command reference and programme roadmap. Commit `Activate Compose for teams and first-run setup`.

## Verification

- [ ] Inspect the combined diff and focused test results. Run make full-check once for the integrated switch, verify both version flags and archive contents. Review any baseline failures separately. Verify green CI on the approved head before rebase merge. Verify matching pushed main and tree.
