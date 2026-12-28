# Thread environment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Keep selected Skills and approved stdio MCP servers available across resume without per-thread copies.

**Architecture:** Core persists private server paths alongside the existing thread selection. harnesskit translates them into native launch parameters. The existing per-session process, unload and resume machinery stays in place.

**Tech Stack:** Go, SQLite, Codex App Server, OpenCode ACP.

**Spec:** [Library and Prompts](../specs/2026-12-28-library-prompts-design.md), stage 3.

## Global Constraints

Use private test bases and synthetic providers. Do not expose server paths in the public environment response. No new public path inputs, migrations or changes to the TUI. Keep independent checks on source type, MCP approval and iteration delivery.

## Review Focus

- A selected Skill must not reveal a sibling or nested Skill.
- Removing a source must block a pending launch without preventing explicit detach.
- A modified MCP executable must lose approval.
- A new thread must not inherit another thread's tool process.
- Changing a Skill in place must be visible after resume and must not expose private paths through RPC.

### 1. Harness preparation

- [x] Add TestSelectedSkillDirectories in libs/harnesskit/skills_test.go. Require different absolute directories in Codex and OpenCode, no shared parent. Run go test ./libs/harnesskit before changes.
- [x] Extend SkillBridgeRequest with per-name directories, retain existing image paths as defaults. Use exact paths in skills.go and codex_skills.go, expose a combined run-local symlink directory only for adapters requiring it. Preserve per-session MCP config and native process isolation.
- [x] Test Codex canonical paths and OpenCode config. Verify the pinned image suite and commit.

### 2. Persist references

- [x] Change TestThreadResourcesIsolation and MCP tamper coverage in core/thread_resources_test.go. Exercise editing and deleting files, private storage, reopening Core without the catalog and new-thread isolation. Run go test ./core -run ThreadResources to observe failure.
- [x] In core/thread_resources.go keep private locations in stored JSON only. Replace Pin and merge copies with direct validation of skill name, metadata, size, path and executable revision. Remove filesystem rollback hooks from threads.go and loop.go. Use current verified files for image drafts. Keep read-only source access after module shutdown.
- [x] Run affected tests, make check and scripts/agent-image-mcp.py with isolated real binaries. Document behavior in state-model and iteration-loop. Review, commit and wait for PR checks before rebase merge.

Review found that a Source refresh could replace an approved MCP executable
after verification. Keep one snapshot per approved revision and verify both
the source and snapshot at launch. Skills remain direct references.
