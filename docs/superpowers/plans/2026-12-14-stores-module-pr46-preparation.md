# Stores PR 4.6 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Isolate the Store catalog work needed by image.build. Stop waiting on a busy catalog when the operation is cancelled. Always release temporary build directories.

**Architecture** — The catalog opens a selected source under its existing lock. For automatic builds this includes exporting the selected HEAD and recording the ordered skills locks. Core validates the requested refs before any installation. The catalog then installs and assembles the source, keeping it alive through core capture and publication. A direct path build stays entirely in core. Both paths use the same freeze, default-tag recalculation and publication transaction. This step runs in one process.

**Tech stack** — Go, existing catalog and workflow lock, imagefile, operations.Log, imagesnapshot and imageprovenance.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Вызовы сборщика». Base `cf51607c`.

## Global Constraints

- Follow AGENTS.md. Tests use temporary base and runtime directories and disabled HTTP or isolated loopback. The operator supplies a clean installation. No conversion, release, module deployment or public API changes.
- Use TDD and capture failures and passing results. Inspect each complete staged diff and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Keep one catalog lock. Never hold an image publication lock during Git, installation or assembly. Keep the existing automatic source containment rules. Manual builds use the working tree. A directory owned by the operator must never be treated as a temporary export.
- The runner owns the build context after acceptance. A caller leaving a wait only stops that wait. Keep error codes, diagnostics and the automatic failure prefix. Preserve installer output in the operation log, including a partial final line.
- Task 1 covers cancellation. Task 2 splits the core phases and cleanup with current behavior. Task 3 owns the Store source from opening to release. Task 4 connects both and removes superseded code. Task 5 documents the observed behavior.

## Review Focus

- Verify invalid refs before installing anything. Keep the root lock and each inherited layer in original order. Preserve the final working tree path, HEAD, lock digest, explicit name and tags and default tag selection.
- An inherited source can use absolute paths pointing back into a temporary export. Keep the source alive through publication. Always release the assembly before the export and the export before the catalog lock.
- Check post-assembly errors. On the prior version an automatic build of a child with a mismatched inherited lock left an `extends-*` directory. A cancelled automatic build waited for an unrelated lock holder.

---

### Task 1 — Make source acquisition cancellable

**Files** — `internal/stores/{stores,workflows,autobuild}.go`, adjacent tests, `internal/commands/image.go`, `internal/onboarding/onboarding_test.go`, direct callers as needed.

**Interfaces** — Share the existing workflow acquisition logic between workflows and images. Pass the operation context to PrepareBuild and PrepareAutoBuild. Keep the existing workflow signature, including zero wait and the exact busy sentinel.

- [ ] Hold the catalog lock through one source. Check manual and automatic cancellation before the holder releases, precise workflow timeout behavior, a pre-cancelled call, and normal acquisition after failure. Verify release after invalid source selection.
- [ ] Acquire the lock once per source. Recheck context after winning a simultaneous race and use getContext. Limit any wait timer to acquisition. Do not retain a timer or cancellation goroutine which could release an acquired source while in use.
- [ ] Run `go test -race ./internal/stores ./internal/onboarding ./internal/moduleapi -run 'Prepare|Catalog|WorkflowSource|StatusDoesNotWait'` and the affected image.build tests. Commit `Cancel image builds waiting for the Store catalog`.

### Task 2 — Separate preflight from capture and fix assembly cleanup

**Files** — `internal/commands/{image,image_autobuild}.go`, `internal/commands/{store_autobuild_test,stores_test,image_test}.go` where relevant.

**Additional files** — `internal/imagefile/{extends,extends_test}.go` and `internal/daemon/module_store_callbacks_test.go` for the inherited source conflict found during review of #416.

**Interfaces** — Keep the existing builder behavior for now. Split the checks up to reference validation and store initialization from the common capture of a prepared build directory. Use these phases in both direct builds and Store builds. Retain the single publishImage transaction.

- [ ] Reproduce the leaked temporary directory. In the automatic fixture create a child extending reviewer, commit it, return changed upstream skill content from the fake installer, check skills_lock_mismatch and an empty image-build directory. Check a failure while freezing a directly assembled path as well.
- [ ] Ensure validation precedes installation for invalid target tags in manual and automatic builds. Keep the existing installer-that-edits-version case and default-tag recalculation from the frozen source.
- [ ] Keep a conflict between a parent file and a child directory at the same relative path a source diagnostic. Exercise the real agent callback. Return build_failed with a useful relative path, keep real staging failures internal and omit temporary paths.
- [ ] Arrange cleanup before testing a later error. Preserve original validation order and failure codes, path builds, ordinary logs and post-assembly parsing. Avoid a second freeze or extra snapshot. Leave the existing automatic lock recording and application in place for Task 4.
- [ ] Run `go test ./internal/{commands,imagefile,daemon} -run 'ImageBuild|AutoBuild|Extends|PublishImage|Assemble|StoreCallback'`. Commit `Separate image checks from capture and release failed assemblies`.

### Task 3 — Own the open image source in the catalog

**Files** — `internal/stores/{image_source,image_source_test}.go`, existing catalog, autobuild and skills lock files as needed.

**Interfaces** — Add `Catalog.OpenImageSource(ctx context.Context, selector string, automatic bool)` returning `(*ImageSource, error)`. The source exposes Name, Path, SourcePath, Commit and LockDigest. Its `Prepare(ctx context.Context, modulesDir string, out io.Writer) (string, error)` returns a directory held until Close. Path identifies the selected image before assembly. SourcePath identifies the original working copy. A simple typed error for parse or assembly failure must let the command report bad_imagefile while retaining the cause. No dependency on commands, registry, API or operations.

- [ ] Use existing preparation, HEAD export and LockCheck. On open, do no installation. Test held catalog, cancellation while waiting, original path and commit, closing before preparation, failure and normal close. Reject preparing a closed or already prepared source. Close must be safe to repeat and leave operator files intact.
- [ ] Prepare after validation. Use the existing parser and imagefile.Assemble with the supplied modules root so inherited module prompts deduplicate correctly. For plain images install root then image. For inherited images install root once and invoke the installer per layer. Record each automatic lock before restoring it, verify after restoration and preserve precise failures. Send installer output to the supplied writer.
- [ ] Keep assembly, export and lock until the caller closes the source. On acquisition error release what was opened. Exercise successful and interrupted preparation with a local fake installer and verify lock restoration.
- [ ] Run `go test -race ./internal/stores`. Commit `Own source preparation and lifetime in the Store catalog`.

### Task 4 — Build from a held catalog source

**Files** — `internal/commands/{image,image_autobuild}.go`, relevant command tests, obsolete preparation helpers and tests in `internal/stores` if superseded.

**Interfaces** — Open the source in the operation, defer Close immediately, use the Task 2 preflight with the source path and default name, then call Prepare with the production modules directory and an operation writer. Reuse the common capture and publication path. Keep directory builds independent of the catalog.

- [ ] Test inherited relative skills and prompts, explicit name and tags, module prompts, logged installer output, HEAD versus edited working tree, correct working-copy provenance, commit and lock digest. Preserve error categories and order. The caller must receive the automatic selector prefix exactly once, including on early failures.
- [ ] Remove duplicate Store assembly logic, local lock callbacks, unused helpers and the separate automatic build body once behavior is covered. Keep the existing recorded parameters, publication transaction and validation of installed modules in core. The core path may still assemble a direct directory. Pass only the runner context to catalog operations. Flush the operation writer after setup on all paths.
- [ ] Run `go test ./internal/{commands,stores,onboarding,daemon} -run 'Store|AutoBuild|ImageBuild|Onboarding|WorkflowSource'`. Commit `Build Store selectors from one held source through publication`.

### Task 5 — Document preparation ownership

**Files** — Relevant paragraphs in `docs/docs/images/index.mdx` and `docs/docs/architecture/index.mdx`.

**Interfaces** — Explain validation before installation, caller wait versus operation lifetime, working copy versus HEAD and when temporary directories and the lock are released. Reflect the current single-process implementation.

- [ ] Verify wording against the tests. Run local `cd docs && npm run doctor && npm run build` without publishing. Check affected links.
- [ ] Commit `Describe Store source lifetime during image builds`.

## Verification

- [ ] Check the prior regression probes for cancellation and cleanup, unchanged public and private schemas, installed manifests and UI types. Run targeted race tests and `make check`.
- [ ] Build and verify both CLI version forms. Compare manual, automatic, plain and starter builds on local Git fixtures against the previous base. Check tags, lock order, provenance, errors before installation, cleanup and absence of working-copy changes.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the resulting tree and remote main.
