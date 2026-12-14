# Compose PR 5.1 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and review the tasks together before merge.

**Goal** — Isolate the local Compose client, share the file contract with the team handlers and remove the database dependency from team archive storage.

**Architecture** — The CLI binds its local handlers to one shared command description. Team operations remain in the daemon in this PR. They use the same file parser as the CLI. Keep storage, loop execution and daemon startup out of the parser.

**Tech stack** — Go, YAML, the command registry, the current CLI and portable team archive.

**Spec** — [Compose](../specs/2026-12-14-compose-module-design.md). Base `afe81e13`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. Fresh installation only. No release, conversion, new transport, public API, installed manifest, CLI behavior or generated UI changes.
- Use focused TDD, short deadlines and existing fixtures. Inspect the complete scoped diff and run `git diff --cached --check`. Commit only owned paths with a quoted heredoc and no trailers. Do not duplicate checks across workers.

## Review Focus

- Preserve help, argument order, file locations, schema errors, empty fields and all existing archive behavior. Keep the application of team imports separate from CLI convergence.
- A dependency test must inspect the production packages without their test fixtures. Keep one implementation of each grammar.

---

### Task 1 — Isolate the Compose client in the CLI

**Files** — `internal/commands/{compose,daemon}.go`, command metadata, `cmd/tariboy`, affected CLI tests and command fixtures. Coordinate any edits to the client package with Task 2.

**Interfaces** — Follow RegistryHandlers. Keep the same ordered declaration of the seventeen local verbs and their flags in the command registry. Bind execution in the CLI only. Keep the current caller API and response formatting.

- [ ] Pin CLI and daemon help including aliases, flags before verbs, rest arguments containing commas, default tail and duplicate path handling. Exercise `--socket`, stdin and offline validate, and the existing call selection for dry run and autostart. Never start the live daemon.
- [ ] Move local option creation, stdout and stderr routing, exit codes and client construction into the CLI. Share ordered verbs and defaults without importing the reconciler from the daemon. Retain the current CLI's path, environment and unpack behavior.
- [ ] Run focused CLI and registration tests. Commit `Bind local Compose handlers in the CLI`.

### Task 2 — Separate the common file format and validation

**Files** — `internal/compose/file*.go`, the file portions of `version_check.go`, a shared file package, affected Compose callers, `internal/commands/team.go` and team tests, `internal/image/ref.go`, `internal/schedule/rrule.go` and pure helpers as needed.

**Interfaces** — Provide a single YAML parser and validator to the command-line client and the team handlers. Preserve File, Parse, Validate, the full list of errors for offline checks, and UnappliedSections for team import. Keep file resolution and local environment use on the client. Avoid a wholesale rewrite of the reconciler.

- [ ] Add a dependency test excluding the daemon, commands, main store, client, agent manager, image publisher, scheduler and module implementations from the shared file package. Reuse modproto.ValidAgentName, imagecontract.ValidName, taskproto and workflowfile. Share the existing ParseRef and recurrence normalization logic through dependency-free packages where necessary. Preserve image tag rules, RRULE syntax and error text. Do not add a competing grammar.
- [ ] Move the file contract and tests with minimal renames. Retain strict YAML field and document handling, source sections, queue references, version ranges, first-error and multi-error reporting, and normalized values. Test all previously supported files and the existing team rejection of unsupported sections. Keep CLI resolution and pack behavior intact.
- [ ] Run the shared package, Compose and affected schedule, image and team tests. Commit `Share the Compose file contract between CLI and team operations`.

### Task 3 — Keep team archive state independent of the database

**Files** — `internal/teamportable/operation.go`, related tests and existing shared timestamp helper if necessary.

**Interfaces** — Keep the current operation JSON, atomic saves, timestamp precision, lease renewal and recovery. No database or daemon dependency.

- [ ] Verify identical timestamp strings and stale or active lease behavior using controlled times. Use standard time formatting or the smallest existing pure helper. Add a focused dependency check. Keep current directories and cleanup.
- [ ] Run `go test ./internal/teamportable`. Commit `Remove the database dependency from portable team operations`.

### Task 4 — Check the integrated boundary and document it

**Files** — The dependency guard in `internal/commands` or `cmd/tariboyd`, `docs/docs/architecture/index.mdx` or the contributor guide, affected comments.

- [ ] Verify the production daemon no longer depends on the client-side reconciler. Check unchanged operator snapshot and help, and explain which code is shared with the CLI. Keep installed behavior and team routes accurate. Run local documentation validation if a product page changed.
- [ ] Commit `Check and document the Compose client boundary`.

## Verification

- [ ] Review the combined diff, focused test results, dependency graph and unchanged operator and UI contracts. Run `git diff --check`. Verify both CI jobs on the final revision. Rebase merge and verify the resulting tree and pushed main.
