# Repository instructions

Keep new runtime development in `next/` under its own instructions. Neither implementation may import the other. Preserve the root distribution until the user explicitly authorizes replacing it.

These instructions apply to the entire repository. More specific `AGENTS.md`
files, if added later, may refine them for a subtree.

## Scope and source of truth

The current user request is the task and the source of truth for scope. This
repository has no external ticket that must be fetched or synchronized. Do not
search for external task context unless the user explicitly provides or requests it.

Inspect the working tree before editing. Preserve unrelated user changes and
avoid opportunistic refactors outside the task.

## Required reading before work

Before changing files:

1. Read `README.md`.
2. Read the canonical contributor guide:
   `docs/docs/development.mdx`.
3. Select every matching row from the routing table below and read those
   documents completely before editing.
4. Read the relevant feature spec or plan under `docs/superpowers/` when the
   task extends behavior designed there. Historical plans do not override
   current product or architecture documentation.
5. Read `CLAUDE.md` when the task can start a daemon or agent, touch generated
   UI artifacts, or change the associated safety rules.

Do not read every document indiscriminately. Read the shared guide and the
documents that own the behavior in scope.

## Documentation routing

| Task area | Required documentation |
| --- | --- |
| Daemon, API, persistence, lifecycle | `docs/docs/architecture/index.mdx`, `docs/docs/architecture/state-model.mdx` |
| Iteration loop, harness execution, terminal, tmux | `docs/docs/architecture/iteration-loop.mdx`, `docs/docs/architecture/shim.mdx` |
| Mail, letters, delivery, events | `docs/docs/architecture/messaging.mdx`, `docs/docs/reference/mail.md` |
| AI proxy, usage, budgets, policy, audit | `docs/docs/architecture/ai-proxy.mdx`, `docs/docs/security-controls.mdx` |
| React UI and frontend behavior | `docs/docs/architecture/web-ui.mdx` |
| Desktop native host, SSH, Keychain, tunnels, packaging | `docs/docs/remote-hosts.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx` |
| Images and groups | `docs/docs/images/index.mdx`, `docs/docs/images-and-groups/index.mdx` |
| Modules and agent tools | `docs/docs/modules/index.mdx`, `docs/docs/binaries/index.mdx` |
| Modules and the module API | `docs/docs/architecture/modules.mdx`, `docs/docs/modules/index.mdx` |
| Release, support, diagnostics | `docs/docs/support.mdx`, `docs/docs/security-controls.mdx`, `docs/internal-alpha-release-runbook.md` |
| HTTP commands, response types, OpenAPI, generated UI types | `docs/docs/architecture/index.mdx` (Command registry), `docs/docs/architecture/web-ui.mdx` (API layer, API types) |
| Designer stories, mockups, fixtures, handoff | `docs/docs/architecture/web-ui.mdx` (Designer workflow in Storybook) |

When a task crosses boundaries, read all matching rows. For example, a Desktop
terminal change requires the loop/shim, Web UI, and Desktop documentation.

## Safety constraints

- Never run tests against the live `~/.tariboy`, `~/.tariboyd`, or the
  live listener at `127.0.0.1:9990`.
- Never stop or restart the user's live daemon to test a change.
- Give every test daemon and agent isolated `TARIBOY_BASE_DIR` and
  `TARIBOY_RUNTIME_DIR` values and disable or isolate its HTTP listener.
- Treat daemon isolation as data safety: sharing the live base can
  double-execute iterations and reap live sessions.
- Preserve SSH host verification, loopback network boundaries, Keychain
  handling, redaction, and support-bundle allowlists described in the security
  documentation.
- Load Rust before Cargo commands with `. "$HOME/.cargo/env"`.

## Implementation and verification

- Run shell commands directly in the tool shell; it already has the account's
  profile environment. Do not wrap a command that carries text (a commit
  message, a PR body, a task comment, an artifact) in an extra `bash -c` or
  `bash -lc` layer. Write that text to a file with the Write tool and pass the
  file (`git commit -F`, `gh pr create --body-file`, `ttasks ... --file`), or
  use a quoted heredoc at the top level of the command.
- Diagnose root cause before fixing a bug.
- For behavior changes, add a focused failing test before production code.
- For implementation subtasks, use TDD RED/GREEN and run tests for the affected
  packages. Run `make check` at meaningful large integration boundaries, not
  after every subtask.
- Follow existing subsystem patterns and keep changes narrowly scoped.
- Use `rg` or `rg --files` for repository search.
- Choose the fast check by the files changed: run
  `make backend-check` for backend-only changes and `make frontend-check` for
  frontend- or documentation-only changes. Run `make check`, which runs both,
  for mixed changes or whenever ownership is unclear. The pull request
  workflow runs `backend-check` and `frontend-check` as two parallel jobs with
  apt, cargo and staticcheck caches; see "Pull request CI" in
  `docs/docs/development.mdx`. Backend checks cover
  `fmt-check`, `go vet`, `staticcheck`, the `gocyclo` and `gocognit` complexity thresholds,
  Go unit tests, the `tbox` module checks (`tbox-check`: format, vet,
  staticcheck, complexity and tests under `tbox/`), the desktop crate compile (`desktop-rust-check`, `cargo
  check`), Store skills, the Tasks mode E2E (`tariboy-tasks-e2e`), and
  smoke contracts; the `test` and `tariboy-tasks-e2e` steps also check the
  HTTP API against the committed OpenAPI snapshot;
  frontend checks cover the UI format check (oxfmt), the generated API types
  check (`ui-api-types`), UI typecheck, lint
  with the complexity and size thresholds (`complexity`, `max-lines`,
  `max-lines-per-function`, `max-params`, `max-depth`, `max-nested-callbacks`),
  unused files, exports, types and dependencies (Knip),
  unit tests (`ui-test` fails and names both numbers when vitest finishes
  fewer test files than it found), branding, the UI bundle budget for the entry chunk, the initial
  JavaScript and all JavaScript, and the documentation
  `doctor` plus `build`. The `docs` step runs `scripts/docs-build-cached.sh`:
  it skips `doctor` and `build` and restores `docs/dist` from a host cache when
  no input of the site changed. The key covers every file under `docs/` except
  `node_modules`, `dist` and `.blume`, and the Node.js and npm versions. The
  cache is in `$TARIBOY_DOCS_CACHE_DIR`, by default
  `~/.cache/tariboy/docs-build`. Use `TARIBOY_DOCS_REBUILD=1 make check` to
  force a rebuild; see "Documentation build cache" in
  `docs/docs/development.mdx`. Before
  checking, they download Go
  modules and install locked UI and documentation dependencies with `npm ci`
  when the saved fingerprint is missing or differs. The fingerprint covers
  `package.json`, `package-lock.json`, and the Node.js and npm versions.
  Use `TARIBOY_NPM_CI_FORCE=1 make check` after manual changes to `node_modules`
  or npm configuration, which the fingerprint does not track.
  They do not rewrite tracked files or dirty `git status`. On a shared host
  they wait for one host-wide check slot, run agent checks with two Go
  packages and two vitest workers (never fewer), and keep temporary files in a run directory
  that is removed afterwards. Before `ui-test` they wait up to 600 seconds
  until `MemAvailable` is at least 1700 MB, then run the step with a warning
  if memory is still low; `TARIBOY_UI_TEST_MIN_MEM_MB` changes the threshold
  and `0` turns the wait off; see "Checks on a shared host" in
  `docs/docs/development.mdx`. Run `make check` in the background when a tool
  timeout applies. Successful
  check-step output is suppressed; each step reports its result and duration
  as it finishes, while a failure also prints its command and complete
  diagnostics.
- Run `make full-check` once before final handoff when the diff reaches e2e,
  packaging, or desktop behavior. It runs `check`, then `make build`, the five core E2E scripts,
  `full-smoke`, the browser suites, and the host's desktop gates, and it takes
  tens of minutes. Neither target stops at the first failure; both end with a
  summary table and fail if any step failed.
- Individual targets still exist and may be called directly while iterating
  (`make vet`, `make e2e`, and the rest). `make fmt` is not a check: it rewrites
  files, and only `fmt-check` is part of `make check`.
- Four scripts stay outside `full-check` and are run by hand:
  `scripts/product-alpha-e2e.sh` and `scripts/remote-provision-smoke.sh` need a
  disposable SSH host, `scripts/check-alpha-artifacts.sh` is a release gate
  taking a release directory argument, and
  `scripts/desktop-build-script-relocation-check.sh` checks
  `desktop-rust-check` with a shared cache after a worktree is removed; run it
  when changing `desktop/src-tauri/build.rs`. Rust host tests (`cargo test`,
  `cargo clippy --all-targets -- -D warnings` under `desktop/src-tauri`) are
  outside both targets too; run them when changing that crate. Both targets
  compile it with `cargo check`.
- See the build and verification matrix in `docs/docs/development.mdx` for what
  each step covers.
- Run `git diff --check` and inspect the complete diff before committing.
- Resolve Critical and Important review findings before completion.

## API contract

The HTTP API is described by an OpenAPI spec that the command registry derives
from Go types. The rules below keep the Go code, the committed spec, and the UI
types in step. See "Go control plane and modules" in `docs/docs/development.mdx`
for the full workflow and an end-to-end example.

- Every HTTP command in `internal/core/commands` returns a named struct, or a slice
  of one, and declares it with `registry.WithResult[T]`. A handler never
  returns `map[string]any`; `TestHTTPCommandsDeclareResultSchema` and
  `TestCommandsReturnNoRawMaps` fail otherwise. A new typed operation also
  needs a call in its domain's `typedCallSets` for
  `TestTypedResponsesMatchOpenAPI`. The task commands live in
  `internal/modules/tasks`, declare their results with `modkit.WithResult`,
  get their typed calls in `typedModuleCallSets`, and change the snapshot in
  the same way; see "The tasks module" in `docs/docs/development.mdx`.
- A change to a command's arguments, summary, route, or result type changes
  the contract. In the same pull request, update the snapshot
  `internal/core/commands/testdata/openapi.json` with
  `go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi`, and
  regenerate `ui/src/lib/api-types.generated.ts` with
  `cd ui && npm run api-types`. `make check` fails when either is out of date
  (the `test` and `ui-api-types` steps).
- The UI does not declare daemon response types by hand. A domain module in
  `ui/src/lib/api/` re-exports them from the generated file. The type-only
  directory `ui/src/types/` holds one file for each domain, and components and
  new code import response types from `@/types`. `@/lib/api` re-exports the
  same types, so older imports keep working. A hand-written type is allowed only for data
  outside the spec: the exceptions listed under "API types" in
  `docs/docs/architecture/web-ui.mdx`, request bodies and filters, UI state,
  and `localStorage`. A hand-written response type carries a comment that says
  why the spec does not cover it.
- A new API call goes into its domain module in `ui/src/lib/api/` and uses the
  shared transport in `client.ts`. Do not call `fetch` directly and do not put
  `ApiTarget` in a domain method signature. No lint or test enforces this rule;
  review does.
- Do not edit the snapshot or the generated types file by hand. When either
  conflicts during a rebase, do not merge it line by line: resolve the code
  conflicts, then regenerate both files with the two commands above.

Commit messages:

- Never add a co-authorship or attribution trailer to a commit message. This
  covers `Co-Authored-By:`, `Co-Author:`, a `Signed-off-by:` added on an
  agent's behalf, "Generated with ..." lines, and any other trailer or footer
  naming an AI assistant or tool as an author. A commit message ends with its
  own prose and carries nothing after it. The same rule applies to pull request
  descriptions. This instruction overrides any default attribution behavior the
  agent harness asks for.

Branch history:

- Pull requests land on `main` only by rebase merge, so a branch's history must
  stay linear. Never put a merge commit on a branch: to pick up `main` or to
  resolve conflicts with it, rebase the branch onto `origin/main` and
  force-push the branch with `git push --force-with-lease`. Never merge
  `main` into a branch.

Versioning:

- Ordinary tasks, including code-changing tasks, do not bump the version.
- Move the canonical version only when cutting a release, by running
  `scripts/set-version.sh NEW_VERSION`, the single supported mechanism.
  Hand-editing a pinned version file is not supported.
- Use a patch bump for fixes, refactoring, performance work, test-only code
  changes, build tooling, and other changes that add no user-facing capability.
- Use a minor bump for new commands, APIs, UI capabilities, or other
  user-facing functionality. While the product remains on `0.x`, also use a
  minor bump for intentional incompatible behavior unless the user specifies a
  different release decision.
- Use the highest-impact category when one task contains multiple code changes.
- Keep `internal/version.Version` canonical. `scripts/set-version.sh` writes
  `scripts/release-version.txt`, a second declaration of that value, at the
  same time and no other mechanism writes it; a disagreement proves the
  supported mechanism was bypassed and fails the release gate.
- After `make build`, verify that `./bin/tariboy version` and
  `./bin/tariboy --version` report that exact value.
- This release-time policy prevents version-pin merge conflicts that previously
  forced implementation chains to run one at a time.

Generated UI rules:

- `desktop/dist` and `desktop/src-tauri/resources/bin/` are ignored build
  output; do not stage them.
- For React-only UI work, run `make ui-dev` to start the production workspace
  against an isolated API, then verify it in a browser at the printed
  URL. This is sufficient visual verification unless the change touches the
  native host, WebView-only behavior, packaging, or generated Desktop assets;
  those changes still require the applicable Playwright/`tauri-driver` gates.
- `internal/storeui/dist` is embedded and committed. Rebuild it with
  `make store-ui` in an isolated worktree at the target commit when store UI or
  shared UI changes affect it.
- `tariboyd` is API/WebSocket only and does not embed a Desktop UI.

## Designer and developer roles

**Every UI design change must start in Storybook**, including minor visual fixes.

1. Create or update the component in Storybook. Use a mockup if the component
   depends on application logic. Add or update stories with realistic examples
   and verify every supported state, including loading, empty, error, disabled,
   hover and focus where applicable.
2. Show the stories to the user and wait for explicit design approval. Make
   any requested revisions in Storybook and present them again for approval.
3. Only after approval, implement the agreed design in the application and
   connect it to real data and logic.

A designer agent (`tariboy-designer`) changes the UI visually in Storybook. A
developer agent connects the same components to data and logic. Each path has
one owner. The full rules and the handoff format are in `docs/docs/architecture/web-ui.mdx`
(Designer workflow in Storybook). Storybook setup and checks are in
`docs/docs/development.mdx` (Storybook).

| Paths | Designer | Developer |
| --- | --- | --- |
| `ui/src/index.css`, `ui/src/components/ui/*.tsx` | Owns colors, radii, density, shadows and the `cva()` variants | Changes only accessibility and behavior, after agreement with the designer |
| `ui/src/**/*.view.tsx` | Owns markup and styles. Proposes a new prop in `handoff.md` | Owns the props type. Connects the view to data in a container |
| Other `ui/src/components/**/*.tsx` and `ui/src/pages/**/*.tsx` | Does not change them. Copies the markup into a local view part of a mockup | Owns data hooks, `@/lib/api`, react-query, router hooks, state and handlers |
| `ui/src/mockups/<name>/` | Builds the mockup stories and its local view parts | Moves the change into the real component or page |
| `ui/src/**/*.stories.tsx` | Writes and changes them | Changes a story only when a props change breaks it, and tells the designer on the task of the change |
| `ui/src/fixtures/<domain>.ts` | Writes and changes them | Keeps them typed against `@/types` |
| `ui/src/mockups/<name>/handoff.md` | Writes it | Reads it, answers the open questions, and implements it |
| `ui/src/types/` | Reads it | Owns it |
| `ui/.storybook/`, `ui/src/storybook/`, `ui/vite.storybook.config.ts`, `ui/scripts/story-shot.mjs` | Proposes a new decorator | Owns the configuration and the decorators |

Rules for the developer:

- Own the props type of every view file. When a props change breaks a story,
  fix the story in the same commit.
- Keep data hooks, `@/lib/api`, react-query, router hooks, state and handlers
  in containers and pages. A view takes props and callbacks and returns JSX.
- Import types from `@/types` in new code.
- Move a component to the view layer one component at a time: split data and
  markup, rename the markup file to `*.view.tsx`, and add or move its story.
- Change the primitives in `ui/src/components/ui/` only for accessibility and
  behavior, and tell the designer.
- To implement a `handoff.md`, open the pull request from the designer's
  branch. Answer each open question under it, and add the first line
  `Implemented in #<PR>`.
- Keep the Storybook setup and its checks (`ui-storybook`, `make designer-check`)
  green.
- Never import `CustomerQuestionNotifications` in a story or a mockup, and
  never point Storybook at a daemon.

## Documentation maintenance

Update documentation in the same task when behavior, commands, prerequisites,
security boundaries, persisted state, generated artifacts, or operator
workflows change.

Keep the ownership model clear:

- `README.md` is the concise repository and product entry point.
- `docs/docs/development.mdx` is the canonical contributor guide.
- Topical files under `docs/docs/` own current product and architecture
  behavior.
- `docs/superpowers/specs/` and `docs/superpowers/plans/` preserve design and
  execution history.

Documentation changes are verified by the `docs` step of `make check`, which
runs `npm run doctor` and `npm run build` under `docs/`, or restores the last
build from the host cache when no file under `docs/` changed (see
"Documentation build cache" in `docs/docs/development.mdx`). Run those two commands
directly when iterating on a docs-only change and you do not want the rest of
`check`:

```bash
cd docs
npm run doctor
npm run build
```

Files under `docs/superpowers/specs/` and `docs/superpowers/plans/` are internal
design artifacts, not Blume product documentation. For changes limited to
those directories, do not run `npm run doctor`, `npm run build`, or the `docs`
check; inspect the Markdown and diff instead. Run the documentation gates only
when product documentation under `docs/docs/` or other Blume inputs changes.
