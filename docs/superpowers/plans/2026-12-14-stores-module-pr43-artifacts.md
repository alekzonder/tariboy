# Stores PR 4.3 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Separate portable image packaging and preview lifetime from reads and writes to the published image store.

**Architecture** — The daemon supplies a local provider to the packaging service. The provider owns image validation, locks and publication. The packaging service owns the outer envelope, import IDs and staged files. A later change can supply the module SDK through the same interface.

**Tech stack** — Go, existing image store, portablearchive, modproto, io streams, SQLite for existing provenance.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Переносимые образы и инструмент агента». Base `c793577f`.

## Global Constraints

- Follow AGENTS.md. Use a temporary base and runtime and disabled HTTP or isolated loopback. Keep tests away from the live installation. The operator prepares a clean installation. Preserve previews across restarts of this version. No change to deployment, database, version, external formats, operator or private API routes.
- Use TDD and capture the failing and passing result. Review complete staged changes and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Keep the 64 MiB limit on public uploads and on the inner archive separately. Filesystem paths, local source and provenance stay with the owner. Pass bytes via readers. Do not retry publication on errors.
- Task 1 supplies the contract and export implementation. Task 2 adds validation and install. Task 3 connects the packaging service and tests. Task 4 verifies the public contract and documents the boundaries.

## Review Focus

- Metadata must describe exactly the exported bytes even when another build moves the tag. A slow destination must not keep an image lock.
- Preview and apply both check destination capabilities. A staged replacement must not change what is installed. Renaming never reads a source ref from the destination.
- A failed attempt can be retried explicitly. A successful apply consumes its own preview, even for an already present image. Preserve unrelated previews, old pinned generations and existing version conflicts.

---

### Task 1 — Describe and read a single immutable image artifact

**Files** — `internal/modproto/image_artifact.go`, `internal/imageartifact/{service,export,export_test}.go`, adjacent contract tests if needed.

**Interfaces** — Use `modproto.ImageArtifact{Ref, Digest, SHA256 string, Size int64, Capabilities []string}` and `modproto.ImageInstallResult{Ref, Digest string, Reused bool}` with lowercase JSON keys. Core `imageartifact.Service{Images *image.Store, Provenance imageprovenance.Store, ExternalCapabilities modulecaps.ExternalResolver}` has `OpenImageArtifact(ctx context.Context, ref string) (modproto.ImageArtifact, io.ReadCloser, error)`.

- [ ] Verify a correct versioned and unversioned export with ordered capability names, a non-null empty list, missing and malformed refs, cancellation, oversize and concurrent tag replacement. Test the name lock is released before anyone reads the stream.
- [ ] Normalize the ref, acquire the name lock for one snapshot and read at most `image.MaxPortableImageCompressed + 1` bytes via ArchivePath. Derive the manifest from exactly those bytes with ValidatePortableArchive. Compute the transport SHA-256 separately. Export does not need destination capabilities. Return a closable reader over the snapshot.
- [ ] Run `go test ./internal/modproto ./internal/imageartifact`. Commit `Capture a coherent published image for portable export`.

### Task 2 — Validate and publish under the destination lock

**Files** — `internal/imageartifact/{install,install_test}.go`, implementation helpers in the same package as needed.

**Interfaces** — Add `ValidateImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, body io.Reader) error` and `InstallImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, target string, body io.Reader) (modproto.ImageInstallResult, error)` on the same core service.

- [ ] Pin metadata mismatch, swapped valid bytes, exact length, cancellation, unavailable capability, conflicting version, changed name and renamed reuse. Cover same content with an already present equivalent version. Check stale provenance behavior and an immutable pinned prior generation via existing tests when the service is wired.
- [ ] Read and check bounded bytes before acquiring the target lock. Require matching transport length and SHA-256. Parse the source and reject reserved refs as in the current Preview. Validate the runnable contract against destination capabilities and compare digest and ordered capability names at preview and apply. Preserve the useful errors and wrapped causes.
- [ ] Apply to the original ref or the requested override. Serialize on target name and recheck cancellation before writing. Retag only for a new name. Reuse an identical published ref after checking the artifact. Preserve the existing provenance rule, unforced publication and version conflicts. Report the actual published digest and reuse decision. Keep packaging and preview lifetime outside this provider.
- [ ] Run `go test -race ./internal/imageartifact` and the affected image tests. Commit `Validate and install portable artifacts in the core image store`.

### Task 3 — Keep envelope and preview ownership in the portable service

**Files** — `internal/imageportable/service.go`, relevant tests under `internal/imageportable`, `internal/api/server.go`, constructor fixtures in `internal/commands/image_test.go`, `internal/loop/image_activation_test.go`.

**Interfaces** — `imageportable.Service{StagingRoot string, Artifacts Artifacts}` with the three methods from Tasks 1 and 2. Retain the public Preview shape and use a Result alias if convenient. Construct the local provider in the server and tests.

- [ ] Test restart across service instances, two applies of one ID to different names, a failed install followed by an explicit retry, cleanup after malformed input, staging replacement, and an export with a failing or short reader. Add a dependency guard excluding core image, database and provenance packages from the production packaging code.
- [ ] Keep outer metadata and version, destination staging permissions, strict JSON and single-file checks. Write the inner export to a temporary file under the service workspace, verify length and SHA-256 and always close the supplied reader. Use portablearchive.Write for the envelope and Stage for preview. Keep the public preview fields separate from the persisted descriptor.
- [ ] Read only generated IDs in the staging root. Coordinate concurrent applies across requests within one process. Do not consume a preview on error. Keep it after a restart. Pass file streams and descriptors to the provider and remove all direct core image, provenance, path and capability dependencies from the package.
- [ ] Run `go test ./internal/{imageportable,api,commands,loop} -run 'Artifact|Portable|Tbox|ImageArchive|ImageImport|ImageActivation'`, then `go test -race ./internal/imageportable`. Commit `Delegate runnable image work from the portable packaging service`.

### Task 4 — Verify and describe operator behavior

**Files** — `internal/api/image_archive_test.go`, affected paragraphs of `docs/docs/images/index.mdx` or `docs/docs/architecture/index.mdx`.

**Interfaces** — Same three public raw routes, content type, disposition, upload limit, JSON result envelopes and status codes. The daemon still serves the routes.

- [ ] Extend the existing real-handler test through failed apply, empty-body successful apply and consumption. Preserve gzip headers, upload limits and optional target override. Run `go test ./internal/api -run ImageArchive`.
- [ ] Describe the behavior of a preview, revalidation, explicit retry, tag and name changes and matching content. Check examples against actual responses. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Pin the portable image lifecycle at the operator routes`.

## Verification

- [ ] Check the production dependency graph, unchanged schemas, Tbox fixtures and Compose tests. Run targeted race tests, `make check`, build and both CLI version forms.
- [ ] Compare real HTTP exports, preview, error and retry after restart, reuse, changed tag and rename on empty installations to the baseline. Verify the observable digest and status for each result.
- [ ] Review the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the resulting tree and remote main.
