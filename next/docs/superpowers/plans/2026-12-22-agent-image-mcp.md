# Agent image MCP Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Package local stdio MCP servers with roles and attach them only to the iteration using the pinned role.
**Architecture:** imagekit owns source validation, inheritance, OCI layers and snapshots. Core passes verified descriptors to harnesskit through the existing launch configuration. Harnesskit owns native configuration and process scope.
**Tech Stack:** Go 1.26.3+, existing OCI and harness libraries, Python 3 standard library for the example and isolated smoke test.
**Spec:** [Approved design](../specs/2026-12-22-agent-image-mcp-design.md)

## Global Constraints

- Work in next, use private HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and loopback fixtures. No live Claude calls.
- v5 opts into MCP. v4 stays readable without MCP. No base migration or separate grants. Never run servers at build time.
- Reuse the snapshot. No global or project config writes. Keep secrets out of images and diagnostics.
- New agents prefer session and fresh. Keep existing agent and compact record semantics.
- Follow repo review and commit rules, inspect each diff and run git diff --check.

## Review Focus

- A parent tag moves to a role with code. Reject that parent in a v4 child.
- A child replaces a server and drops a helper. Mask all inherited files of the replaced tree.
- Quoted strings and spaces in a command path or argument survive each native transport.
- An absent mode in an old row still means exec or interactive tmux.
- After reassignment and native resume a removed server must be absent.

---

### Task 1. Source, OCI and snapshots

**Files:** libs/imagekit/tfile/{tfile,marshal,from}.go, build/{build,from,fingerprint,confine}.go, archive/{archive,read,mcp}.go, imgstore/{oci,snapshot}.go and associated tests.
**Interface:** archive.Manifest.MCP []archive.MCPServer with Name, Command, ArchiveRoot, TreeSHA256 strings and Args []string. Command is relative to ArchiveRoot.

- [ ] Add failing tests in build/mcp_test.go for v5 from basic v4, a local and tagged parent, replacement, cache and malformed trees. Run go test ./libs/imagekit/... and observe v5 rejection.
- [ ] Parse explicit mcp entries, enforce the spec name and path rules, preserve v4 serialization. Hash files and executable modes and include args in metadata and cache keys.
- [ ] Build mcp/NAME trees into a separate delta layer, mask old trees, validate the resulting manifest and snapshot. Cover tampering, whiteouts, --no-cache, private registry push/pull and v4 rejection of an inherited MCP.
- [ ] Run go test ./libs/imagekit/... to green. Commit the image changes.

### Task 2. Harness adapters

**Files:** libs/harnesskit/{skills,session,catalog,launch,codex,acp,claude,mcp,mcp_test}.go and associated tests.
**Interface:** harnesskit.MCPServer{Name, Command string, Args []string}, SkillBridgeRequest.MCP and Config.MCP are []MCPServer. Command is absolute. DefaultExecutionMode(name string) string consults harness support.

- [ ] Add failing tests of PrepareImage for MCP-only images, invalid paths, reserved name collisions and unsupported adapters. Verify failure with go test ./libs/harnesskit.
- [ ] Pass descriptors for new and resumed sessions. Use tb_NAME, Codex config.mcp_servers, ACP mcpServers and Claude --mcp-config. Preserve native provider and permission settings. Test history isolation.
- [ ] Cover exec and tmux arguments, escaping, process-local OpenCode config and standalone execution, rejecting conflicting keys. Test the default mode for all adapters and preserve explicit modes.
- [ ] Run go test ./libs/harnesskit to green using fixtures. Commit adapter changes.

### Task 3. Agent launch, defaults and inspection

**Files:** core/{agent,prepare}.go, core/internal/image/store.go, core/internal/execution/launch.go, internal/api/commands.go, internal/cli/remote, tbox/internal/rundir/rundir.go and associated tests.
**Interfaces:** image.Info.MCP lists names and relative commands. image.Prepared carries the verified MCP entries and snapshot path. Use the contracts of tasks 1 and 2.

- [ ] Test creation, compact rows, updates, restart, image inspect with no arguments exposed, and delivery to a fixture harness via shim. Verify failure with go test ./core/... ./internal/cli/... ./tbox/....
- [ ] Set the new default only on creation, keep interactive and explicit modes. Pass absolute commands, update CLI help, show MCP in inspect and reject standalone execution of a role containing MCP.
- [ ] Run go generate ./internal/cli/remote and repeat the tests to green. Commit the runtime and client changes.

### Task 4. Example and integration

**Files:** store/images/example-mcp/{Tariboyfile.yaml,mcp/example/server}, scripts/agent-image-mcp.py, README.md, docs/docs/{images/index,architecture/iteration-loop,security-controls}.mdx and relevant command docs.
**Interface:** python3 scripts/agent-image-mcp.py runs a temporary private daemon using bin/ and native Codex and OpenCode.

- [ ] Add the local provider harness test first. Verify the missing example fails. Implement executable Python stdio echo with --prefix tariboy and v5 from ../basic.
- [ ] Verify actual native tool calls with unique inputs on exec and session, persistent resume, reassignment, parallel isolation, config preservation and process cleanup. Use only a local provider. Resolve adapter issues against the observed requests. Add negative tests for any corrections.
- [ ] Document trust, prerequisites, default mode, examples and limitations. Run make check, inspect diffs, commit code and tests.

### Task 5. Delivery

- [ ] Review the complete branch, resolve findings, push a PR and wait for backend-check, frontend-check and next-check. Rebase merge the checked SHA.
- [ ] From the merged commit refresh published Go module dependencies in order, use scripts/set-version.sh for a next minor release and update docs/docs/releases.mdx. Verify GOWORK=off consumers, make full-check and binary versions.
- [ ] Merge the release PR on green checks, tag the exact merge commit next-vVERSION and verify the release assets, checksums and isolated smoke test.
- [ ] Check live status before using tariboy update VERSION. Preserve format 2 state. Verify installed binaries and daemon status. Report the PRs, artifact version and test limits.
