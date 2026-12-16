# Core package relocation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one combined review.

**Goal** — Finish stage 7 with the daemon implementation in `internal/core` and enforce the dependency boundary.

**Architecture** — Move the daemon-owned package trees together, leave shared packages in place and use Go's production dependency graph to verify both directions.

**Tech stack** — Go, existing build and documentation tooling.

**Spec** — [Core package boundary](../specs/2026-12-14-core-package-design.md). Base `10424bad`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. No version bump, migration, release or change to runtime behavior. Preserve unrelated work. Inspect scoped diffs before commit. Use git commit --only -F - with a quoted heredoc. The controller handles integrated checks.
- Shared exceptions are listed in the design. Task 1 owns cmd/tariboyd/links_test.go, cmd/tariboy-module-scripts/links_test.go and internal/composefile/deps_test.go. The controller rewrites all other Go paths. Task 2 owns current documentation and path references outside Go except build scripts. Task 3 owns the move and build checks.

### Task 1 — Guard the production dependency graph

**Files** — cmd/tariboyd/links_test.go, cmd/tariboy-module-scripts/links_test.go and internal/composefile/deps_test.go.

- [ ] Extend existing Go dependency tests. The daemon and production code in internal/core must stay within core and the exact shared set in the spec. Verify all six module executables have no production imports under core, including indirect imports. Keep tests small, non-vacuous and compatible with the existing checks. Check synthetic near misses.
- [ ] Run the new focused test before the move and tell the controller when it detects the old imports. Avoid relying on source paths that change during the move.
- [ ] After the move, run the focused tests again and commit only these files.

### Task 2 — Update current documentation and client tooling

**Files** — README.md, AGENTS.md, docs/docs, ui, tbox/testdata/compat/README.md and source comments in desktop/src-tauri/src. No historical plans, scripts or Go files.

- [ ] Update existing path references for the directories in the controller's move list. In AGENTS change only paths. Keep the historical design and plan record. Describe the dependency boundary in the contributor guide and architecture documentation.
- [ ] Update the UI generator to read the relocated operator snapshot. Regenerate via npm run api-types from ui after the move. Check the only generated change is the source path comment. Other UI and Rust edits are only stale path comments. No UI or native behavior change.
- [ ] Verify references and commit only owned files. Documentation and UI checks run in the aggregate checks.

### Task 3 — Relocate core and verify the whole tree

**Files** — internal/core and the previous locations, Go callers except Task 1 files, Makefile, scripts, backend roadmap.

- [ ] Move these package trees from internal into internal/core and update Go imports and path literals. Move `internal/moduleapi/moduleapitest` to `internal/testutil/moduleapitest`. Keep tracked assets intact.
  `agent agentapi agentdir agentskills ailimits aiproxy api audit auditexport backup client commands composecmd daemon daemonctl events filebrowser fsbrowser gateway groups harness image imageartifact imageprovenance imagesnapshot imagesource logrotate loop mail maintenance modevents moduleapi onboarding operations pathjail paths modulecaps modulehost pricingcatalog proctree registry retention schedule selfupdate shim store storesource supportbundle telemetry toolcheck userpath`
- [ ] Adjust repo-relative paths in tests and shell commands and check package compilation, dependency gates and snapshot equality. Compare the tree to the mechanical rewrite and inspect other changes directly.
- [ ] Record stages 3, 6 and 7 in the roadmap. Verify core-only build, final checks and CI, review, then rebase merge and push main.
