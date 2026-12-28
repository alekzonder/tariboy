# Library Markdown prompt implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Read revisioned Markdown prompts across Sources and manage independent local copies via module commands.

**Architecture:** Library owns Markdown parsing via promptkit and supplies metadata during catalog enumeration. The shared catalog owns pagination and source lookup. Only My Library accepts writes. Module commands use the same validated invocation and generated clients as other Library operations.

**Tech Stack:** Go 1.26, os.Root, promptkit, commandkit, moduleproto, generated Go and TypeScript SDKs.

**Spec:** [Library prompts](../specs/2026-12-28-library-prompts-design.md).

## Tasks

- [ ] Add lifecycle and confinement tests in modules/library/prompts_test.go. Run go test ./modules/library and verify failure before implementation. Cover malformed and duplicate names, stale references, unsafe paths and an unchanged external original.
- [ ] Implement modules/library/prompts.go and a catalog metadata callback in libs/resourcekit/catalog/catalog.go. Verify individual revisions and file sizes. Use the existing source lock, exclusive creation and atomic replacement. Keep bodies out of search results and reject oversized RPCs.
- [ ] Register show, create, edit, copy and delete in modules/library/module.json and contract.go. Generate clients and check exact invocation permissions. Exercise CLI stdin with shell redirection via an explicit generic command field. Do not add a Library dispatch path.
- [ ] Extend scripts/library-test.sh, update docs/docs/reference/commands.md, state and security guidance. Run make check and standalone module tests. Inspect the diff, review, publish pins, and merge by rebase after CI.
