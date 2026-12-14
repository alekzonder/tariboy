# Core package boundary

Stage 7 completes the [backend roadmap](../plans/2026-12-11-tasks-module-continuation.md) and the [core design](2026-12-07-core-and-modules-design.md). The change is a package relocation. Executables, HTTP and module APIs, configuration, file formats, installed paths and runtime behavior stay the same.

## Decision

Use the production dependencies of `cmd/tariboyd` to identify the core. Move the 51 daemon-owned package trees together under `internal/core`. Keep tests, fixtures, SQL and embedded assets with their packages. Leave command entry points, module implementations, SDK, CLI-only packages and CLI test support in place. Move the module API test harness to `internal/testutil/moduleapitest` because it imports the module SDK.

Keep the exact set shared by the daemon and the six module programs outside core. This preserves existing imports by modules, including the canonical version package. The shared set covers wire, image, workflow and file format contracts and the small common libraries those programs use. Its only permitted packages are

```text
apischema
imagecontract
imagefile
imageref
migrate
modproto
portablearchive
recurrence
refstore
rolefile
safefs
scriptproto
storeproto
taskproto
telegramproto
tidy
version
workflowproto/workflowfile
```

All names above are relative to `internal/`. Subpackages have no implicit exception. A dependency test checks compiled repository dependencies in both directions. The daemon and core packages can use core, the exact shared set, standard library and third-party packages. Module programs cannot link any core package. Existing source-level checks stay in place. Test-only imports are outside this production boundary.

## Verification

A deterministic rename and import rewrite preserves the source and artifact contents. Review deviations separately, especially source-relative test fixtures, shell checks and OpenAPI paths. Generate UI types from the relocated spec. Preserve the public and module snapshots byte for byte. Run the core-only build, final integration suite and CI on an isolated installation. No data migration or release.
