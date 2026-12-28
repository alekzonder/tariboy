# Nested provider commands Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Support multiword subcommands from any module manifest before moving the Library group.

**Architecture:** Keep service.method routing unchanged. Command names can contain identifier segments separated by dots. The existing command path, daemon discovery and CLI catalog carry these segments without provider-specific logic.

**Tech Stack:** Go, moduleproto, commandkit, CLI.

**Spec:** [Library](../specs/2026-12-28-library-prompts-design.md), phase 4b.

## Global constraints

Only module commands may use multiple segments. Preserve tool identifiers and RPC names. A command cannot shadow a parent. Do not introduce any fallback for an absent provider.

## Review focus

- A provider cannot inject another top-level name, flags, empty segments or ambiguous commands.
- Typed and untyped commands keep the same routing and parameter validation.

## Tasks

- [ ] Add TestNestedCommands to libs/moduleproto/command_test.go and internal/cli/remote/catalog_test.go. Run go test ./libs/moduleproto ./internal/cli/remote to see rejection and missing commands.
- [ ] In libs/moduleproto/manifest.go validate each identifier and reject prefix collisions. In internal/api/api.go split the command name for discovery. In internal/cli/remote/catalog.go validate segment boundaries and retain nested paths.
- [ ] Document in libs/moduleproto/README.md. Run affected tests, make check and inspect the diff. Publish the generic capability before using it in provider manifests.
