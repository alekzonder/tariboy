# OCI Agent Images Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build, run and distribute layered agent images entirely in Go.

**Architecture:** imagekit stores deterministic OCI objects and publishes one validated tree per digest. Core pins the local digest and supplies iteration inputs to harnesskit. The operator uses the existing operations queue for registry transfers and builds.

**Tech Stack:** Go 1.26.3+, go-containerregistry v0.22.1, Linux and macOS.

**Spec:** [Approved design](../specs/2026-12-22-oci-agent-images-design.md)

## Global Constraints

Work inside next only. No Docker Engine, MCP, legacy storage or destructive migration.
Use temporary HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.
Run focused tests red before production code and green before integration.
Use VERSION 2, schema_version 4, explicit tags or latest and sha256 manifest identity.

## Review Focus

- A changed file with unchanged mtime and size invalidates the appropriate layer.
- A replacement skill hides all files from its predecessor.
- Concurrent pulls cannot expose partial files or overwrite good tags on validation failure.
- Moving a tag while an agent is idle preserves its pinned skills through restart.
- Registry credentials never enter operation output, RPC parameters or agent images.

---

### Task 1. OCI objects and registry

**Files:** libs/imagekit/{imgstore,archive,paths}, module manifests.
**Interfaces:** Keep archive.Image as the validated in-memory tree. Store.OpenReference(ref string) (archive.Image,error), Store.SnapshotDir(digest string) string, Store.Push(ctx context.Context, source,target string) (archive.Image,error), Store.Pull(ctx context.Context, ref string) (archive.Image,error). Store.PublishOCI(ctx context.Context,img archive.Image,tags []string,source,fp,parentDigest string,noCache bool) (digest string,moved []string,err error). Digests in Go use 64 hex digits, public references support sha256 prefix.

- [ ] Add TestOCIRegistryRoundTrip, TestInvalidLayer and TestConcurrentPublish. Assert digest equality, auth denial with no leaked token, unchanged tag on failure and no snapshot rewrite. Run go test ./libs/imagekit/imgstore.
- [ ] Implement native OCI files, whiteouts, layer reuse, integrity verification and atomic local refs. Keep existing store calls used by consumers, expose portable OCI layout via Store.Export(ref Ref,w io.Writer) error and Store.Import(r io.Reader,force bool) (archive.Image,error).
- [ ] Verify imagekit tests with and without go.work, review and commit.

### Task 2. Source and builder

**Files:** libs/imagekit/{tfile,build,stores}. Consume Task 1. Add build.Options.NoCache bool and Result.Digest containing the store digest.
- [ ] TestV4FromChain checks disk and local-ref inheritance, deduplication, cycles, and complete skill override. TestNoCache checks identical digest and a real rebuild. TestSameStatRewrite changes bytes only. Run go test ./libs/imagekit/{build,tfile,stores}.
- [ ] Replace extends with from and remove image_version. Recursively build paths without visible tags. Merge pinned content before PublishOCI, passing the parent digest for native layer reuse.
- [ ] Repeat tests including lock, resolver and confinement tests. Commit.

### Task 3. Agent and operations

**Files:** core/{image,agent,prepare}.go, core/internal/{image,execution}, libs/harnesskit, internal/{api,cli}.
**Interfaces:** Use Task 1 store methods and Task 2 NoCache. Add core.image.push and core.image.pull and no_cache on core.image.build.
- [ ] Add tests for two pinned agents surviving a moved tag, tamper rejection, resume without a duplicate catalog and detached registry operations. Verify failures under go test ./core/... ./libs/harnesskit/... ./internal/....
- [ ] Replace Pin copies with digest lookup. Route delivery behind a harnesskit call. Preserve tool grants and session recovery. Register all commands and progress with existing operations and remove image version fields from UI.
- [ ] Run go generate ./internal/cli/remote, rerun targeted tests and commit.

### Task 4. Shared standalone consumer

**Files:** tbox, scripts/shared-images-test.sh. Consume Task 1 export/import and snapshot API.
- [ ] Adapt shared fixture to v4, test offline OCI transfer to an empty store and explicit tagged names with slashes. Verify failure with go test ./tbox/....
- [ ] Adapt existing image commands to v4 and common snapshots, retain standalone interactive behavior and Store selectors. No new standalone registry client.
- [ ] Run go test ./tbox/... and bash scripts/shared-images-test.sh then commit.

### Task 5. Integration and deployment

**Files:** scripts, docs/docs, README.md, release pins via scripts/set-version.sh.
- [ ] Run make check with isolated paths and capture remaining v2 fixtures and storage expectations. Update them, release compatibility gates and operator docs. Exercise the real CLI against a private registry and fresh base with stub agent, repeat builds and assigned revision after a tag moves.
- [ ] Run make full-check, review git diff --check and final branch. Push and open PR, wait for required checks before rebase merging.
- [ ] From merged main cut the next minor with scripts/set-version.sh, verify and merge release via checked PR, tag next-vVERSION and verify published assets. Deploy only the verified build, preserve previous data separately and check the installation. Never test against live storage.
