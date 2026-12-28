# Library provider implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Allow a separately installed provider to supply checked skills and MCP references to thread operations through standard grants.

**Architecture:** Module API 1.2 separates preparation from operator confirmation. Provider calls prepare with a reference, name and a directory relative to its data root. Core checks the tree and returns a provider-qualified reference. Only an operator can use this reference with the current configure, send or launch operation. Keep the legacy catalog for the existing UI until cutover.

**Tech Stack:** Go, moduleproto, rpckit, generated clients.

**Spec:** [Library](../specs/2026-12-28-library-prompts-design.md)

## Global constraints

No raw operator path input or automatic execution. No access to history, agent management or registry credentials. Installed code runs under the host account. Preserve the thread revision, MCP approval, resume and rollback checks. Test in private temporary homes.

## Review focus

- Grants are distinct, checked at preparation and use, and tied to the active provider session.
- Dropping a module invalidates pending additions but leaves attached paths intact.
- Use only a checked source tree with the exact selected revision. A sibling path or symlink cannot escape the module data root.

### 4a. Publish resources through the Module API

- [x] In core/thread_commands_test.go add TestModuleThreadEnvironmentGrants using a provider named sample. Run go test ./core -run ModuleThreadEnvironmentGrants to see the missing method.
- [x] In core/modules.go register core.thread.prepare and core.agent.prepare with moduleMethods. In core/module_resources.go verify relative directories below the module data directory and retain a bounded set of prepared references scoped to the session. In core/thread_resources.go resolve these on operator addition and check approval and exact revision. Test revocation, tampering and reactivation.
- [x] Bump the peer minor version in core/internal/module/host.go, document grants in docs/docs/architecture/modules.mdx, regenerate peer clients and run make clients-check and make check. Commit and open a PR.

### 4b. Package the provider and commands

- [ ] Test the manifest and command matrix in modules/library/contract_test.go. Build a standard installable module with module.json, contract.go, main.go, go.mod and generated clients following Tasks. Exercise the provider with a temporary module data directory, including read-only sources, catalog editing and Git.
- [ ] Move the existing catalog and Source registry behind the provider. Keep a single Local Image Store. Use reviewed build inputs and standard method grants for image operations. Test permission denial, operator CLI and standalone builds.
- [ ] Coordinate command ownership and the existing full-width Library screen with the UI cutover. Verify make build-module library, make clients-check and make check before PR.
