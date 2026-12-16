# Stores PR 4.2 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one task review per commit.

**Goal** — Give the catalog a bounded read of published image versions that works both inside the daemon and through the module SDK.

**Architecture** — The image store reads local tags. A private module route exposes the same projection to a trusted caller. The catalog pairs each source with a result by name in order. It retains source parsing, update decisions and scheduling. Pass in its SQL handle and the projection reader. No module is switched on by this change.

**Tech stack** — Go, modproto, modkit, moduleapi, SQLite, existing OpenAPI generator.

**Spec** — [Stores](../specs/2026-12-14-stores-module-design.md), section «Вызовы сборщика». Base `686a5106`.

## Global Constraints

- Follow AGENTS.md. Use a temporary base and runtime and disabled HTTP or isolated loopback. Keep tests away from the live installation. The operator prepares a clean installation. Preserve restarts. No change to deployment, database schema, versions, operator OpenAPI or UI types.
- Use TDD and capture the failing and passing result. Review the complete staged diff for owned files and run `git diff --cached --check`. Commit only owned files using a quoted heredoc with no trailers.
- Task 1 defines the contract. Tasks 2, 3 and 4 can run concurrently once those types exist. Task 5 connects them. Task 6 describes the result.

## Review Focus

- A missing pointer, an unreadable image and a valid image with no version are distinct. Failure to obtain a whole answer must not silently report missing images or start a build.
- The API accepts 1 through 512 distinct image names per batch. Only the core touches published images. A read observes each tag individually. There is no snapshot across names.
- A local checkout can contain more than 512 images and invalid names. Keep the entries sorted, keep source errors separate and never send invalid names to the reader.

---

### Task 1 — Define the projection and shared wire rules

**Files** — `internal/modproto/{consts,latest_images,latest_images_test}.go`, existing strict projection helper if shared, `internal/modkit/db.go`.

**Interfaces** — Add `PermImagesLatest = "images.latest"`, `MaxLatestImages = 512`. Add `LatestImagesRequest{Names []string}`, `LatestImagesResponse{Rows []LatestImage}`, `LatestImage{Name, Status, Version, Error string}`. Use lowercase JSON names and include all fields. Keep modproto standard library only.

- [ ] Pin exact response and row fields with missing, null, duplicate and unexpected field tests. Require one row per requested name in the exact order. Accept only `built` with a version, `error` with an error string, or `missing` and `unversioned` with neither. Reject inconsistent fields.
- [ ] Reuse existing exact-field decoding. Provide one response check `func (r LatestImagesResponse) Validate(names []string) error` for correspondence and status. Reuse the SDK timestamp layout as `modproto.TimeLayout` in modkit and later the scheduler. Retain the SDK test against the core layout.
- [ ] Run `go test ./internal/modproto ./internal/modkit -run 'LatestImage|Time|Projection|Import'`. Commit `Define the latest image projection for modules`.

### Task 2 — Read published tags in the image store

**Files** — `internal/image/{latest_images,latest_images_test}.go`.

**Interfaces** — `func (s *Store) LatestImages(ctx context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error)`. Callers supply batches of distinct valid names. Do not scan unrelated images.

- [ ] Test a mixed ordered batch containing absent, corrupt, unversioned and versioned images. Include a tag stat failure and cancellation. Check both output strings as well as status.
- [ ] Move the read semantics of `internal/stores/stores.go` detail into this method. Inspect each latest tag. When inspection fails, check TagExists. A stat failure takes precedence. Continue on a row error, stop on cancellation and return no partial batch.
- [ ] Run `go test ./internal/image`. Commit `Read latest tag versions in the image store`.

### Task 3 — Serve the private read and declare the permission

**Files** — `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/moduleapi/{api,openapi,latest_images}.go`, adjacent tests including the route matrix and `service_test.go`, generated `internal/moduleapi/testdata/openapi.json`.

**Interfaces** — Add a typed `Config.LatestImages` reader with the method from Task 2. Add private `POST images/latest` using `images.latest` and the existing trusted read path. No new grants to installed modules.

- [ ] Extend the permission and private route tests. Exercise real request validation, order, reader errors, missing reader and revocation during upload. Accept 512 names. Reject 513, empty, duplicate or invalid names, unexpected fields and oversized requests.
- [ ] Use existing `strictBody` (1 MiB), `imagecontract.ValidName`, `serveRead` and the request context. No SQL transaction. Register permission and OpenAPI like iterations/images.
- [ ] Run `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi` then `go test ./internal/{core/modulehost,moduleapi} -run 'LatestImage|ModuleCall|EveryRouteHasPermission|ModuleOpenAPI|AuthMatrix|Permission'`. Expect exactly one new private path.
- [ ] Commit `Expose latest image statuses to trusted module readers`.

### Task 4 — Add the SDK client

**Files** — `internal/modkit/{latest_images,latest_images_test}.go`, reuse the read client fixtures.

**Interfaces** — `(*modkit.Client).LatestImages` matches the Task 2 method. Use existing postRead with callTimeout and the Task 1 response validation.

- [ ] Test a mixed Unix socket result and the exact request path and body. Exercise malformed, missing, reordered, extra and inconsistent rows, core errors and cancellation. No partial result on failure.
- [ ] Implement the typed method. Keep the module import allowlist unchanged. Run `go test ./internal/modkit -run 'LatestImage|Import|ReadClient'`.
- [ ] Commit `Read latest image statuses through the module SDK`.

### Task 5 — Connect the catalog and daemon

**Files** — `internal/stores/{stores,auto}.go` and tests, `internal/commands/stores.go`, `internal/daemon/{phases,modules}.go`, daemon tests, constructor fixtures under `internal/{modkit,moduleapi,modules/tasks,onboarding}`.

**Interfaces** — `stores.New(db *sql.DB, baseDir string, reader LatestReader) *Catalog` accepts the Task 2 method through a narrow interface. Use the same image store for the private reader and local catalog where available. Keep nil database handling.

- [ ] Pin multi-batch correspondence, invalid source names, empty inventory, reader failures, source errors, update decisions and scheduler time in UTC with nine fractional digits. Add a production dependency test excluding `internal/image` and `internal/store` from `internal/stores`. Cover daemon wiring through an actual SDK read of a published image with the new route.
- [ ] In detail, skip invalid names in requests while retaining the inventory entries with status missing. Keep valid names even with source errors. Chunk in order by MaxLatestImages, validate responses and apply status, version and error. Update only when both versions are present and differ and there is no source error. Fail the read on a failed batch. Keep the existing auto schedule and result format using modproto.TimeLayout.
- [ ] Update every constructor call, including tests and the auto loop. Wire the typed module reader in daemon setup. Keep existing workflows working. No catalog queries inside the image reader.
- [ ] Run `go test ./internal/{stores,commands,onboarding,moduleapi,modkit,modules/tasks,daemon} -run 'Store|LatestImage|WorkflowSource|Onboarding|AutoCycle|ModuleAPI'`. Commit `Separate the Store catalog from core image and database types`.

### Task 6 — Describe the private image read

**Files** — `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx` and directly affected Store or image paragraphs if needed.

**Interfaces** — Describe the actual private permission, caller scope, limits, statuses, error semantics and ordering. The catalog still runs in the daemon. Do not promise a deployed Stores module.

- [ ] Check the route and permissions against the code, refresh the relevant tables and prose and check links. Run local `cd docs && npm run doctor && npm run build` without publishing.
- [ ] Commit `Document the private latest image read`.

## Verification

- [ ] Run targeted race tests, check the dependency graph and private schema diff and confirm unchanged operator schema and generated UI types. Run `make check`.
- [ ] Build and check both CLI version forms. Compare Store detail, auto selection and existing CLI and HTTP behavior to the base in separate isolated installations. Include at least 1,030 entries, invalid source names, damaged archives and bad tag paths.
- [ ] Inspect the combined diff, run `git diff --check` and complete the branch review. Push and verify both CI jobs at the tip. Rebase merge and verify the tree and remote main.
