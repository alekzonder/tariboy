---
title: Building, testing & development
description: Canonical contributor guide for the Go control plane, React UI, Rust desktop host, documentation, and isolated end-to-end tests.
sidebar:
  label: Development
  icon: hammer
---

This is the canonical development guide for the repository. `README.md` is the
short entry point; this page owns the detailed workflow, commands, safety rules,
and documentation routing.

## Before changing code

1. Read the user request or current task as the source of truth for scope.
2. Inspect `git status` and preserve unrelated work already in the tree.
3. Read this guide and the topical documents from
   [What to read for each task](#what-to-read-for-each-task).
4. Locate the existing tests and the nearest working implementation pattern.
5. Identify whether the change affects generated output, persisted state,
   security boundaries, remote hosts, or a running daemon.
6. For behavior changes and bug fixes, reproduce the behavior and add a
   regression test before changing production code.

The root `AGENTS.md` turns this workflow into repository instructions for coding
agents. `CLAUDE.md` contains additional rationale for the live-daemon and
generated-artifact safety rules.

## Prerequisites

The control plane requires **Go 1.26**. Use the repository lockfiles for Node
and npm dependencies.

Install only the toolchains needed for the area you are changing:

- **Go control plane:** Go 1.26, Make, a C toolchain where required by the host.
- **Fast checks:** ripgrep (`rg`) for the packaging secret-scan contract in
  `make backend-check` and `make check`. Install with `apt-get install ripgrep`
  on Ubuntu or `brew install ripgrep` on macOS; the `backend-check` job of the
  pull request workflow installs it.
- **React UI:** Node.js and npm.
- **Desktop native host:** Rust (minimum package version 1.77), Cargo, the Tauri
  prerequisites, and platform build tools.
- **macOS packaging:** Apple Silicon macOS 12+, Xcode command-line tools,
  `codesign`, `hdiutil`, and the other checks reported by `make desktop-mac`.
- **Agent smoke suites:** `tmux` is checked by both `make smoke` and
  `make full-smoke`; the latter adds the interactive terminal cases.
- **Documentation:** Node.js and npm.
- **Daemon host:** `tmux`, `bash`, `python3`, `git`, `npx` (Node.js), the
  `tariboy` and `ttasks` links in `~/.local/bin`, and at least one harness.
  `GET /api/daemon/status` reports `state: error` with the missing tools; see
  [Daemon host tools](/docs/remote-hosts#daemon-host-tools).

Coding agents run shell commands directly in their tool shell, which already
has the account's profile environment. Do not wrap a command that carries text
(a commit message, a pull request body, a task comment or an artifact) in an
extra `bash -c` or `bash -lc` layer: quotes, backticks and newlines in the text
break that layer. Write the text to a file with the Write tool and pass the
file (`git commit -F`, `gh pr create --body-file`, `ttasks ... --file`), or use
a quoted heredoc at the top level of the command. Keep credentials in the
environment; never print their values.

Load the Rust environment before Cargo or desktop commands:

```bash
. "$HOME/.cargo/env"
```

Do not assume a GUI-launched macOS application inherits the interactive shell's
`PATH`; native runtime dependencies must be handled at the Desktop process
boundary.

## Runtime PATH contract

At daemon startup, Tariboy defines the account baseline by invoking the
configured shell as an interactive login shell with a fixed internal probe:

```text
$SHELL -ilc <fixed Tariboy PATH probe>
```

The probe is not constructed from user input. It has a five-second timeout,
bounded combined output, disconnected stdin, and a machine-readable delimiter
so startup messages cannot be mistaken for the result. The daemon accepts only
an absolute executable shell and a non-empty result without NUL bytes, then
sets the resolved `PATH` before initializing agent, plugin, or HTTP services.

Desktop reads the effective macOS account's configured shell and supplies it
only to the daemon child. Direct terminal and SSH launches use their inherited
`SHELL`. Desktop's bootstrap path can locate the daemon and common host tools,
but it is not the final runtime path. If shell selection or the bounded probe
fails, daemon startup remains available with its inherited `PATH` and emits a
stable warning; neither the inherited nor resolved path nor shell startup
output may be logged, audited, or included in support bundles.

After resolving the account baseline, a packaged daemon prepends its shared
runtime `bin` directory. `tmail` points to the sibling `tariboy-mail`.
Tasks and Scripts publish `ttasks` and `tscripts` through `agent_bins`.
Their targets are `<base-dir>/plugins/tasks/<version>/tariboy-tasks` and
`<base-dir>/plugins/scripts/<version>/tariboy-scripts`. A missing or
disabled module contributes no link. With `--modules=off` neither alias
is present. Fresh Desktop agents get these tools without the optional CLI
installation.

The final iteration environment preserves this precedence:

1. daemon environment, including the resolved account baseline;
2. harness-required environment;
3. explicit agent environment and resolved secrets;
4. for non-bare images, the agent bin directory prepended to the resulting
   `PATH`.

An explicit agent `PATH` therefore intentionally replaces the daemon baseline
before non-bare agent-bin prefixing. Bare images receive no agent-bin prefix
but still inherit the daemon baseline unless the agent overrides it. Harness
shell wrappers use `/bin/sh -c`, not a second login shell, so they preserve the
already-resolved environment. The runner validates the selected harness
executable against this final environment before it starts the shim.
Schema-v2 image skills add only adapter-owned launch arguments or environment
entries. They may not override `HOME`, `CODEX_HOME`, or `XDG_CONFIG_HOME`.

## Repository map

| Path | Responsibility |
| --- | --- |
| `cmd/` | Go binary entry points: daemon, CLI, shim, and store service. |
| `internal/core/` | Daemon implementation, including the APIs, persistence, loop, mail, proxy and plugin host. |
| `internal/` outside `core/` | Module implementations, SDK, shared contracts, CLI packages, test helpers and embedded store UI. |
| `ui/` | Shared React/TypeScript source and the Desktop and store UI build targets. |
| `desktop/src-tauri/` | Rust/Tauri native host, daemon lifecycle, SSH, Keychain, tunnels, support export, and packaging resources. |
| `~/github/tariboy-store/` | Separate repository containing canonical image sources and Agent Skills. |
| `scripts/` | Isolated smoke, end-to-end, packaging, and release verification. |
| `docs/docs/` | Current product, operator, architecture, and development documentation. |
| `docs/releases/` | Release notes and acceptance evidence. |
| `docs/superpowers/specs/` | Historical and active feature design decisions. |
| `docs/superpowers/plans/` | Historical and active implementation plans. |

Current product and architecture docs take precedence over historical plans.
Read a historical spec or plan when extending the feature it describes or when
the current docs link to that decision.

## What to read for each task

Always read this page first, then read every row that matches the task. You do
not need to read unrelated subsystems.

| Task area | Required reading |
| --- | --- |
| Daemon, API, persistence, lifecycle | [Architecture overview](/docs/architecture) and [State model](/docs/architecture/state-model) |
| Iteration loop, harness execution, terminal, tmux | [Iteration loop](/docs/architecture/iteration-loop) and [Shim](/docs/architecture/shim) |
| Mail, letters, delivery, events | [Mailbox](/docs/architecture/messaging) and [Mail reference](/docs/reference/mail) |
| AI proxy, usage, budgets, pricing, audit | [AI proxy and audit](/docs/architecture/ai-proxy) and [Security and controls](/docs/security-controls) |
| React UI and frontend behavior | [Web UI architecture](/docs/architecture/web-ui) |
| Desktop native host, SSH, Keychain, tunnels, packaging | [Remote hosts](/docs/remote-hosts), [Security and controls](/docs/security-controls), and this guide |
| Images and groups | [Images](/docs/images) and [Images and groups](/docs/images-and-groups) |
| Plugins and agent tools | [Plugins](/docs/plugins) and [Binaries](/docs/binaries) |
| Modules and the module API | [Core and modules](/docs/architecture/modules) and [Plugins](/docs/plugins) |
| Release, support, diagnostics | [Support](/docs/support), [Security and controls](/docs/security-controls), and `docs/internal-alpha-release-runbook.md` |
| HTTP commands, response types, OpenAPI, generated UI types | [Command registry](/docs/architecture#command-registry), [API layer](/docs/architecture/web-ui#api-layer), and [API types](/docs/architecture/web-ui#api-types) |

If behavior crosses rows, follow all matching routes. For example, a terminal
change in the Desktop app requires the loop/shim, Web UI, and Desktop/SSH rows.

## Build and verification matrix

Use the smallest fast entry point that covers the change; the aggregate and
heavy targets compose them:

```bash
make backend-check   # Go and smoke contracts
make frontend-check  # UI and documentation
make check           # both fast checks
make full-check      # heavy, tens of minutes, includes check
```

Run `make backend-check` for backend-only changes and `make frontend-check` for
frontend- or documentation-only changes. Run `make check` for mixed changes or
when ownership is unclear. The backend target runs `fmt-check`, `vet`,
`staticcheck`, `gocyclo`, `gocognit`, `test`, `tbox-check`, Go unit tests, `desktop-rust-check` and
smoke contracts. Its
`test` and `tariboy-tasks-e2e` steps also check the HTTP API against the
committed OpenAPI snapshot; see [Go control plane and plugins](#go-control-plane-and-plugins). The
frontend target runs the UI format check, the generated API types check, UI
typecheck, lint with the complexity and size thresholds, the unused-code check, unit tests,
which fail when Vitest finishes fewer test files than it found, the Storybook build (`ui-storybook`), branding, the bundle budget, and the documentation checks. The documentation
step restores the last build from a host cache when no input of the site
changed; see [Documentation build cache](#documentation-build-cache). Before checking, `backend-check` runs `go mod download`
for the module, for `tools.mod` and for the `tbox/` module. `frontend-check` uses
`scripts/npm-ci-locked.sh` for locked installs under `ui/`, `ui/tools/api-types/`
and `docs/`.
They do not write into
`bin/` or dirty `git status`. Each step reports its result and duration as it
finishes.
Successful check-step output is suppressed; failed steps print their command
and complete diagnostics, and every run ends with a compact summary.

`make full-check` is the full set of checks that run unattended on a developer
machine, not every check in the repository. It runs `check`, then `build`, the
five core E2E scripts, `full-smoke`, the two Playwright browser suites, and one
desktop step for the host: `desktop-e2e` on Linux x86_64, `desktop` plus
`desktop-smoke` on macOS arm64, and the version and lock gates alone elsewhere.

After dependency preparation succeeds, the check steps do not stop at the
first failure. Each step is timed and recorded, and the run ends with a summary
table naming every step that failed, so one aggregate pass surfaces gofmt drift
and a UI type error together.

### Pull request CI

The workflow `.github/workflows/pull-request.yml` runs for every pull request
and for every push to `main`. It does not run `make check` as one job. It runs
the two groups of `make check` as two jobs in parallel:

| Job | Installs | Runs |
| --- | --- | --- |
| `backend-check` | Go from `go.mod`, a stub `codex` harness, the apt packages for `ripgrep` and the Tauri crate | `make backend-check` |
| `frontend-check` | Node.js 22 with the npm cache of `ui/` and `docs/` | `make frontend-check` |

The steps of each job are the steps of the Makefile target, so the two jobs
together run every step of `make check`. A test in `scripts/pr_workflow_test.go`
fails when the jobs and the `run_group` entries of the `check` recipe differ.
To make the checks required on `main`, mark both job names, `backend-check` and
`frontend-check`, as required status checks.

The `backend-check` job uses three caches:

- **apt packages.** `awalsh128/cache-apt-pkgs-action` restores the package
  files on a cache hit. On a miss, it installs the packages and saves the
  cache. The job runs `sudo apt-get update` in a step before it, about five
  seconds: the package index of a runner image goes stale between image
  releases, a clean install from a stale index fails with `404`, and the
  action saves that empty result as the cache, so `desktop-rust-check` fails
  in `pkg-config` on every later run. `TestPullRequestsRunCheckGroupsAsParallelCachedJobs`
  allows this one `apt-get` step and rejects any other. To rebuild the cache,
  increase its `version` input.
- **cargo.** `actions/cache` keeps the `desktop-rust-check` target directory
  (`~/.cache/tariboy/desktop-check-target`, the default of
  `TARIBOY_CARGO_CHECK_DIR`) and the cargo registry and git caches. The key
  contains the Rust version of the runner and the hash of
  `desktop/src-tauri/Cargo.lock`. When the lockfile changes, the job restores
  the newest cache of the same Rust version and cargo compiles only the changed
  crates. A new Rust version on the runner starts with an empty cache.
- **staticcheck.** `actions/cache` keeps `~/.cache/staticcheck`. `setup-go`
  caches only the Go build and module caches, so without this cache
  `staticcheck` analyzes the standard library and every dependency on each
  run. The key contains the hash of `go.mod`, `go.sum`, `tools.mod` and
  `tools.sum`. When one of them changes, the job restores the newest
  staticcheck cache. staticcheck checks the inputs of each cached entry, so an
  old entry is never used for changed code.

A pull request run can restore caches of its own branch and of `main`. The run
on each push to `main` saves the caches that new pull requests use. A cache
miss or a failed restore does not fail the job: it installs and compiles
everything, as without a cache.

### Checks on a shared host

Several agents can run `make check` on one host at the same time, and together
they can use all memory and disk. The fast checks therefore limit themselves:

- **Check slot.** A top-level `check`, `backend-check` or `frontend-check` run
  first takes a host-wide lock on `/tmp/tariboy-check.lock` with `flock`. Every
  worktree shares that path, so only one check runs at a time. A second run
  prints `waiting for a check slot (/tmp/tariboy-check.lock)` and starts when
  the first run ends. The wait has a limit of one hour. After that, the run
  fails with `no check slot after 3600s` and does not run its steps. A killed
  run frees its slot. `TARIBOY_CHECK_SLOTS=N` allows N runs at a time,
  `TARIBOY_CHECK_LOCK` changes the lock path and `TARIBOY_CHECK_LOCK_TIMEOUT`
  changes the limit in seconds. A host without `flock`, such as macOS, prints
  `check slot: flock not found, running without a host lock` and runs anyway.
  An agent that runs `make check` with a tool timeout must run it in the
  background, because the wait counts against that timeout.
- **Parallelism.** When `TARIBOY_AGENT` is set, as it is in every agent
  session, `CHECK_JOBS` defaults to 2. `CHECK_JOBS=N` adds `-p=N` to
  `GOFLAGS`, unless `GOFLAGS` already sets `-p`, sets the vitest worker count
  through `TARIBOY_VITEST_MAX_WORKERS`, and passes `--jobs N` to
  `desktop-rust-check`. Without `TARIBOY_AGENT` or `CHECK_JOBS`, nothing
  changes. Set `CHECK_JOBS=N` yourself to override the default. Vitest uses
  at least two workers. If `TARIBOY_VITEST_MAX_WORKERS` is a number below 2,
  Vitest uses two workers and prints
  `ui-test: TARIBOY_VITEST_MAX_WORKERS=N is below 2; using 2 workers, ...` on
  stderr. One `vmThreads` worker runs all test files in one VM context, and
  the run fails. An empty value or a value that is not a number gives four
  workers.
- **Memory gate.** With two workers, `ui-test` uses about 1.4 GB of memory at
  its peak. Before
  that step, `frontend-check` runs `scripts/ui-test-memory-gate.sh`. The
  script reads `MemAvailable` from `/proc/meminfo`. If the value is 1700 MB
  or more, the script prints nothing and `ui-test` starts at once. If the
  value is lower, the script prints
  `memory gate: waiting for MemAvailable >= 1700 MB before ui-test (now N MB, limit 600s)`
  and reads the value again every 5 seconds. It prints a progress line once
  a minute. When the value reaches the threshold, it prints a line with the
  wait time and `ui-test` starts. After 600 seconds the script stops waiting.
  It prints `... is still below 1700 MB after 600s; running ui-test anyway`
  and `ui-test` runs. The step is never skipped: if memory then runs out,
  `ui-test` fails with its diagnostics, and the warning line above it gives
  the cause. `TARIBOY_UI_TEST_MIN_MEM_MB` changes the threshold in MB, and
  `0` turns the wait off. `TARIBOY_UI_TEST_MEM_WAIT_TIMEOUT` changes the
  limit in seconds. A host without `MemAvailable` in `/proc/meminfo`, such
  as macOS, prints one line, `... has no MemAvailable, not waiting for
  memory`, and does not wait. The wait happens while the run holds the check
  slot, so other runs wait for the slot for that time too. A direct
  `cd ui && npm test` does not wait.
- **Temporary files.** A top-level run creates `$TMPDIR/tbc.XXXXXX` (or
  `/tmp/tbc.XXXXXX`) and gives every step `TMPDIR=<run dir>/t`. Test homes,
  `t.TempDir()` directories, Go build files and npm temporary files go there,
  and the run removes the directory when it ends. Each run writes its process
  ID to `<run dir>/pid`. A run that was killed cannot remove its directory, so
  the next run removes every `tbc.*` directory whose process is gone. Files of
  commands outside the fast checks, such as a direct `go test`, are not
  covered. The `internal/core/plugins` tests keep `TMPDIR=/tmp`: their socket paths
  are too long for the run directory.

`frontend-check`, `check`, and `full-check` reuse dependencies when a saved
SHA-256 fingerprint matches `package.json`, `package-lock.json`, and the Node.js
and npm versions. A fingerprint identifies those inputs by their contents.
Missing or changed fingerprints trigger `npm ci --no-audit --no-fund`.
The script saves the fingerprint inside `node_modules` only after installation
succeeds. Checks still run on every invocation.

Use `TARIBOY_NPM_CI_FORCE=1 make check` to force both installs. Use this after
manual changes inside `node_modules` or changes to npm configuration, such as
`.npmrc` or install flags. Those changes are outside the fingerprint.
Deleting `node_modules` also forces installation on the next run.

Four scripts stay outside `full-check` deliberately and are run by hand:
`scripts/product-alpha-e2e.sh` and `scripts/remote-provision-smoke.sh` require a
disposable SSH host (the first also requires explicit consent to destroying its
data), `scripts/check-alpha-artifacts.sh` is a release gate that takes a
release directory as its argument, and
`scripts/desktop-build-script-relocation-check.sh` checks the desktop build
script against a shared cache; see [Rust desktop host](#rust-desktop-host). The Rust host tests and clippy are outside
both targets as well; see [Rust desktop host](#rust-desktop-host).

The individual targets remain callable on their own, so running `make vet` or
`make e2e` while iterating is still legitimate. Use the smallest relevant
check, `make check` for mixed changes, and `make full-check` when the diff
reaches e2e, packaging, or desktop behavior.

## Cleaning the working tree

`make clean` runs `git clean -dfx`. It permanently removes every ignored and
non-ignored untracked file and directory in the repository, including build
output, caches, dependency directories, and other local-only files. It leaves
tracked files and tracked edits unchanged. Git's single-force protection also
leaves nested repositories and worktrees intact.

Preview the exact paths before deleting them when the working tree may contain
local files you still need:

```bash
git clean -ndx
```

### Go control plane and plugins

`make backend-check` covers this subsystem with `fmt-check`, `vet`,
`staticcheck`, `gocyclo`, `gocognit`, and `test`. To run one of them from the
repository root while iterating:

```bash
make vet
make staticcheck
make gocyclo
make gocognit
make test
make fmt-check
```

Those targets enumerate the module's packages and exclude `node_modules`; a Go
fixture embedded in an npm dependency is not Tariboy source and must not extend
the Go quality gate.

The versions of `staticcheck`, `gocyclo` and `gocognit` are pinned in `tools.mod` and
`tools.sum` at the repository root. This separate module file keeps the
dependencies of the linters out of `go.mod`. The targets run each tool with
`go tool -modfile=tools.mod NAME`, so you do not install anything into
`$GOPATH/bin`. To move a tool to a new version, run
`go get -modfile=tools.mod -tool PACKAGE@VERSION` and commit both files.

`make staticcheck` runs the default checks plus `ST1005`, as `staticcheck.conf`
sets, with `-tags=tmux`. Fix a new finding in the same change. If a finding
depends on separate work, disable only that check in `staticcheck.conf` with a
comment that names the task.

`make gocyclo` fails when a non-test function has a cyclomatic complexity
over `GOCYCLO_OVER` in the `Makefile`, which is 25. Split a function that goes
over the limit. Do not raise it. Test files are not measured.
`make gocyclo-report` prints the 30 most complex functions and the average,
and it never fails.

`make gocognit` fails when a non-test function has a cognitive complexity
over `GOCOGNIT_OVER` in the `Makefile`, which is 65. Cognitive complexity is
a score that also counts how deep `if`, `for` and `switch` statements are
nested. The limit is the current maximum. Do not raise it. Split a function
that goes over the limit. When a change simplifies the most complex function,
lower the limit in the same change. Test files, `node_modules` and hidden
directories such as `.worktrees` are not measured. `make gocognit-report`
prints the 30 most complex functions and the average, and it never fails.

`make fmt` is not a check: it rewrites files, in the root module and in
`tbox/`. Only `fmt-check` and `tbox-fmt-check` are part of `backend-check`;
run `make fmt` yourself when either reports drift.

`make build` produces all fourteen binaries, the core modules included. It is not
part of `check`, which writes nothing into `bin/`, and it is the first build
step of `full-check`. `make build-core` builds only the core: `tariboyd`,
`tariboy`, `tariboy-shim` and `tariboy-mail`; see [Modules](#modules).
Optional external plugins have their own build under `plugins/`. Canonical
image sources, Agent Skills, and their static prompts are maintained in the
separate `tariboy-store` repository rather than embedded in the binaries.
`desktop-binaries` compiles only the binary set of the native Desktop package
into `desktop/src-tauri/resources/bin/`: `darwin-arm64` on a Darwin arm64 host,
`linux-x86_64` on a Linux x86_64 host. It does not build an agent image. SSH
servers download their binaries from the release. `server-archives`
cross-compiles one archive for each server platform into
`dist/server-archives/<version>/`:
`tariboy_<version>_linux-x86_64.tar.gz`,
`tariboy_<version>_linux-aarch64.tar.gz` and
`tariboy_<version>_darwin-arm64.tar.gz`. Each archive holds the thirteen
binaries of the Desktop set (`DESKTOP_BINARIES`: every binary of `make build`
except `tariboy-store`, including `tbox`, `tariboy-module-scripts`,
`tariboy-scripts`, `tariboy-module-tasks`, `tariboy-tasks`,
`tariboy-module-assessments`, `tariboy-module-stores` and `tariboy-module-compose`),
`VERSION`, `SHA256SUMS` and `remote-install.sh` at its root. Both
targets build `tbox` from inside `tbox/` and the other binaries from the root
module. The release packager copies the archives into the release.
`make install` copies all fourteen programs directly to `$HOME/.local/bin`
and creates the three aliases below. It stops on the first copy error
and leaves files already copied in place. Unit tests need no installation.

The Tasks mode E2E inside `backend-check` builds twelve programs in temporary
directories, including all six modules and the Tasks and Scripts clients.
It checks that runtime `bin/ttasks` selects the versioned Tasks client. The Tasks,
workflow and Compose suites wait with a deadline for a successful Tasks
read before using the module, including after a workflow restart and on
Compose's second daemon. Workflow assertions read the isolated
`plugins/tasks/workdir/tasks.db`. The Tasks mode E2E also
tests `tscripts` on the isolated agent: `run`, `logs`, `schedule` with the
quiet exit `111`, `rerun`, `cancel`, `rm`, the refusal of
`schedule --quiet-exit`, and that the runtime `bin/tscripts` link points to
the `scripts` module's own program.

`make server-install` builds all fourteen programs, including `tariboy-store`,
stages and verifies their checksums, publishes a versioned release under
`$HOME/.local/lib/tariboy/<version>`, and transactionally switches the matching
twelve `$HOME/.local/bin` links. `ttasks`, `tmail` and `tscripts` are additional
aliases for `tariboy-tasks`, `tariboy-mail` and `tariboy-scripts`; `tbox` has
no alias. The daemon finds all six modules beside `tariboyd`.
Only `tariboy-plugin-telegram` has a managed link among them. The installer does not start or restart the daemon.
`scripts/server-install-contract-test.sh` runs `make install` and
`make server-install` with a fake `go` in a temporary `HOME` and checks every
link, `tbox` included.

For Native Tasks changes, run `go test ./internal/modules/tasks/...` to cover
the module, task service, workflow image store and CLI. Also check the
operator routes and OpenAPI under `internal/core/commands` and the agent command
contracts in the separate `tariboy-store` repository's `make check`. See
[The tasks module](#the-tasks-module).
Changes to queue-trigger delivery also exercise address delivery and daemon recovery; Compose
changes exercise `internal/compose`. The isolated Tasks mode path is
`scripts/tariboy-tasks-e2e.sh`, which runs inside `backend-check`.

The isolated Compose path is `scripts/compose-e2e.sh` with its fixture under
`scripts/testdata/compose-e2e/`. It is included by `make full-check` and runs
alone with `make compose-e2e`. It applies a version 2 file with every section
to a daemon of its own: `validate`, `up --dry-run`, `up`, a second `up`, an
update, a Store that is not available, a `tariboy` range that the daemon does
not satisfy, and `pack` with `unpack` on a second daemon. At the end, it
searches every CLI output and the archive for the test secret values. The two
git Stores are local bare repositories. The script maps their `https` URLs to
the repositories with `url.insteadOf` in its own `GIT_CONFIG_GLOBAL`, so the
script needs no network. The agents of the file keep `loop.enabled: false`,
so the script needs no harness. Keep the current behavior documented in
[Compose](/docs/binaries/compose).

The HTTP API contract is checked inside `backend-check`; see
[Command registry](/docs/architecture#command-registry) for the rules. The
`test` step fails for a new HTTP command without a result schema, for a
response that does not match its schema, and for a spec change without an
updated snapshot. The `tariboy-tasks-e2e` step fails when the isolated daemon
serves a spec other than the snapshot or answers a typed `GET` route outside
its schema. The snapshot is `internal/core/commands/testdata/openapi.json`. A change
to a command's arguments, summary, route or result type changes the spec, so
update the snapshot in the same change:

```bash
go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi
```

Give every new HTTP command a typed result: a named struct, or a slice of
one, declared with `registry.WithResult`. A handler never returns
`map[string]any`; `TestHTTPCommandsDeclareResultSchema` and
`TestCommandsReturnNoRawMaps` fail otherwise. Add a call for the new operation
to `TestTypedResponsesMatchOpenAPI`: a domain registers its calls in
`typedCallSets` from an `init` function in its own test file. Before you
change a handler's result type, pin its JSON in the domain's golden test (for
example `daemon_golden_test.go`) on the unchanged handler, and keep that
golden file unchanged through the change.

The UI does not declare response types by hand. `ui/src/lib/api-types.generated.ts`
is generated from the snapshot and committed. After you update the snapshot,
regenerate the file and commit both in the same change:

```bash
cd ui
npm run api-types
```

The command reads the snapshot from the repository and needs no running
daemon. The `ui-api-types` step of `make frontend-check` runs
`npm run api-types:check`. It generates the file again in a temporary
directory and compares it with the committed file. When they differ, the step
fails, prints the diff and the command above, and changes no file. Fix the UI
code that the new types break: `npx tsc -b` names every place. See
[API types](/docs/architecture/web-ui#api-types) for how the UI uses the file.

The generator, `openapi-typescript`, runs from its own package in
`ui/tools/api-types/` with its own lock file. It needs the TypeScript 5
compiler API, and `ui/` uses TypeScript 7, so the two cannot share one
`package.json`. `frontend-check` installs the package with
`scripts/npm-ci-locked.sh` like `ui/` and `docs/`.

#### Changing an API response end to end

One pull request carries an API change from the Go type to the UI. For
example, to add a field to an agent response:

1. Add the field to the result struct in the domain's `*_types.go` file under
   `internal/core/commands`. If the change replaces the result type, first pin the
   current JSON in the domain's golden test, as described above.
2. Update the snapshot:
   `go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi`.
3. Regenerate the UI types: `cd ui && npm run api-types`.
4. Run `npx tsc -b` in `ui/` and fix every place it names. Add the new field
   to the factory in `ui/src/test/fixtures/apiFixtures.ts`, so test data stays
   a complete response.
5. Use the field in the UI through the domain module's re-exported type.
6. Run `make check`.
7. Commit the Go change, `internal/core/commands/testdata/openapi.json`,
   `ui/src/lib/api-types.generated.ts`, and the UI change together.

When you rebase such a branch and the snapshot or the generated file
conflicts, resolve the conflicts in the code, then run steps 2 and 3 again
instead of merging the generated lines.

#### Shared Compose contracts

Compose parses workflow files, plans queue changes from supplied state and
verifies workflow archives locally without calling a module. Keep these
contracts shared with the code that applies the changes.

- `internal/taskproto` defines the queue, pool, binding, trigger, environment
  and secret metadata types and `CustomerAgentPoolEnv`. Tasks aliases the
  types. Secret metadata carries only `key` and `updated_at`.
- `internal/workflowproto/workflowfile` owns strict YAML parsing, name
  checks, validation and limits. Tasks, Compose and the Store inventory
  import it directly. The offline
  `workflow version get` and `workflow version update` commands in
  `internal/core/commands/workflow_version.go` use the shared parser's
  `DefaultFilename` and the YAML field editor in `internal/imagefile`.
- `internal/workflowproto/workflowarchive` reads and writes portable archives,
  checks paths, executable flags, source limits and the digest, and handles
  tag references through `refstore`. `VerifyArchive` removes its staging
  directory on success and failure. `internal/modules/tasks/workflowimage`
  owns locking, publication and rollback. A missing tag allows a digest
  lookup. A malformed tag fails the lookup.

In `internal/modules/tasks`, the module root owns the script protocol,
execution and supervision. The `tasks` subpackage owns the workflow engine,
run records, queue secrets and run log route. The `taskcli` subpackage
implements `ttasks advance` and the workflow commands. Changes can also
reach `internal/compose` for queue bindings. Focused tests
live in those packages. The isolated product path is
`scripts/workflow-e2e.sh` with its fixture under
`scripts/testdata/workflow-e2e/`; it is included by `make full-check` and runs
alone with `make workflow-e2e`. Keep the current behavior documented in
[Task workflows](/docs/task-workflows) and
[Workflow images](/docs/workflow-images).

Run `go test -race -p 1 -count=1 ./internal/core/daemon -run TestWorkflowHandoff`
for isolated daemon starts with real recorder children. The tests use
Python 3 scripts and barriers to cover live handoff, exit and timeout while
down, a failed completion across another restart, late cancellation, unbind,
secret rotation, legacy recovery and a plain stop. The workflow E2E uses
a plain stop and start for its interruption case. Keep `--workflow-recorder` dispatch
in `cmd/tariboy-module-tasks` before ordinary parsing. `tariboyd` accepts
flags only and exits 2 on extra positional arguments. See
[Workflow script handoff](/docs/architecture/modules#workflow-script-handoff).

### Modules

Protocol 2 modules are described in [Core and
modules](/docs/architecture/modules). Five shipped modules live under
`internal/modules/<name>/` with entry points in `cmd/tariboy-module-<name>/`.
Telegram lives in `internal/telegramplugin` with its entry point in
`cmd/tariboy-plugin-telegram/`. The shared protocol types live in
`internal/modproto` and the module SDK in `internal/modkit`.
The daemon implements the host in `internal/core/plugins`, the gateway in
`internal/core/gateway`, the module API in `internal/core/moduleapi` and
the event log in `internal/core/modevents`.

- **Core build.** `make build-core` builds `tariboyd`, `tariboy`,
  `tariboy-shim` and `tariboy-mail` without any module process.
  Use a fresh directory, for example
  `core_bin=$(mktemp -d)` then `make BINDIR="$core_bin" build-core`.
  A build leaves unrelated files in place. Test a full bundle with
  `--modules=off` separately. In both cases agents, mail and iterations run
  without Tasks, Scripts, Assessments or Stores. Image builds with `--path`
  need no module.
- **Production dependencies.** Run `go test ./cmd/tariboyd ./cmd/tariboy-module-scripts`
  to check both directions with `go list -deps`. Within this repository,
  `tariboyd` and every package in `internal/core` can depend only on core
  and the [shared packages](/architecture/modules#go-package-boundary).
  None of the six module executables can depend on core, even indirectly.
  Test-only imports are exempt.
- **Import guard.** `TestModuleImportsStayInTheAllowList` recursively checks
  non-test Go files in `internal/modules`, `internal/telegramplugin` and `internal/modkit`. Allowed
  repository imports are `internal/modproto`, `internal/modkit`,
  `internal/scriptproto`, `internal/storeproto`, `internal/taskproto`, `internal/telegramproto`,
  `internal/workflowproto/workflowfile`, `internal/workflowproto/workflowarchive`,
  `internal/apischema`, `internal/migrate`, `internal/version` and packages
  under `internal/modules/`. Tasks, Stores and Compose keep their implementations
  private. Compose also uses `internal/composefile`, `internal/imageref`,
  `internal/teamportable` and the YAML library. Only Stores can also import `internal/stores` and
  `internal/imageportable`.
- **Module tests.** `go test ./internal/modules/... ./internal/modkit
  ./internal/core/gateway ./internal/core/moduleapi ./internal/core/modevents
  ./internal/core/plugins` covers the module side, the gateway and the host. The
  daemon tests in `internal/core/daemon` (`scripts_module_test.go`,
  `script_handoff_test.go`) run the real module binary against an isolated
  daemon.
- **Rebuilt module, same version.** An installed version directory never
  changes. A different Scripts build can log `already exists with different bytes`
  and continue with the installed copy. For Tasks, Assessments, Stores, Compose and Telegram the host
  compares the installed files with the programs beside the daemon on
  every launch and refuses to start the module on a mismatch. Test a
  rebuild of these modules in an empty, isolated installation. See
  [Core modules at daemon start](/docs/architecture/modules#core-modules-at-daemon-start).
- **Module API snapshot.** `internal/core/moduleapi/testdata/openapi.json` is the
  contract of `/api/module/v1/`. After changing a module API route, run
  `go test ./internal/core/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi`
  and commit the result in the same pull request. For operation writes,
  Store workflow sources, [runnable image transfers](/architecture/modules#runnable-image-transfers)
  and [Stores callbacks](/architecture/modules#stores-build-and-removal-callbacks),
  check that only this snapshot grows. The operator and Tasks service
  snapshots, command reference and generated UI types stay unchanged.
- **Module operation leases.** Use `(*modkit.Client).OpenOperation` on the
  configured core socket with the module's lifetime context. Defer `lease.Close()`
  immediately, including on paths that can panic. Monitor `lease.Done()`
  during the build and use `Append` and `Finish` with independent contexts.
  Only the `Finish` reply confirms the recorded outcome. Release any
  transaction or writer connection before a call. See
  [Workflow build operations](/docs/architecture/modules#workflow-build-operations).
  Run `go test ./internal/core/daemon -run TestModuleOperation` for the
  bundled fake module, operator reads and both shutdown paths.
- **Store workflow sources.** Use `(*modkit.Client).OpenWorkflowSource`,
  defer `Close` immediately and call `Check` after capture, before any
  publication or validation reply. Keep these calls outside transactions
  and release the SQLite writer first. See
  [Store workflow sources](/docs/architecture/modules#store-workflow-sources).
- **Module command goldens.** The `scripts` module pins its command contract
  and answers in `internal/modules/scripts/testdata/commands_contract.golden.json`
  and `commands_responses.golden.json`. Regenerate them with
  `go test ./internal/modules/scripts -update-golden`.
- **Operator OpenAPI and command reference.** The operator OpenAPI snapshot
  `internal/core/commands/testdata/openapi.json` and the generated
  `docs/docs/reference/commands.md` include the commands of the core modules,
  registered as the gateway registers them (`defaultRegistry` in
  `internal/core/commands`). A change to a core module's command therefore also
  needs `-update-openapi`, `cd ui && npm run api-types`, and
  `go test ./cmd/tariboy -run TestCommandsDocMatchesHelpJSON -update`. Typed
  calls of a core module's commands go into `typedModuleCallSets`.

#### The Stores module

`cmd/tariboy-module-stores` runs the [catalog and scheduler](/architecture/modules#the-stores-module).
The host and CLI use `internal/core/plugins/stores-manifest.json` with the build
version. After changing the declaration, regenerate it with
`go test ./internal/modules/stores -run TestStoresManifestHostContract -update-stores-manifest`
and review the diff. Keep the seven Store commands in the operator snapshot.
The three image archive routes use raw bodies outside that snapshot.

The core opens sources through `internal/core/storesource`. Keep the connection
open through publication and check the source after waiting for the image
name lock. Tasks continues to use the workflow source API above.

#### The Compose module

`cmd/tariboy-module-compose` runs the [team and onboarding handlers](/architecture/modules#the-compose-module).
After editing their declarations, update the pinned host manifest with
`go test ./internal/modules/compose -run TestComposeManifestHostContract -update-compose-manifest`.
Review its diff before regenerating the operator contract. Local Compose verbs
remain in the CLI and share only file types and validation with team import.

#### The assessments module

`cmd/tariboy-module-assessments` starts the
[Assessments module](/architecture/modules#the-assessments-module).
`internal/modules/assessments/commands.go` declares the four operator GETs
with `modkit.WithResult`. The `assessment` subpackage owns the private
SQLite schema and latest-record selection. The `metrics` subpackage uses
the same selection for quality. Keep core, Tasks and Assessments test
databases separate and release SQL connections before any remote call.

The host embeds `internal/core/plugins/assessments-manifest.json` and fills in
the version at runtime. After a declaration change, regenerate the file,
inspect the diff and verify it against the handlers.

```bash
go test ./internal/modules/assessments -run TestAssessmentsManifestHostContract -update-assessments-manifest
go test ./internal/modules/assessments/...
go test ./internal/core/{commands,daemon,gateway,plugins} ./cmd/tariboy -run 'Assessment|Metrics|OpenAPI|ModuleCommands'
```

`cmd/tariboy` registers the module statically with `cli.RegisterModule`
and skips its installed manifest during discovery. This keeps help available
before installation. The two `assessment` reads are `cli_hidden` because
`internal/assessmentcli` handles agent and operator mode directly. The same
package supplies `DecorateMetricsCLI` for local table and JSON output.

#### The tasks module

The 58 task commands, five workflow image commands, two raw workflow
archive routes, the task event stream `GET /api/tasks/ws` and
the agent tool routes `POST /tools/tasks/{action}` and `POST /tools/goal/set`
are defined in
`internal/modules/tasks`. The gateway forwards them to the
[supervised Tasks module](/docs/architecture/modules#the-tasks-module).

- **Trusted manifest.** The host reads a compiled copy of
  `internal/core/plugins/tasks-manifest.json` to declare Tasks even when an
  installed provider cannot start. It supplies the current version for the
  empty version in the file. A version bump alone needs no regeneration.
  If `ProcessManifest` changes, regenerate the
  file from the module, review the diff and verify parity.

  ```bash
  go test ./internal/modules/tasks -run TasksManifestHostContract -update-tasks-manifest
  go test ./internal/modules/tasks -run TasksManifestHostContract
  ```

- **CLI.** `cmd/tariboy-tasks` and `cmd/tariboy` pass `cli.ModuleHost` to
  `taskcli.Runner` in `internal/modules/tasks/taskcli`. The host supplies
  socket resolution, transport and the command registry. The runner selects
  the mode and exposes operator commands from the `tasks.*` subset of
  `tasksmodule.Commands`. Dynamic discovery skips these static registrations.
  `ttasks` handles help and version locally. A nonempty `TARIBOY_TOOLS_SOCKET`
  selects the agent socket even if it is unreachable. `tariboy tasks`
  resolves paths before help and always uses the operator socket for calls.
- **SDK.** Tasks, Scripts, Assessments and Stores share the time and SQLite helpers in
  `internal/modkit/db.go`. Use `IsUniqueViolation` for wrapped UNIQUE and
  PRIMARY KEY errors and `WarnCleanup` for unexpected cleanup errors.
- **Runtime.** `cmd/tariboy-module-tasks` uses `tasksmodule.NewProcess`.
  Hold the SDK lock from before opening `tasks.db` until after close.
  Verify the installation and reconcile pool references before composing
  the runtime. Pass absolute `BaseDir` and `WorkflowsDir` in `RuntimeConfig`.
  `OpenModule` shares one workflow image store across handlers, iteration
  preparation and scripts. `Bind` uses one authenticated client for tag
  following, orphan cleanup, registry reads,
  [workflow environments](/docs/architecture/modules#workflow-environments)
  and [redelivery audit](/docs/architecture/modules#goal-redelivery-audit).
  `StartWorkers` starts workers under the child lifetime.
- **Private database.** Use `taskstest.Open(t)` from
  `internal/modules/tasks/taskstest` for Tasks tables. Use a separate
  `storetest` database for core tables. After an intentional schema change,
  run `go test ./internal/modules/tasks -run '^TestDatabaseSchema$' -update-database-schema`
  and review the private schema diff.
- **Recovery tests.** Verify [Goal ownership](/docs/architecture/modules#private-goal-recovery),
  cursors and crash behavior with
  `go test -race -p 1 -count=3 ./internal/modules/tasks/... -run 'PrivateGoal|GoalOwner|GoalConfig|GoalRecovery|IterationRecovery'`.
  In `internal/core/daemon`, `tasksModuleBinaries(t)` builds the shipped child and
  client together, with race instrumentation under `go test -race`. Start
  with an empty installation and reopen the same database. Keep
  [health, first attempt and admission](/docs/architecture/modules#supervised-tasks-startup)
  separate. Test with
  `go test -count=1 ./internal/core/{daemon,plugins,gateway,moduleapi} ./internal/modkit ./internal/modules/tasks/... -run 'TasksStartup|Registration|WorkflowHandoff|ListenerFailure'`.
- **Workflow images.** The module declares the five commands in
  `workflow_image.go` and serves archives in `workflow_archive.go`.
  The static CLI registration applies `DecorateWorkflowCLI` for
  absolute paths, validation exit codes and build log following or detach.
  The host assigns the seven rules from
  `plugins.TasksOperatorDeadlines()`. Test fixtures that activate the
  gateway directly use the same helper. Keep these
  [exceptions](/docs/architecture/modules#timeouts-and-errors) out of
  serialized manifests.
  `TestWorkflowImageGateway` in `internal/core/daemon` checks transfer between
  daemons, repeat import and queues following `latest` on both hosts.
  `TestCreateTaskFollowsTheBoundTag` in `internal/modules/tasks/tasks` checks that existing
  tasks keep their digest while new tasks pin the new one.
- **A new task command.** Add it with `taskRoute` in
  `internal/modules/tasks/commands.go`, name its result type in the
  `taskResultTypes` table (`taskRoute` panics without one), and set a body
  limit with `withMaxBody` when it needs one other than 1 MiB. The service
  method it calls goes into the `Control` interface in `module.go`. The command
  is part of the operator OpenAPI spec, so update the snapshot with
  `go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi`,
  regenerate the UI types with `cd ui && npm run api-types`, and add a typed
  call to `tasksTypedCalls` in `internal/core/commands/tasks_openapi_test.go`.
  `internal/modules/tasks/manifest_test.go` pins the number of commands and
  the group summaries.
- **Private service routes.** Declare them with `modkit.ServiceOf` in
  `internal/modules/tasks/services.go` using the request and result types
  in `internal/taskproto`. Regenerate the dedicated snapshot
  `internal/modules/tasks/testdata/services.openapi.json` with
  `go test ./internal/modules/tasks -run TestServiceOpenAPISnapshot -update-service-openapi`.
  The operator and module-to-core OpenAPI contracts cover their own
  routes. See [Service routes](/docs/architecture/modules#service-routes).
- **Tests through the gateway.** The task command tests in `internal/core/commands`
  call the module over HTTP as a client does: `tasksServer(t, control, ...)`
  in `tasks_module_test.go` returns an `api.Server` whose gateway serves the
  module in process, `tasksHTTPServer` puts it behind an `httptest` server,
  `withTaskUsage(st)` supplies the AI usage of `tasks.activity`, and
  `taskCaller` calls a command by its path. The daemon tests in
  `internal/core/daemon/tasks_module_test.go` run the module on its real socket.
- **The mail of Tasks in tests.** Tasks reaches the core's mail only through
  the `tasks.Mailroom` interface (send, close, read, the queue addresses and
  the mail position), which `modkit.Core` satisfies. The test harness
  `internal/testutil/moduleapitest` serves the real module API handlers with
  a real store and mail service on a unix socket under `testutil.ShortDir`:
  `moduleapitest.NewCore(t, st, mail, moduleapitest.TasksIdentity())` returns
  a `modkit.Core` with a token of the tasks module's identity, which
  `TestTasksIdentityMatchesManifest` keeps equal to the manifest. Use it
  wherever the module API path matters. The service classifies wrapped mail
  errors by their `CoreUnreachable` and `CoreMessage` methods in
  `internal/modules/tasks/tasks/mailroom.go`.
- **Close intents.** A task transaction never calls the core: the core writes
  letters on the one write connection. A close of letters that belongs to a
  task write is an intent row in `task_mail_close_outbox`, written in the same
  transaction (`enqueueMailCloseTx`). A close that names letters by id runs
  right after the commit, in the command (`withEagerCloses`,
  `runEagerCloses`), all of them within `EagerCloseTimeout` (5 seconds); any
  other close, and a by-id close that failed or ran out of that time there,
  is run by the notification worker. A close is idempotent, so running a row
  twice is harmless. The iteration-end and stale-notice closes are direct
  calls made outside any transaction. An iteration-end close that fails
  leaves an intent for the worker, and the rest of the iteration-end
  accounting (idle counting, the pause at the limit) still runs. A worker
  pass that ran a close intent wakes the Goal reconciler, so the next Goal
  letter does not wait for its tick. A new close of a question names the
  letters exactly, by id from `task_notification_outbox.published_message` or
  by `data.notification_id` for a question not sent yet, never by task and
  author: a pass sends before it closes, so an unbounded match would also
  close a question asked later in the same transaction.
- **The AI spending of Tasks.** Tasks reaches the core's AI accounting only
  through the `tasks.Ledger` interface in `internal/modules/tasks/tasks/ledger.go`
  (`SetAILimits`, `AIUsageSum`, `AIUsageByLabel`), which `modkit.Core`
  satisfies and `Service.SetLedger` sets; no production SQL in `internal/modules/tasks/tasks` names
  `ai_requests`. Each task budget is an AI limit of the core:
  `Service.BudgetLimits` builds the whole set from the tree and
  `SyncBudgetLimits` sends it. A command whose commit can change the set calls
  `markLimitsChanged` after the commit and before `signal`. Spending that a
  transaction needs is read before the transaction opens (`readBudget`,
  `budgetUpdateSpend`). Keep remote calls outside transactions. Re-read
  the chain of limits inside the transaction and use the spending already read.
  A test without a module API uses a fake ledger
  (`internal/modules/tasks/tasks/ledger_fake_test.go`, or `storeLedger` behind
  `withTaskUsage` in `internal/core/commands`).
- **Pass order.** One pass of the notification worker (`Publisher.Flush`)
  repairs the queue addresses when a registration failed, syncs the budget
  limits when a change marked them, sends the due notifications, then runs
  the due close intents, in this order and in one goroutine. Keep it: a
  question that an answer marked sent while the pass was sending it is a
  letter by the time the close intent of that answer runs. Whatever the
  limits step returns, the pass goes on to send and close.
- **Budget parity.** `internal/modules/tasks/tasks/budget_oracle_test.go` keeps the task
  budget check as Tasks ran it in SQL on `ai_requests` before the limits, as
  a test oracle. `TestBudgetLimitsDecideAsTheTaskBudgetCheck` in
  `internal/modules/tasks/tasks/budget_parity_test.go` checks, for every key and old key of
  a tree with budgets at two levels, an alias, a requeued task and spending
  at, just below and above the limits, that the core's limits
  (`ailimits.Check` over the set `BudgetLimits` registers) and the service
  (spending read through the real module API) decide as the oracle did, with
  the same limit and spending. Run it with
  `go test ./internal/modules/tasks/tasks -run TestBudgetLimitsDecideAsTheTaskBudgetCheck`.
  A change to the budget rules, the subtree query or `internal/core/ailimits` must
  keep it green.
- **The iteration hooks.** `tasksmodule.Preparer`
  (`internal/modules/tasks/prepare.go`) answers `iteration.prepare` and
  `mail.tidy`. `Runtime.OpenModule` gives it the Goal store, task service
  and workflow image store. The preparer builds the
  Goal and mode texts the loop places as the slots `goal` and `mode`
  (`goal_prompt.go`, `goal_prompt_workflow.go`) and the lease labels
  (`attribution.go`). `TestPrepareMatchesTheGoldenBlocks` in
  `prepare_golden_test.go` renders the Task Processing Order block of each case
  of its matrix with `loop.FormatTaskProcessingOrder` and compares it with
  `internal/modules/tasks/testdata/prepare/<case>.golden`. The files hold the
  prompt texts agents get: a change of a golden file changes agents' prompts.
  Rewrite them only for an intended change of a text, with
  `go test ./internal/modules/tasks -run TestPrepareMatchesTheGoldenBlocks -update-prepare-golden`,
  and review the diff of the files in the pull request. The loop's side is
  tested with a fake hook in `internal/core/loop/prepare_hook_test.go`, and
  `internal/core/daemon/tasks_prepare_test.go` runs one iteration through a daemon
  with the supervised module.
- **The end of an iteration.** `tasksmodule.IterationEvents`
  (`internal/modules/tasks/iteration_events.go`) applies the events
  `iteration.finished`, `agent.changed` and `agent.config_changed` under one
  cursor, `iteration`. `Run` follows the log and `Drain` applies pending events.
  `Preparer` calls `Drain` inside `mail.tidy` and `iteration.prepare` with a
  5-second deadline that bounds only the caller's wait. Tasks enables
  drains during recovery and uses the worker lifetime even before `Run`.
  `Run` waits for the application in flight before it returns.
  `Runtime.newIterationEvents` in `internal/modules/tasks/runtime_workers.go`
  preloads Goal work before taking the reader's lock. Under the lock the
  reader records the iteration end, reconciles the Goal and wakes the workflow
  dispatcher, in that order. A callback into the module here could deadlock
  with preparation waiting for the same drain. Use `RuntimeHooks` to test
  drain and completion ordering in the module. At the host boundary,
  `daemon.Options` exposes `beforePrepare`, `onPrepare` and `wrapCoreAPI`.
  The reader's tests are in
  `iteration_events_test.go`, the daemon's in
  `internal/core/daemon/tasks_iteration_end_test.go`. The loop calls no Tasks
  code.
- **The Goal selection route.** `tasksmodule.GoalSetter`
  (`internal/modules/tasks/goal_set.go`) serves `POST /tools/goal/set`. Its
  answers are pinned by `internal/core/daemon/tasks_goal_set_test.go` against the
  golden files in `internal/core/daemon/testdata/goalset/`, recorded from the
  daemon's handler before the route moved; rewrite them only for an intended
  change of an answer, with
  `go test ./internal/core/daemon -run TestGoalSetGolden -update-goalset-golden`.
- **Nightly cleanup.** The daemon wires `maintenance.Service.Nightly` to
  `moduleData.Nightly`. `Runtime.OpenModule` sets `Config.Nightly` to
  `Service.CleanupExpired`. Release the core writer before dispatch.
  Tasks runs private transactions. Return partial failures in
  `MaintenanceNightlyResponse.Error` with a nil Go error so the typed
  [hook](/docs/architecture/modules#maintenancenightly) keeps committed counts.
- **Progress tests.** Three tests in
  `internal/modules/tasks/boundary_test.go` hold the boundary between the Tasks
  family (`internal/modules/tasks` and all its subpackages) and the core
  against the lists in `internal/modules/tasks/testdata/boundary.json`.
  `TestTasksFamilyImports` counts repository imports outside the module
  allowlist. `TestCoreImportsOfTasksFamily` counts family imports by core
  packages linked into the daemon. `TestSQLAcrossTheTasksBoundary` checks
  for core tables in family SQL and task tables in core SQL. Its `sql` list
  has one `<file> : <table>` entry per file and table, so a new file with a
  crossing fails even when its package is already listed. A crossing
  that is not listed fails as `new crossing`, and a listed one that no longer
  exists fails as `stale entry`. The lists only shrink: after you remove a
  crossing, run
  `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`,
  which rewrites the file and refuses to add an entry. Adding a crossing needs
  `-update-boundary -grow-boundary` and an explanation in the pull request.
  The lists hold 0 family imports, 0 core imports and 0 SQL crossings.
  `TestContractDependencies` checks the production graph with `go list -deps`.
  Compose and its [shared contracts](#shared-compose-contracts) must stay free
  of Tasks-family dependencies, including indirect ones. The contracts also
  exclude `internal/core/daemon`, `internal/core/commands`, `internal/core/registry` and
  `internal/core/store`, plus `internal/cli`, `internal/core/client`, `internal/core/gateway`,
  `internal/core/paths` and all their subpackages.
  `TestTasksFamilyProductionDependencies` enforces these same core exclusions
  for every package in the Tasks family.
- **Goal configuration events and removal checks.** A `goal_enabled`
  transition writes `agent.config_changed` in the same transaction as the
  `goal_config_revision` increment; its data is exactly
  `{field, enabled, goal_config_revision}` and never carries a task key. The
  tasks module's iteration reader applies it under the `iteration` cursor:
  a malformed event, failed reset or unverified owner holds the cursor.
  The event's own `enabled` value decides whether to clear the selection
  and stop or to clear it and re-select from current state. Confirmed
  obsolete events cannot change a replacement's Goal. After checking
  [durable references](/docs/architecture/modules#agent-references),
  the core can reject removal or forced replacement even with modules off.
  Agent removal also asks every enabled provider of
  `agent.remove.check` (shipped modules only, Tasks included) before any
  teardown; see [Hooks](/docs/architecture/modules#hooks). The check is
  never sent for `keep`, nor for a purge of leftovers with no agent row.
- **Latency.** `internal/modules/tasks/bench_test.go` compares a task read on
  the service in process with the same read through the gateway and the
  module socket, for the operator route and for the agent tool route:
  `go test ./internal/modules/tasks -run '^$' -bench BenchmarkTask`. The
  gateway paths start at the handler of the operator API server or of the
  agent tools server: the client's socket hop into the daemon is not in the
  number, no access log is written and the socket authentication is not
  exercised. Two benchmarks measure the mail of Tasks against what it did in
  process before: `BenchmarkNotificationSend` in
  `internal/modules/tasks/publisher_bench_test.go` (one outbox row to a stored letter,
  through `mail.Send` and through the module API) and
  `BenchmarkCloseStaleTaskLetters` in
  `internal/modules/tasks/tasks/stale_close_bench_test.go` (the stale-notice check of an
  agent with an empty inbox, which every message peek of the loop runs,
  against the historical single SQL statement on a synthetic fixture).
  `internal/modules/tasks/tasks/budget_bench_test.go` compares a request
  three levels under a 200- or 20,000-key limit (`BenchmarkTaskBudgetCheck`)
  and a 200-key budget command (`BenchmarkTaskBudgetCommand`). Their
  `before` cases now query recursive keys and aliases in Tasks, pass one
  JSON array to the core and sum its `ai_requests`. This includes the cost
  of transferring the keys, so historical single-database timings are not
  directly comparable. Run
  `go test ./internal/modules/tasks/tasks -run '^$' -bench BenchmarkTaskBudget`.
  `BenchmarkIterationPrepare` in `internal/modules/tasks/prepare_bench_test.go`
  compares `Preparer.Prepare` in process with the same request of ten open
  letters through `plugins.Host.PrepareIteration` and the module socket; the
  hook adds about 0.9 ms to a Goal without a workflow (1.38 ms to 2.30 ms) and
  2.2 ms to a workflow Goal (4.47 ms to 6.63 ms). Its `start` case is what the
  start of an iteration costs now: `mail.tidy` and `iteration.prepare` through
  the hooks, each with a drain of the iteration events that finds none, read
  through the real module API. It costs 5.70 ms for a Goal without a workflow
  and 9.62 ms for a workflow Goal, 3.4 ms and 3.0 ms more than the one hook
  call before. `BenchmarkIterationEnd` in
  `internal/modules/tasks/iteration_events_bench_test.go` compares the end of
  an iteration recorded by direct calls, as the loop made them before
  (`RecordIterationEnd` and the Goal reconcile, 6.91 ms), with the same end
  applied from one pending `iteration.finished` through
  `IterationEvents.Drain` (9.37 ms). Medians of five runs of 2 s:
  `go test ./internal/modules/tasks -run '^$' -bench 'BenchmarkIteration(Prepare|End)' -benchtime=2s -count=5`.

### tbox

`tbox/` is a separate Go module (`tbox/go.mod`, module path
`github.com/alekzonder/tariboy/tbox`) that builds the standalone `tbox` binary.
`make build` writes it to `bin/tbox`. It is part of the released binary set
like `tariboy-mail`: `BINARIES`, `MANAGED_LINKS` and `DESKTOP_BINARIES` in the
`Makefile`, the Desktop bundle, the server archives, `remote-install.sh` and
`tariboy update` all carry it. `tbox/internal/version/version.go` repeats the
product version, `scripts/set-version.sh` moves it with the other pinned files,
and `TestTboxVersionMatchesCanonicalVersion` in `scripts/` fails when it differs
from `internal/version.Version`. The root `go list ./...` does not
descend into it, and no file under `tbox/` may import a tariboy package
outside `tbox/`; `TestNoTariboyImports` enforces this. `make tbox-check`
runs `tbox-fmt-check`, `tbox-vet`, `tbox-staticcheck`, `tbox-complexity` (the
same `gocyclo` and `gocognit` limits as the root) and `tbox-test` inside
`tbox/`, using the linters pinned in the root `tools.mod`. Like the other
aggregate targets it runs every sub-step, prints a summary table and fails at
the end if any sub-step failed. `backend-check` runs it as the `tbox-check`
step.

### Image skill bridge development

Image skill changes span `internal/core/agentskills`, `internal/imagefile`,
`internal/core/image`, `internal/imageportable`, `internal/core/agentdir`,
`internal/core/harness`, and `internal/core/loop`. Keep unit fixtures self-contained and
use fake harness executables for deterministic version and capability probes.
The adapter contract version in `internal/core/harness` is part of the bridge cache
key; bump it whenever generated layout or launch semantics become incompatible.
Keep the pinned Claude Code minimum covered by fixtures, and use
effective-config capability probing for OpenCode instead of guessing a version.
Codex uses no image-skill version probe; cover its escaped, deterministic,
8,000-Unicode-character prompt catalog and both batch/TUI delivery paths.

Every daemon or agent smoke must use isolated `TARIBOY_BASE_DIR` and
`TARIBOY_RUNTIME_DIR` values and an isolated or disabled listener. Focused
real-harness checks are opt-in because they execute locally installed harness
binaries; the Codex check also makes a model request. Cached bridges are
rebuildable agent runtime data and are not
part of runnable image exports or the support-bundle allowlist: exports carry
the canonical image skill tree, and support bundles keep their existing narrow
diagnostic scope.

Run the deterministic fake-harness contract with:

```bash
make smoke-image-skills-contract
```

To add a real-harness check, select one harness or all installed harnesses:

```bash
TARIBOY_IMAGE_SKILLS_REAL_HARNESS=opencode make smoke-image-skills-contract
TARIBOY_IMAGE_SKILLS_REAL_HARNESS=all make smoke-image-skills-contract
```

Claude Code's plugin details and OpenCode's effective config are checked
without a model request. OpenCode also prints a manual `/skills` check. Codex
runs an isolated model-backed iteration, requires it to read the fixture's
absolute `SKILL.md` path, and verifies a proof phrase from the skill body. That
result is reported as model-backed usage, never as native inventory. The smoke
requires `TARIBOY_IMAGE_SKILLS_CODEX_AUTH_JSON` to name an explicit test
credential, copies only that file into the smoke root, and never reads, copies,
or mutates the operator's Codex profile. Set the optional
`TARIBOY_IMAGE_SKILLS_CODEX_CONFIG_TOML` only when that test credential needs a
dedicated config.

### React UI

`frontend-check` and its aggregate entry points install the locked dependencies
before checking. To install them directly while iterating:

```bash
cd ui
npm ci
```

`make check` then covers `npm run fmt:check`, `npm run api-types:check`, `npx tsc -b --checkers 1`, `npm run lint`,
`npm run knip`, `npm test`, `npm run build-storybook`, `npm run branding:check`, and `npm run bundle:budget`. The type check uses one checker
thread, because the default parallel checkers use about 0.4 GB more memory on a shared host. `make full-check` adds `npm run test:tasks-browser`
and `npm run test:images-browser`, and builds the desktop bundle through its
desktop step. Run any of them directly under `ui/` while iterating:

```bash
cd ui
npm test
npm run api-types
npm run api-types:check
npm run fmt
npm run fmt:check
npm run lint
npm run knip
npm run bundle:budget
npm run complexity:report
npm run build:desktop
npm run test:tasks-browser
npm run test:images-browser
npm run build:store
```

`npm run bundle:budget` runs `ui/scripts/bundle-budget.mjs`. It builds the
production Desktop bundle into a temporary directory, reads the Vite manifest,
and removes the directory afterwards. It checks three sizes against
`LIMITS` in the script:

| Size | Limit in bytes |
| --- | --- |
| The entry chunk | 351,000 |
| The initial JavaScript: the entry chunk and every chunk that it imports statically | 723,000 |
| All JavaScript: every chunk, lazily loaded chunks included | 3,383,000 |

The sizes are minified bytes before compression. Each limit is the size at
the time the limit was set, plus 5%, rounded up to 1,000 bytes. When the code
becomes smaller, lower the limit in the same change. Raise a limit only in the
change that needs it, and give the reason in the pull request.

The failure message names each size that is over its limit, gives the size and
the limit, and lists the files of the initial JavaScript. A missing entry,
manifest import, or output file is also a failure. To fix an entry or initial
failure, load the new code with `React.lazy`, or keep the library out of the
groups that the shell imports (see
[Code splitting](/docs/architecture/web-ui#code-splitting)). To fix a failure
of all JavaScript, make the lazily loaded code smaller.

#### Storybook

Storybook shows a component in a theme and a width without the app and
without a daemon. It builds the stories in `ui/src/**/*.stories.tsx`. Run it
from `ui/`:

```bash
cd ui
npm run storybook        # http://127.0.0.1:6006
npm run build-storybook  # writes ui/storybook-static (ignored by git)
```

`npm run story:shot` writes a PNG of one story in a theme and a width, so that
you can look at a story without a browser session:

```bash
cd ui
npm run story:shot -- components-themetoggle--default dark 360
npm run story:shot -- components-themetoggle--default light 360 --rebuild
```

The arguments are the story id, `light` or `dark`, and the width in pixels.
The supported widths are 360, 390, 820, 1024 and 1180. The command prints the
path of the PNG, `ui/.story-shots/<id>.<theme>.<width>.png`. The directory is
ignored by git. The command builds `ui/storybook-static` when it has no
`index.json`, when a file the build reads (`ui/src/**`, `ui/.storybook/**`,
`vite.storybook.config.ts`, `vite.fsAllow.ts`, `package.json`,
`package-lock.json` and the `tsconfig*.json` files) has a newer modification
time than `index.json`, or when you pass `--rebuild`. It prints the reason, or
`storybook-static is fresh`, on stderr. A file restored with an old modification
time (`cp -p`) is not seen: pass `--rebuild`. Before the shot, it waits up to
2 seconds for finite CSS transitions to end, so a `dark` shot does not show a
frame of the theme change. It exits with the list of known ids
when the id does not exist. It serves the build on `127.0.0.1` with a random
port and opens it in the Playwright Chromium of `ui/node_modules`. It waits
for one host check slot (`flock` on `/tmp/tariboy-check.lock`), like
`make check`, and runs without the lock on a host that has no `flock`.

The decorators are in `ui/src/storybook/decorators.tsx`.
`ui/.storybook/preview.tsx` applies the first five to every story. A story
adds `withSurface` and `withWidth` in its own `decorators` list:

| Decorator | What it does |
| --- | --- |
| `withTheme` | Sets the `.dark` class when the toolbar theme is `dark` |
| `withAppProviders` | Adds `TooltipProvider`, and a `MemoryRouter` unless the story sets a route |
| `withQueryClient` | Adds a react-query client when `parameters.tariboy.query` is `true` |
| `withDaemon` | Adds a host registry with one host on `storybook.invalid` when `parameters.tariboy.daemon` is `true`, and restores the real keys after the story |
| `withRoute` | Mounts the story on `parameters.tariboy.route` for a component that reads `useParams()` |
| `withSurface(kind, width?)` | Wraps the story in a frame: `sidebar` (288 px), `panel` (480 px), `card` (360 px) or `row` (720 px) |
| `withWidth(width)` | Wraps a mockup story in a frame of that width and the full height of the viewport |

A story sets `parameters.tariboy` with the type `TariboyParameters`:

```ts
parameters: { tariboy: { query: true, daemon: true, route: { path: "/tasks/TB-142", pattern: "/tasks/:key" } } }
```

All three fields are optional. `query` and `daemon` are booleans. `route` has
the initial `path` and the route `pattern`.

The `ui-storybook` step of `make frontend-check` runs `npm run build-storybook`
into the run's temporary directory. It fails when a story does not compile or
does not build. `npx tsc -b` also checks every story against the real
component props, because the stories are under `src/`. An extra prop in
`args` fails the type check. Measured on the shared host on 2026-11-05, the
build takes about 10 seconds and its peak resident memory is about 0.86 GB
(`/usr/bin/time -v`). If the peak grows above 1.5 GB, set
`NODE_OPTIONS=--max-old-space-size=1536` in the step command.

`make designer-check` is the check a designer runs before a hand-off. It is
not part of `check`. It first runs `scripts/npm-ci-locked.sh ui` (about 30
seconds in a new worktree), then takes the host check slot and runs six steps
to the end, like `frontend-check`: `ui-typecheck` (`npx tsc -b --checkers 1`),
`ui-oxlint` (oxlint on the `ui/*.ts` and `ui/*.tsx` files that differ from
`git merge-base origin/main HEAD`, uncommitted files included),
`ui-fmt-check` (oxfmt), `ui-designer-tests` (one Vitest run with
`TARIBOY_VITEST_MAX_WORKERS=2` of `viewLintPolicy.test.ts`,
`storybookSafety.test.ts`, `storyNetwork.test.tsx`,
`arbitraryPxPolicy.test.ts` and `textInputPolicy.test.ts`), `ui-dead-code`
(Knip) and `ui-storybook` (the Storybook build). Measured on the shared host on
2026-11-05, Knip takes about 10 seconds and 0.4 GB of peak resident memory; the
step stays in the target while it takes at most 90 seconds and 1.5 GB.

`designer-check` does not run these `frontend-check` steps: `ui-api-types`,
`ui-lint`, the rest of `ui-test`, `ui-branding`, `ui-bundle-budget` and `docs`.
The developer's pull request runs them. A successful step prints only its
result line, except that the target first prints the file list of the oxlint
step (`oxlint files: …`); with no changed file the step passes with
`no changed UI files`. Without `origin/main` the oxlint step fails: run
`git fetch origin`. `scripts/designer-check-contract-test.sh`, a part of
`smoke-contract-test`, pins the steps and their order.

Storybook never reaches a daemon. Four layers keep it that way:

1. Storybook reads `ui/vite.storybook.config.ts`, not `ui/vite.config.ts`.
   The app config proxies `/api` to `127.0.0.1:9990`. The Storybook file has
   the same plugins and alias and no `server.proxy`. `ui/.storybook/main.ts`
   has no `viteFinal` and no addons. The Storybook file also defines
   `VITE_TARIBOY_NO_LOCAL_HOST` as `"1"`. `fetchAllAgents`
   (`ui/src/lib/aggregate.ts`) then leaves out the implicit host "This daemon
   (local)", whose empty base URL would send `/api/agents` to the page origin.
   The app never sets the variable, so it still lists that host.
2. The `withDaemon` decorator (`ui/src/storybook/decorators.tsx`) writes a
   host registry with one host, `http://storybook.invalid`, into the
   `tariboy_daemons` and `tariboy_active_daemon` keys. The `.invalid` name
   never resolves. After the story, the decorator restores both keys. A story
   asks for it with `parameters.tariboy = { daemon: true }`.
3. `ui/src/test/storybookSafety.test.ts` fails when a story or a mockup
   imports `CustomerQuestionNotifications`, because that component opens the
   tasks WebSocket.

4. `ui/src/test/storyNetwork.test.tsx` mounts every story of
   `src/**/*.stories.tsx` in jsdom with portable stories and
   `.storybook/preview.tsx`. It replaces `fetch` and `WebSocket`, records each
   URL, and fails on any URL that is not on `storybook.invalid`. So a relative
   `/api` path and `127.0.0.1:9990` both fail it. A new story joins the check
   by itself. The test does not see `XMLHttpRequest`, `EventSource` or
   `<img src>`.

`ui/src/test/storybookConfig.test.ts` and
`ui/src/test/storybookDecorators.test.tsx` pin layers 1 and 2.

`npm run fmt` formats `ui/src`, `ui/store`, `ui/tests`, and `ui/.storybook`
in place with [oxfmt](https://oxc.rs/docs/guide/usage/formatter) and
`ui/.oxfmtrc.json`: double quotes, semicolons, and two-space indentation
without tabs. Import sorting and Tailwind class sorting are off. oxfmt skips
files that it does not support, such as shell scripts, and the paths in
`ui/.gitignore`. `npm run fmt:check`, also available as `make ui-fmt-check`, checks
the same paths without writing files. It is the `ui-fmt-check` step of
`make frontend-check`, so formatting drift fails `make check`. Run
`npm run fmt` when it reports drift. oxfmt 0.73.0 formats some chained calls,
such as `vi.fn().mockImplementation(...)` inside a call, in two passes. If
`npm run fmt:check` still reports a file right after `npm run fmt`, run
`npm run fmt` again. Configure your editor to use oxfmt with
the same configuration, so that a save does not reformat other code.

The commit that first formatted these paths is listed in
`.git-blame-ignore-revs` at the repository root. Use
`git blame --ignore-revs-file .git-blame-ignore-revs FILE` to skip it, or set
it once for your clone:

```bash
git config blame.ignoreRevsFile .git-blame-ignore-revs
```

`npm run lint` runs oxlint with `ui/.oxlintrc.json` and `--deny-warnings`.
A warning therefore fails `make frontend-check` in the same way as an error.
The configuration turns on the complete `correctness` category, adds
selected rules from other categories, and turns on the
[complexity and size thresholds](#frontend-complexity-thresholds). It has
two kinds of rule override: the test override, which the next section
describes, and the view-layer override. The view-layer override applies to
`src/**/*.view.tsx`, `src/**/*.stories.tsx`, `src/mockups/**` and
`src/fixtures/**`. It forbids every import from `@/lib/api` (also
`import type` and `export … from`, and the relative path), every import from
`@tanstack/react-query`, and `fetch`, `window.fetch`, `globalThis.fetch` and
`self.fetch`. Types come from `@/types`. oxlint has no rule for colors, so
`ui/src/test/viewLintPolicy.test.ts` searches the `.ts` and `.tsx` files of
the same globs for hex colors and Tailwind palette classes (`bg-red-500`,
`border-[#fff]`, `var(--color-zinc-950)`), and fails with a list of
`file:line: match`. Use semantic tokens (`bg-card`, `text-muted-foreground`).
The test also runs oxlint on files that break each rule, so a rename of a glob
or an oxlint update cannot turn the override off unnoticed.

Fix the code before you suppress a diagnostic. If a suppression is necessary,
put an oxlint comment on the line before the diagnostic. The comment names the
rule and gives the reason after `--`:

```tsx
// oxlint-disable-next-line react/exhaustive-deps -- keyed by identity on purpose: an equal target keeps the same client
```

A generated file can use one file-level `/* oxlint-disable RULE -- reason */`
comment. Do not use `eslint-disable` comments. `ui/src/test/lintPolicy.test.ts`
fails on an `eslint-disable` comment, on an oxlint comment without a rule or a
reason, and on a rule override of a third kind. Turn off a `correctness` rule
for the complete project only when the rule does not apply to the project, and
write the reason in this guide.

#### Frontend complexity thresholds

These are the size and complexity limits for the UI code. `ui/.oxlintrc.json`
turns them on as errors, so `npm run lint`, the `ui-lint` step of
`make frontend-check`, fails on a violation. The diagnostic gives the file, the
line, the function name, the value, and the limit, for example:

```text
src/pages/ExamplePage.tsx:14:16 ... The function `ExamplePage` has too many lines (155). Maximum allowed is 150.
```

| Rule | Limit |
| --- | --- |
| `complexity` | 15 |
| `max-lines` | 400, without blank lines and comments |
| `max-lines-per-function` | 150, without blank lines and comments |
| `max-depth` | 4 |
| `max-params` | 5 |
| `max-nested-callbacks` | 4 |

Test-only files do not have the two length limits. A long `describe` block is
the normal shape of a test file, so a length limit only moves tests around.
The other four limits apply to test-only files in the same way as to app code.
A test with many branches is not reliable: put each case in its own test and
use a route table instead of an `if` chain in a fake server. For a fake
`fetch`, use `routeFetch` from `ui/src/test/fetchRoutes.ts`. The test-only
files are unit tests, Playwright tests, and the shared test code in
`ui/src/test/` and `ui/tests/`:

```json
{
  "files": ["**/*.test.{ts,tsx}", "**/*.pw.ts", "src/test/**", "tests/**"],
  "rules": {
    "max-lines": "off",
    "max-lines-per-function": "off"
  }
}
```

Unlike `make gocyclo`, which does not measure Go test files, these limits
measure the complexity of the frontend tests.

`make ui-complexity-report` prints every function and file over a limit. When
nothing is over a limit, it prints
`No UI function or file is over a complexity or size threshold.`. It never fails on a violation, like
`make gocyclo-report`. Use it to plan refactoring. Each line gives the rule,
the value and the limit, the file and line, and the oxlint message, which
names the function. The lines are sorted by rule, the largest value first. The
last lines give the number of violations for each rule:

```text
complexity                18/15  src/pages/ExamplePanel.tsx:15   function `ExamplePanel` has a complexity of 18
max-lines-per-function  239/150  src/pages/ExamplePage.tsx:27    The function `ExamplePage` has too many lines (239)

complexity: 1
max-lines-per-function: 1
total: 2
```

If a test file becomes slow, divide it into one file for each scenario, for
example `TasksWorkspace.realtime.test.tsx`. Vitest runs the files in parallel.
Put the shared fixtures in `ui/src/test/`. Keep the `vi.hoisted` and `vi.mock`
calls in each test file, because Vitest hoists them only in the test file
itself.

`npm test` runs `scripts/vitest-run.mjs`, which runs `vitest run` with the same
arguments. The reporter `scripts/vitest-file-ledger.mjs` writes the number of
test files that Vitest found and each test file that ended to a ledger file.
The wrapper fails when Vitest finished fewer files than it found, when a signal
stopped Vitest, or when Vitest stopped before it reported the files. The
message names both numbers, for example
`ui-test: vitest finished 274 of 303 test files; 29 did not run`. A successful
run prints `ui-test: vitest finished 303 of 303 test files`. The check does not
use the Vitest summary, because a Vitest worker that runs out of heap can stop
the run with exit code 0 and no summary. To prevent that, `ui/vite.config.ts`
sets `vmMemoryLimit` to 336 MiB. Vitest then restarts a `vmThreads` worker
before its heap is full. The limit is absolute and does not depend on the heap
limit of Node.js. A share of the heap limit let each worker keep more than
1 GB of test files on a host with a large heap. With 336 MiB, the peak of
`npm test` is about the number of workers × 336 MiB + 0.6 to 0.9 GB. Each
restart loads `jsdom`, the setup files and the shared modules again and takes
about 0.8 s. With 336 MiB, a run with 4 workers restarts them 19 times and
takes about 16 s longer than a run without restarts. A larger limit restarts
fewer workers, but uses more memory. `npm run test:watch`
runs Vitest without the wrapper and without the check.

`npm run knip` runs [Knip](https://knip.dev) from `ui/knip.json`. The
`ui-dead-code` step of `make frontend-check` runs it. It fails when it finds
unused code or an unused package, and it does not delete code. It runs two
passes:

1. `knip --production --include files` follows imports from the Desktop and
   Android app (`src/main.tsx`, found through `index.html`) and from the Store
   app (`store/main.tsx`, found through `vite.store.config.ts`). Tests,
   stories, mockups, fixtures, `src/storybook/**` and `tests/**` are not entry
   points in this pass. A file that only a test or a story imports is
   reported as unused.
2. `knip` checks the complete graph: the apps, the Vitest unit tests, the
   Playwright tests and fixtures under `tests/`, and the stories with
   `ui/.storybook/`. It reports every issue type: unused files, exports,
   exported types, duplicate exports, unused or unlisted dependencies and
   devDependencies, and unlisted binaries. An export that a test imports is
   not reported, but an export that no file imports is.

Knip finds entry points in three ways. Its Vite, Vitest, and Playwright
plugins read every `vite*.config.ts` and `playwright.*.config.ts` file in
`ui/`, so a new config with a name of that form needs no change. Its Storybook
plugin finds the stories. The `entry` list in `ui/knip.json` adds `tests/**`,
because a script or an external tool loads those files by path, not by
import. A new
file that is loaded by path, by a glob, or by a tool outside the import graph
must be added to `entry`. Otherwise Knip reports it as an unused file. The
`project` list names the files that can be reported. It includes `*.css`
under `src/` and `store/`, so a package used only by a CSS `@import`, such as
`tailwindcss`, counts as used.

The report has one group for each issue type, for example
`Unused files (1)` or `Unused exported types (2)`. Each line gives the name,
the file, and the line. Fix each group as follows:

| Group | Fix |
| --- | --- |
| Unused files | Delete the file. If a tool loads it by path, add it to `entry` |
| Unused exports, exported types | Delete the code, or remove the `export` keyword when only its own file uses it |
| Duplicate exports | Keep one name and delete the alias |
| Unused dependencies, devDependencies | Remove the package with `npm uninstall` |
| Unlisted dependencies | Add the package to `package.json` with `npm install` |
| Unlisted binaries | Add the npm package that provides it. A tool that is not an npm package, such as `go`, goes to `ignoreBinaries` |

If Knip reports unlisted binaries such as `oxfmt` or `knip` that are in
`package.json`, `ui/node_modules` is out of date: run `npm ci` in `ui/`.
Shared test helpers live under `src/test/`,
which the first pass does not check. Add an exception to `ignoreIssues` in
`ui/knip.json` only for code that the app does not use on purpose. Name each
file, list only the issue types it needs, and give the reason in the pull
request. Do not add a pattern that covers all of `src/` or all components.
Stories, mockups, fixtures and Storybook decorators are not reported as unused
files (`project` excludes `src/**/*.stories.tsx`, `src/mockups/**`,
`src/fixtures/**` and `src/storybook/**`), and the exports of
`src/storybook/decorators.tsx` are allowed, because stories use them.
The current exceptions are the shadcn primitives under `src/components/ui/`.
The repository keeps that kit complete for the Storybook catalog, so the
unused exports of `src/components/ui/*.tsx` are allowed. `knip.json` is JSON
and has no comments, so the reason is here. Without the exceptions for
`separator.tsx` and `tooltip.tsx`, the production pass reports both files as
unused, because only their stories import them. Those two exceptions stay for
the Storybook catalog.
The Storybook catalog is checked by `make check` in two places. `npx tsc -b`
compiles the stories with the app (`ui/tsconfig.app.json` includes `src`), so
a story is checked against the real component props. When the props of a
component change, update its story in the same change. The `ui-storybook`
step runs `npm run build-storybook`, which fails when a story does not
build.

#### Onboarding steps for a new feature

When a change adds or changes a UI feature that a user must find, add or
change its step in the onboarding tour (see
[Onboarding](/docs/architecture/web-ui#onboarding)):

1. Add a `data-tour` value to `TOUR_ANCHORS` in
   `ui/src/lib/onboarding/tour.ts`.
2. Put `data-tour={TOUR_ANCHORS.name}` on the element that the step explains.
3. Add the step to `TOUR_STEPS` at its place in the screen order. Write a
   title and one or two short English sentences.
4. Set `since` to the version of the next release. For a changed step, also
   set `updated: true`.

A user who saw an older version gets **What's new** with the new step at the
first start of that release. Before the UI version reaches `since`, **What's
new** does not show the step. `ui/src/lib/onboarding/tour.test.ts` fails when a step names an
anchor that `TOUR_ANCHORS` does not declare.

For interactive visual checks of React-only changes, start the production UI
and its real API together:

```bash
make ui-dev
```

The target asks the OS for two free loopback ports and prints the browser URL
with the ones it took. It builds and starts a daemon with temporary isolated
data and runtime directories on the first port and serves the UI on the second,
so an old dev server that still holds a port does not stop a new one. The
Playwright suites keep the fixed ports `4175` and `4176`. Press Ctrl-C to stop both processes and remove the temporary
daemon state. Use the native Desktop gates only when the change depends on the
Tauri host, WebView behavior, packaging, or generated Desktop assets.

Use the build target affected by the change during iteration. Run both when
shared UI code is consumed by both applications. `npm run build:store` is a
build, not a check: it regenerates the committed `internal/storeui/dist` bundle
and is not part of either entry point. Tasks changes also run
`test:tasks-browser`. It builds the working-tree daemon, Tasks child and
client together, starts an isolated instance, waits for a successful
`GET /api/tasks?limit=1` and exercises the Tasks API, WebSocket updates,
`PATCH` saves, and pointer drag-and-drop through a test-only Vite fixture.
Images workspace layout changes also run `test:images-browser`: it starts a
test-only Vite fixture with fake image data and never connects to or starts a
daemon.

Layout changes also run `test:responsive-browser`. It starts the same isolated
daemon as the Tasks suite, serves the production SPA through the Tasks
fixture on `127.0.0.1:4177`, and checks every main route at two phone and two
tablet sizes (see [Compact screens](/docs/architecture/web-ui#compact-screens)).
Set `RESPONSIVE_SHOTS` to a directory to keep a screenshot of each page:

```bash
cd ui
npm run test:responsive-browser
RESPONSIVE_SHOTS=/tmp/shots npm run test:responsive-browser -- --project phone-360
```

### Rust desktop host

The `desktop-rust-check` step of `backend-check` compiles this crate with
`cargo check --locked --all-targets`, so `make check` needs the Rust toolchain
and, on Linux, the native Tauri libraries listed below. A host without `cargo`
fails the step with the install command. Every worktree shares one target
directory, `~/.cache/tariboy/desktop-check-target`, which
`TARIBOY_CARGO_CHECK_DIR` changes. The first run with an empty target directory
takes several minutes; later runs are incremental. A worktree without
`desktop/dist` compiles against an empty stub frontend.

Because the target directory is shared, cargo can reuse a build script that
another worktree compiled, after that worktree is removed. So
`desktop/src-tauri/build.rs` must not compile a worktree path into itself: it
reads `CARGO_MANIFEST_DIR` with `std::env::var` at run time, not with `env!`.
Run `scripts/desktop-build-script-relocation-check.sh [REV]` by hand when you
change `build.rs`. It exports `REV` (default `HEAD`) into two temporary trees
with a temporary `TARIBOY_CARGO_CHECK_DIR`, and runs `desktop-rust-check` in the
first tree, then in the second tree after the first is removed. Then it changes
`internal/version/version.go` in the second tree and checks that the build
script emits the new `TARIBOY_VERSION`. It does not touch the live target
directory. It compiles the crate from scratch, so it takes several minutes and
several gigabytes of disk under `TMPDIR`, which it removes on exit. It holds the
same host check slot as `make check`.

Neither entry point runs the Rust tests or clippy. Run them yourself when
changing `desktop/src-tauri`:

```bash
. "$HOME/.cargo/env"
cd desktop/src-tauri
cargo test
cargo clippy --all-targets -- -D warnings
```

On Linux, install the native Tauri prerequisites plus user-local toolchains:

```bash
# Go 1.26 must precede an older distribution Go in PATH.
export PATH="$HOME/.local/toolchains/go1.26.5/bin:$PATH"

. "$HOME/.cargo/env"
rustup default stable
cargo install tauri-cli --version "^2" --locked
cargo install tauri-driver --locked
```

The OS must provide `libwebkit2gtk-4.1-dev`, `WebKitWebDriver` (Ubuntu package
`webkit2gtk-driver`), and a usable display. Headless machines also need Xvfb
(Ubuntu packages `xvfb` and `x11-xkb-utils`). Override discovery with
`TAURI_DRIVER_BIN`, `WEBKIT_WEBDRIVER_BIN`, or `TARIBOY_XVFB_BIN` when those
executables are installed in user-local paths; include their library directory
in `LD_LIBRARY_PATH` when they were extracted from packages rather than
installed system-wide.

`make desktop-e2e-build` checks all three up front through
`make desktop-e2e-tools-check`, so a missing one fails once — naming the tool,
how to install it and which variable overrides it — before the Go, SPA and
Tauri builds start, instead of repeating itself once per spec after them. The
check honours the same override variables as the fixture, and only demands
Xvfb when `DISPLAY` is empty. `make desktop PLATFORM=linux` does not depend on
the WebDriver toolchain.

Build the production SPA and bundled payloads into a WebDriver-ready,
non-packaged Linux debug executable, then run every real Desktop E2E spec:

```bash
make desktop-e2e-build
make desktop-e2e
```

The Desktop suite runs independent specs in two workers by default. Each worker
still starts a real Tauri/WebKit stack and receives separate owner-only daemon,
runtime, app-data, display, and driver-port state. Set
`DESKTOP_E2E_WORKERS=1` for a constrained host; do not raise the default without
measuring the resulting WebKit and daemon resource use.

The executable is
`desktop/src-tauri/target/debug/tariboy-desktop`. No `.deb` or `.AppImage`
is produced. Run one spec while iterating with:

```bash
make desktop-e2e DESKTOP_E2E_ARGS="tests/desktop/cold-start.pw.ts"
```

Specs live under `ui/tests/desktop/` and import the shared fixture from
`fixture.ts`. Playwright owns suite organization, assertions, timeouts, and
failure artifacts; its small typed W3C client sends commands through
`tauri-driver` to the real Tauri WebKit WebView. Add future product scenarios as
new `*.pw.ts` specs and reuse the fixture instead of launching another driver
inside a test.

Only the Tasks-specific priority, notification and Goal tests wait for a
successful `GET /api/tasks?limit=1` before creating tasks. Generic Desktop
readiness is independent of Tasks.

Each fixture run creates fresh owner-only base, runtime, and Desktop app-data
directories, rejects the live `127.0.0.1:9990` listener, chooses free driver
ports, and stops its isolated daemon before removing temporary state. It never
stops or reconnects the user's live daemon. If `DISPLAY` is unset, the fixture
starts its own Xvfb and terminates it during cleanup. Failed setup includes
bounded Xvfb, driver, and daemon diagnostics in the Playwright report.

From the repository root, `make desktop` builds the Desktop UI, both platform
binary payloads, and native packages for the selected platform. `PLATFORM`
defaults to the supported native host and accepts `darwin` or `linux`; it does
not enable cross-compilation. A standalone invocation runs `npm ci` when
`ui/node_modules` is absent, using the committed lockfile before it builds the
SPA. Verification entry points already install Node packages, so their Desktop
step skips that duplicate work.

On macOS, Desktop sets its own app menu. It is the default Tauri menu with
three items added to `View`: `Zoom In` (`Cmd+Shift+=`), `Zoom Out`
(`Cmd+Shift+-`) and `Actual Size` (`Cmd+Shift+0`). Each step changes the zoom
of the `main` window by 10 percent, from 50 to 200 percent. Desktop writes the
value to `zoom.json` in the app data directory, next to `hosts.json`, and
applies it at the next start. If the file is missing or invalid, the zoom is
100 percent. Linux keeps the default menu and has no zoom keys.

On Darwin arm64:

```bash
make desktop PLATFORM=darwin  # .app and .dmg
make desktop-smoke
make desktop-mac
```

The Darwin recipe sets `CI=true` only for `cargo tauri build`. This
selects Tauri's supported headless-safe DMG path: the disk image and
`Applications` link are still created, but Finder AppleScript is skipped.
Packaging therefore does not depend on an interactive macOS Automation grant.

On Linux x86_64:

```bash
make desktop PLATFORM=linux  # .deb and .AppImage
```

The preflight rejects unknown platform values, unsupported host architectures,
and a platform that does not match the current host before compiling payloads.

Ordinary `make desktop` packages keep Tauri updater artifacts disabled, so local
macOS and Linux builds do not need the release owner's private key. The macOS
path still creates the ad-hoc-signed app and DMG.

`make desktop-mac` is the signed release path. It requires
`TAURI_SIGNING_PRIVATE_KEY` and `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`, enables the
Tauri updater archive and signature explicitly, and fails before packaging when
either variable is missing. The release owner permanently owns and backs up that
private key; its matching public key is pinned in the Desktop bundle. Never print
or commit the signing Secrets. Key rotation requires a separately planned
release because installed applications trust the embedded public key.

Tauri runs the macOS disk image through its own `bundle_dmg.sh` and reports a
failure there as a bare `failed to run bundle_dmg.sh`, without that script's
output. When bundling fails, `make desktop-mac` therefore prints
`scripts/desktop-bundle-diagnostics.sh` — host, free disk space, attached disk
images, mounted volumes, running disk image processes, and the partial bundle
output — and then reproduces the failure once with `DESKTOP_BUNDLE_VERBOSE=1`,
which passes `--verbose` to `cargo tauri build` so the bundler streams
`bundle_dmg.sh`'s own error. A build that fails twice ends with both reports in
the log; a build that succeeds only on that retry says so instead of passing
silently. The reporter never fails and names any tool it cannot run, so it can
be called on its own:

```bash
scripts/desktop-bundle-diagnostics.sh
```

Pushing an exact `vX.Y.Z` tag whose version matches both canonical declarations
runs the same target on GitHub's `macos-15` runner. The workflow requires both
signing Secrets, finds the single generated `.app.tar.gz` and `.sig` pair, and
stages them with the checked DMG, `SHA256SUMS`, `release.json`, and `latest.json`.
Before staging, the manifest gate rejects malformed packets or a signature key
identifier that differs from the public key in `tauri.conf.json`. This identifies
an accidental wrong signing Secret; cryptographic archive verification remains
the installed updater's responsibility. A separate `publish` job waits for this
macOS job and the Android job (see [Android app](#android-app)), creates a draft
GitHub Release, uploads the complete set together with the signed APK, and only
then makes the release public, so the latest catalog cannot reference missing
assets and a failed Android build publishes nothing. The first updater-enabled version
must still be installed from the DMG; only later, higher signed versions can be
installed by the updater.

A tag run can restore only caches saved by its own tag or by `main`, so the
release job restores the Cargo cache but never saves one.
`.github/workflows/desktop-cache.yml` saves it instead: on `main`, it builds the
Desktop Rust dependencies with the cargo command `cargo tauri build` uses, under
the shared `desktop-release` cache key. It runs when `desktop/src-tauri/Cargo.lock`
or `Cargo.toml` changes on `main`, weekly, and on manual dispatch. If the cache
is missing or evicted, the release still succeeds and compiles every
dependency.

The tray action **Install/Update CLI** checks the thirteen Desktop programs
and atomically switches eleven links under `~/.local/bin`. These include
`ttasks`, `tscripts` and `tmail`. The five `tariboy-module-*` executables have no links.
It then restarts the bundled daemon even when the
links already target the same app path. Its filesystem and lifecycle work must
stay off the UI thread. Changes to
this flow require Rust installer tests plus the daemon restart-handoff tests;
never exercise it against the user's live daemon.

### Android app

The Android app is the same SPA in a Tauri WebView, built in Android mode
(`npm run build:android`, `VITE_TARIBOY_SHELL=android`). Its Rust side is the
mobile entry point in `desktop/src-tauri/src/lib.rs`: no commands, daemon, SSH,
tunnels, or bundled Go binaries. Its only plugins are a navigation guard and
`tauri-plugin-opener` (a mobile-only dependency, pinned to the release line
that matches the locked `tauri`), which keep web links out of the WebView.
The navigation callback cancels an external web link without waiting for the
browser. It copies the URL and app handle into a `spawn_blocking` task that
calls the opener. The Android opener waits for a response from the UI thread,
so calling it inside the navigation callback can deadlock that thread.
If opening fails, the current page stays in place. The host logs a fixed
message without the URL or error details and shows no message in the UI.
The guard's decision, `navigation_for`, is a plain function with unit tests that
`cargo test` runs on the host; `cargo check --lib --target aarch64-linux-android`
compiles the entry point without the Android SDK. Host Rust tests also cover
the callback returning while an opener waits, unchanged URL delivery, blocked
and internal navigation, and failed browser attempts. `make check` does not
run these Rust tests or test browser opening on an Android device.
`tauri.android.conf.json` swaps
in that SPA build and drops the bundled resources. The Gradle project under
`desktop/src-tauri/gen/android` is generated by `cargo tauri android init` and
committed; it adds `res/xml/network_security_config.xml` (plain http only to
`127.0.0.1`, `localhost`, and `::1`), Android launcher icons generated from
`desktop/branding`, release signing from an ignored `keystore.properties`, and
a `MainActivity` that pads the edge-to-edge WebView by the system bars, the
display cutout, and the keyboard. Keep that padding after a regeneration;
`scripts/android_activity_test.go` checks it.

Building needs a JDK 17 or newer, the Android SDK with a platform and
build-tools in `ANDROID_HOME`, and an NDK in `NDK_HOME`:

```bash
export ANDROID_HOME=$HOME/Android/Sdk
export NDK_HOME=$ANDROID_HOME/ndk/27.2.12479018
make desktop-android
```

The target builds an `arm64-v8a` release APK under
`desktop/src-tauri/gen/android/app/build/outputs/apk/universal/release/`. With
`desktop/src-tauri/gen/android/keystore.properties` (`storeFile`,
`storePassword`, `keyAlias`, `keyPassword`) the APK is signed; without it the
output is `*-unsigned.apk` for local checks.

The release workflow builds it in a parallel `android` job on `ubuntu-latest`
and requires four repository Secrets, `ANDROID_KEYSTORE_BASE64` (the
base64-encoded keystore), `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`, and
`ANDROID_KEY_PASSWORD`, plus the repository variable `ANDROID_CERT_SHA256`. The
job rejects an unsigned APK, a debug certificate, and any certificate whose
SHA-256 fingerprint differs from that variable, and `publish` writes the
fingerprint into the release notes. [Android release APK](/android-release)
describes the key, the GitHub settings, and the failure messages.

### Documentation

The documentation homepage uses `docs/pages/index.astro` for Blume's full-width
layout and page styles. Its content stays in `docs/docs/index.mdx`, rendered
through `BlumePage`, so search and agent-facing Markdown share the same source.
Other documentation pages keep the standard sidebar layout. Use site-root paths
such as `/quickstart` in Markdown and Card links; Blume adds the deployment
base to produce `/tariboy/quickstart`. Raw HTML anchors are not rewritten.

`frontend-check` and its aggregate entry points install the locked dependencies
before checking. To install them directly while iterating:

```bash
cd docs
npm ci
```

The `docs` step of `make check` then runs `scripts/docs-build-cached.sh` and
the GitHub Pages URL contract on every pass. The script runs `npm run doctor`
and `npm run build` when an input of the site changed since the last build on
this host. Otherwise it restores `docs/dist` from a cache. The contract always
runs. Run the build commands and contract directly when iterating on a
docs-only change:

```bash
cd docs
npm run doctor
npm run build
../scripts/docs-build-contract-test.sh
```

### Documentation build cache

`scripts/docs-build-cached.sh` keeps the output of successful builds in a
cache directory that all worktrees of the host share. The cache key is a
SHA-256 hash of these inputs:

- Every file and symbolic link under `docs/`, by its relative path and its
  content. The key does not include `docs/node_modules`, `docs/dist`, and
  `docs/.blume`. It includes `package.json`, `package-lock.json` (and thus the
  Blume version), `blume.config.ts`, `docs/superpowers/`, and files that git
  does not track.
- The output of `node --version` and `npm --version`.
- The content of the script itself.

A build reads no other files that change its output. `npm run doctor` reads
the same inputs, so a cache hit skips it too. If `blume.config.ts` contains
`lastModified`, Blume reads the git history. The script then always builds,
stores nothing, and prints `docs: lastModified is set, cache disabled`.

On a cache hit, the script replaces `docs/dist` with the stored copy and prints
`docs: cache hit KEY, doctor and build skipped`. On a miss, it runs
`npm run doctor` and `npm run build`. If both succeed, it stores `docs/dist`
under the key. A failed doctor or build fails the step and stores nothing.

The cache directory is `$TARIBOY_DOCS_CACHE_DIR`. Its default is
`${XDG_CACHE_HOME:-$HOME/.cache}/tariboy/docs-build`. Each entry is about
13 MB, and the script keeps the 8 newest entries. If the script cannot write
to the directory, the build still passes with a warning.

Use `TARIBOY_DOCS_REBUILD=1 make check` (or `make frontend-check`) to build
the site and replace the cache entry. Use it after manual changes inside
`docs/node_modules` or after changes to the npm configuration, because the key
does not include them. In CI, each runner starts with an empty cache, so the
step always builds. `make docs` does not use the cache.
`scripts/docs-build-cache-test.sh`, part of `smoke-contract-test`, is the
contract of the cache.

Publish the production build to GitHub Pages with:

```bash
make docs
```

The target runs `doctor` and `build`, replaces the generated site in the root
of the orphan `docs` branch, commits it when the output changed, and pushes the
branch to `origin`. It uses a temporary Git worktree, so the source branch and
working tree stay selected and untouched. On the first publication, configure
the repository under **Settings → Pages** to use **Deploy from a branch**, then
select the `docs` branch and `/ (root)` folder. GitHub Pages serves this project
site at `https://alekzonder.github.io/tariboy/`.

After a successful Desktop release, a separate workflow job runs `make docs`
from the tagged commit and pushes the `docs` branch. Site deployment follows
separately. If documentation publication fails, rerun the failed docs job; the
already-published release remains intact.

### End-to-end suites

`make full-check` runs all five core E2E scripts and `full-smoke`. The individual
targets remain available for iterating on one suite:

```bash
make e2e
make workflow-e2e
make iteration-timeout-e2e
make group-request-deadline-e2e
make compose-e2e
make smoke
make full-smoke
```

`make smoke` covers non-interactive CLI behavior. `make full-smoke` adds
interactive `tmux` terminal cases; `full-check` runs `full-smoke` and therefore
covers both. The real harness is selected explicitly with
`TARIBOY_SMOKE_REAL_HARNESS` (`codex`, the default, or `none`). Ordinary
`make smoke` skips the optional Codex cases when its capability probe is not
available. `make full-smoke` fixes the selection to Codex and requires that
probe to pass; it neither discovers nor requires Claude. The optional
`TARIBOY_SMOKE_CODEX_BIN` setting selects a non-default Codex executable.
Inside `full-check` the scripts are invoked directly rather than
through these targets, because each target depends on `build` and would relink
the binaries once per suite.

## Test isolation

Any test daemon or agent must use its own data directory, runtime directory,
and listener configuration. Never stop, restart, reuse, or point test tooling at
the user's live daemon, `~/.tariboy`, `~/.tariboyd`, or
`127.0.0.1:9990`.

For an ad-hoc daemon:

```bash
test_base="$(mktemp -d)"
test_runtime="$(mktemp -d)"
TARIBOY_BASE_DIR="$test_base" \
TARIBOY_RUNTIME_DIR="$test_runtime" \
./bin/tariboyd --http-addr ""
```

Remove the temporary directories only after the isolated process is confirmed
stopped. The repository smoke and end-to-end scripts already enforce their own
isolation.

:::danger
A second daemon using the live base directory shares the SQLite database and
loop managers. It can double-execute iterations, reconcile the same agents, and
reap live sessions. Isolation is a data-safety requirement.
:::

### Go test isolation and speed

Go tests follow these rules so the suite stays fast, parallel, and away from
live state:

- **Test databases come from `internal/core/store/storetest`.** `storetest.Open(t)`
  returns a migrated database in a temporary directory, and
  `storetest.OpenAt(t, path)` does the same at a given path.
  `storetest.Seed(t, path)` writes a migrated file for code that opens the
  database itself, such as `daemon.Run`. The first call in a test binary
  runs the real migrations once; every later call copies that template. Call
  `store.Open` directly only to reopen an existing file or to test migrations.
- **Packages whose tests start a daemon, a loop manager, or the CLI call
  `testutil.IsolateEnv()` from `TestMain`.** It removes every `TARIBOY_`
  variable and points `HOME` at a temporary directory. The suite passes with
  `TARIBOY_RUNTIME_DIR` and `TARIBOY_BASE_DIR` set to paths that do not
  exist. `loop.NewManager` never reads the environment: tests pass
  `RuntimeDir` (use `testutil.ShortDir(t)` for socket paths) and may pass
  `BaseEnv`.
  For nested `go build` commands only, pass `testutil.RealHome()` as the child
  process's `HOME` to reuse Go caches. Keep the test process and built binaries
  on their isolated `HOME`.
- **Wait for state, not for time.** Use `testutil.WaitFor` instead of a
  `time.Sleep` loop, and prove that something did not happen with a hook, a
  fake timer, or `testing/synctest`. A `time.Sleep` that must stay in a test
  has a comment that says why. A test that starts `daemon.Run` waits on
  `Options.Ready` instead of polling the daemon socket. When testing Tasks,
  separately wait for a successful read unless testing startup itself.
- **Mark independent tests with `t.Parallel()`.** Tests that use `t.Setenv`,
  `os.Chdir`, or package-level state stay sequential, also when a helper they
  call does it. A sequential test has a comment that says why. In
  `internal/modules/tasks/tasks` and `internal/core/commands` every new test calls
  `t.Parallel()` unless such a reason applies.
- **`internal/core/commands` tests get a handler through `cmdHandler` or `h`.**
  These helpers share one registry for the test binary. `BuildRegistry()`
  builds the result schema of every command, so call it only in a test that
  checks the registry itself.
- **Tests that drive a real `tmux` have the `tmux` build tag**
  (`internal/core/shim/shim_tmux_test.go`). `make test` adds `-tags tmux` when
  `tmux` is installed, and `make vet` always vets them. Run them alone with
  `go test -tags tmux ./internal/core/shim/`.

## Generated artifacts

The two UI targets have different Git contracts:

- `desktop/branding/tariboy-logo-source.svg` is the repository-owned logo
  source: a white dancer mark on a dark rounded tile.
  `ui/scripts/generate-desktop-branding.mjs` validates its native
  transparency and generates the Tauri PNG icons, `icon.icns`, and Android
  launcher PNGs under `desktop/src-tauri/gen/android/app/src/main/res/mipmap-*`.
  Android adaptive icons use transparent padding around the logo and a
  matching `#111214` background in `res/values/ic_launcher_background.xml`.
  Regenerate the PNGs after changing the source or regenerating the Android project. Run
  `npm run branding:check` from `ui/`; do not hand-edit generated branding.
  `ui/public/favicon.svg` and `docs/public/favicon.svg` are copies of the same
  source; the documentation site uses its copy as the favicon and header logo.
  Update all three together.
- `desktop/dist` and `desktop/src-tauri/resources/bin/` are ignored build
  output. `make desktop` and `make desktop-e2e-build` rebuild the Desktop UI and
  platform payloads; do not stage these directories. Rust target output and
  `ui/test-results-desktop/` are also local generated artifacts.
- `internal/storeui/dist` is embedded into `tariboy-store` and committed.
  After a store UI or relevant shared UI change, run `make store-ui` in an
  isolated worktree at the target commit and commit only the intended generated
  store bundle with its source change.
- `internal/core/commands/testdata/openapi.json` and
  `ui/src/lib/api-types.generated.ts` are committed and never edited by hand.
  Update the snapshot with
  `go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi` and
  the UI types with `npm run api-types` from `ui/`; see
  [Changing an API response end to end](#changing-an-api-response-end-to-end).
`tariboyd` is API/WebSocket only. It does not embed a Desktop UI, and there is
no `internal/webui` tree.

Do not hand-edit generated output. Rebuild it through the owning target and
inspect the resulting diff for unrelated source or secret material.

## Change workflow

1. **Understand:** read the task, this guide, and topical docs; inspect current
   code, tests, and recent changes.
2. **Design or diagnose:** agree on behavior before feature work; establish root
   cause before bug fixes.
3. **Protect behavior:** add a focused failing test for code changes, or define
   an executable validation for documentation and scripts.
4. **Implement narrowly:** preserve unrelated work and avoid opportunistic
   refactors.
5. **Synchronize docs:** update operator, architecture, reference, and
   contributor docs whenever behavior, commands, prerequisites, or boundaries
   change.
6. **Verify:** run every relevant row from the verification matrix plus
   `git diff --check`.
7. **Review:** inspect the complete diff for correctness, security, generated
   files, and scope before committing.
8. **Commit:** use a focused message and report what was verified.

## Versioning

Ordinary tasks, including code-changing tasks, do not bump the version. Move
the canonical version only when cutting a release, by running
`scripts/set-version.sh NEW_VERSION`, the single supported mechanism.
Hand-editing a pinned version file is not supported. This release-time policy
prevents version-pin merge conflicts that previously forced implementation
chains to run one at a time.

Choose the release version from everything landed since the previous release:

- use a patch bump for bug fixes, refactoring, performance work, test-only code
  changes, build tooling, and other changes that add no user-facing capability;
- use a minor bump for new commands, APIs, UI capabilities, or other
  user-facing functionality;
- while the product remains on `0.x`, also use a minor bump for an intentional
  incompatible behavior change unless the user specifies another release
  decision;
- use the highest-impact category when a release includes several changes.

`internal/version.Version` is the canonical full version.
`scripts/set-version.sh` writes `scripts/release-version.txt`, a second
declaration of that value, at the same time and no other mechanism writes it.
A disagreement proves the supported mechanism was bypassed and fails the
release gate. After `make build`, verify that `./bin/tariboy version` and
`./bin/tariboy --version` print the exact canonical value; do not use
`make install` merely to put a build on `PATH`.

## Definition of done

A change is complete when:

- the requested behavior and scope are implemented;
- focused regression tests and the affected subsystem suites pass;
- formatting, lint, vet, or Clippy passes for each changed language;
- daemon and agent tests used isolated state;
- generated artifacts match their documented Git contract;
- current documentation describes the resulting behavior and commands;
- release cuts use exactly one appropriate patch or minor version bump through
  `scripts/set-version.sh`;
- every new documentation link resolves and the docs site builds;
- `git diff --check` passes;
- the final diff contains no unrelated edits, credentials, or temporary files;
- Important and Critical review findings are resolved.
