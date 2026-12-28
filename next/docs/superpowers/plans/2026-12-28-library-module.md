# Optional Library module implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Supply every Library command through an installed provider using moduleproto.

**Architecture:** Move the catalog and Source registry out of Core and imagekit. Use the existing command descriptions as manifest data. Register operator-only typed services with the standard invocation envelope. Existing Web UI consumes the generated provider SDK until its screen moves to UI Host.

**Tech Stack:** Go, moduleproto 1, commandkit, generated Go and TypeScript clients.

**Spec:** [Library](../specs/2026-12-28-library-prompts-design.md), phase 4.

## Global constraints

Remove built-in Library commands in the same cutover. No module name checks in CLI or daemon. Core owns installed images and credentials. Use the data root of the module for My Library and external Sources. No migration of old data.

## Review focus

- An absent provider leaves no Library CLI paths or public service. The standalone image commands continue working.
- No raw resource paths on operator RPC. Confirm MCP separately and preserve both grant scopes.
- Keep source editing confined, validate the revision of an image and each local parent and preserve replacement digest guards.

## Tasks

- [ ] Write internal/api/library_test.go absence checks and modules/library/contract_test.go for typed commands and caller identity. Observe failures before editing.
- [ ] Move catalog and registry files, update go.work and independent build checks. Implement modules/library/module.json, contract.go and main.go. Test with go test ./modules/library/... and make build-module library.
- [ ] Replace internal/api/library.go commands with module discovery. Preserve thread environment RPCs. Regenerate clients, command metadata and help. Adapt ui/features/threads/library/api.ts and browser fixtures to the module client.
- [ ] Exercise installation, discovery, prepare, disable, CLI and browser in isolated bases. Run make check, examine generated diffs, review and submit PR.
