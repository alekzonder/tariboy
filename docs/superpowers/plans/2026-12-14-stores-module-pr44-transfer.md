# Stores PR 4.4 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Transfer a runnable image between the core and the packaging service over the private callback socket while preserving the operator API.

**Architecture** — The SDK implements the three methods of `imageportable.Artifacts`. Core handlers use the same local `imageartifact.Service` as the operator routes. Export streams from the captured image. Validation and install upload the file again, since core stores neither previews nor paths. The current public routes continue to use their in-process provider.

**Tech stack** — Go, HTTP over the existing Unix callback socket, modproto, modkit, moduleapi and the existing OpenAPI generator.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Переносимые образы и инструмент агента». Base `04299a13`.

## Global Constraints

- Follow AGENTS.md. Use a temporary base and runtime and disabled HTTP or isolated loopback. Keep tests away from the live installation. The operator prepares a clean installation. No change to deployment, database, version, public formats or operator routes.
- Use TDD and capture the failing and passing result. Review complete staged changes and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Add only POSTs under the private module API. `images/export` takes JSON with `ref` and returns a binary body. `images/validate` and `images/apply` take a binary body and return normal typed JSON success or error envelopes. The validate result confirms `valid: true`, apply returns ImageInstallResult. Require `images.portable` for the trusted Stores process only. No installed module is granted this permission here.
- Use one binary representation on the socket. Content-Type is `application/octet-stream` with a known Content-Length. A four-byte unsigned big-endian metadata size precedes a strict UTF-8 JSON object and the exact compressed artifact. Metadata has `artifact` with all ImageArtifact fields. The apply request also has `target`, a string that may be empty. Use the established 16 MiB service request limit for metadata and an independent 64 MiB image limit. Keep raw archive bytes out of JSON. Preserve public envelope limits.
- Task 1 defines the representation. Tasks 2 and 3 consume it independently. Task 4 connects both to the production daemon and tests the actual service. Task 5 documents the result.

## Review Focus

- No paths or import IDs travel over this interface. The socket transfers the inner runnable bytes. Preserve exact compressed SHA-256 and ordered capabilities separately from the image digest.
- Fail on truncated, oversized or inconsistent input before publication. Do not retry or follow redirects after a possible write. An unknown outcome must be explicit to the caller.
- Time spent validating a file or waiting for the target lock is separate from network I/O. Bound uploads and downloads. Observe disconnect, caller cancellation, token lifetime and shutdown before publication. Never hold a publication lock across socket I/O.

---

### Task 1 — Share the artifact framing contract

**Files** — `internal/modproto/{consts,image_artifact,image_transfer,image_transfer_test}.go`, `internal/image/portable_validate.go` only to share the existing size constant.

**Interfaces** — Add `PermImagesPortable`, `ImageExportRequest{Ref string}`, `ImageValidationResult{Valid bool}` and the shared constant `MaxImageArtifactBytes`. Use `ImageTransferHeader(artifact ImageArtifact, target *string) ([]byte, error)` for prefix and metadata, and `ReadImageTransferHeader(r io.Reader, contentLength int64, apply bool) (ImageArtifact, string, error)` leaving raw bytes to the caller. A nil target means export or validate. Retain the existing ImageArtifact, ImageInstallResult and image.MaxPortableImageCompressed values. Make the framing functions usable from both SDK and server.

- [ ] Pin the exact metadata and byte order, both limits, exact Content-Length arithmetic, short frames, absent, null, duplicate, wrong-type or unexpected fields, wrong-direction target and empty capability list. Check that the installation and validation success types decode without silently accepting absent fields.
- [ ] Use existing exact field decoding, bounded metadata and streaming readers. Do not allocate an archive in framing code. The existing provider on upload and packaging service on download verify the actual number of bytes and SHA-256. Keep modproto standard library only.
- [ ] Run `go test ./internal/modproto ./internal/image ./internal/imageartifact`. Commit `Define bounded binary transfer for runnable images`.

### Task 2 — Handle the three private image operations

**Files** — `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/moduleapi/{api,openapi,image_transfer}.go`, adjacent tests, generated `internal/moduleapi/testdata/openapi.json`.

**Interfaces** — Typed `Config.ImageArtifacts` with the three provider methods. Add `(*API).PrivateHandler() http.Handler` marking only callback listener requests. Keep existing ServeHTTP mounts unchanged. Use trusted module provenance plus the exact caller name and grant at manifest admission and dispatch.

- [ ] Test the private handler, ordinary mount, wrong caller, absent grant, malformed frames, unavailable service, revocation during upload, stopping and cancellation. Check non-JSON success content and typed errors. No edits to existing installed manifests. Leave current grants unchanged.
- [ ] Integrate with route registration. Use request context, strict body and bounded I/O, including early refusals. Use a separate transfer deadline for large bodies, and avoid buffering the archive twice. Recheck live identity after upload. Propagate lifetime cancellation to the provider while it waits on locks. Keep precise errors for the public packaging service, bounded by the existing error limit. Never report success on a short export.
- [ ] Document binary directions in generated module OpenAPI as `application/octet-stream` with a binary schema. Extend the permission and snapshot tests. Run `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi` then `go test ./internal/{core/modulehost,moduleapi} -run 'Artifact|Transfer|EveryRouteHasPermission|ModuleOpenAPI|AuthMatrix|Permission'`. Expect three new private paths.
- [ ] Commit `Serve portable image operations on the private callback socket`.

### Task 3 — Implement the SDK transfer methods

**Files** — `internal/modkit/{image_transfer,image_transfer_test,client}.go`, reuse existing request and service error helpers as needed.

**Interfaces** — Add OpenImageArtifact, ValidateImageArtifact and InstallImageArtifact to the concrete Client with the exact provider signatures. Keep Core unchanged. The caller closes the export stream, retains ownership of upload files, and receives a typed service error for a valid failure reply.

- [ ] Use Unix tests for successful transfers, exact response headers and lengths, malformed replies, cancellation, early close, redirects and ambiguous failure after sending a request. Count provider tries. Empty target and false reuse are valid, missing success fields are errors.
- [ ] Use the existing authenticated direct RoundTrip and caller context, with explicit transfer deadlines. Keep export context alive until EOF or Close. Use `io.MultiReader` with the header and body, exact Content-Length on upload, and an independent 30-second transfer timeout on the client. Check status and binary framing before returning the stream. Bound error and JSON success reads. Do not retry.
- [ ] Run `go test ./internal/modkit -run 'Artifact|Transfer|Import|ReadClient'`. Commit `Transfer runnable images through the module client`.

### Task 4 — Wire the provider and exercise the complete lifecycle

**Files** — `internal/daemon/{daemon,phases,modules}.go`, focused daemon tests, related constructor fixtures and provider construction where shared with the existing raw handlers.

**Interfaces** — Private callback listener alone mounts PrivateHandler. Reuse the image store, provenance and current external module resolver from production. The existing public handlers run locally.

- [ ] Test an actual Unix client on the daemon API as provider for the portable packaging service. Compare export, validation, apply, rename, reuse, a changed staged file, module removal and failed publication. Include a deterministic alternating-tag test through the SDK. Open the export before moving the tag, then finish the old stream and verify both generations in turn. Confirm errors remain useful, closing the stream cancels the request and a lost acknowledgment is never replayed.
- [ ] Supply the provider and private listener. Keep current startup modes, global module mount and operator behavior. Check for dependency cycles and guard changes with tests.
- [ ] Run `go test ./internal/{daemon,moduleapi,modkit,imageportable,imageartifact} -run 'Artifact|Transfer|PrivateAPI|ImageArchive|ModuleAPI'`. Commit `Connect the private image provider to daemon startup`.

### Task 5 — Document private binary operations

**Files** — `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`, affected contributor guidance if necessary.

**Interfaces** — Explain transfer directions, media type, frame, limits, close responsibilities, trusted caller, error/status handling, timeouts and deployment boundaries.

- [ ] Verify all documented paths against generated schema, links against rendered output and lifetime rules against tests. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Document private transfer of runnable image archives`.

## Verification

- [ ] Check unchanged operator schema, generated UI types, installed manifests and previous private paths. Test complete transfer and failure behavior with targeted race runs. Check exact image limit and one over. Run `make check`.
- [ ] Build and check both CLI version forms. Compare real operator export, validation, apply after restart, failed retry, rename, reuse, simultaneous requests and changed staged files on isolated installations.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the tree and remote main.
