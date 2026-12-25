# Codex session image skills implementation plan

> **For agentic workers:** Use superpowers:executing-plans for these steps.

**Goal** — Let Codex discover pinned image skills for one agent session process.

**Architecture** — HarnessKit defers the existing catalog until the App Server
handshake establishes whether native discovery worked. Core and shim continue
to pass the launch config privately and bind the session before sending input.

**Tech stack** — Go 1.26, Codex App Server over stdio, Python Responses fixture.

**Spec** — [Session skills](../specs/2026-12-25-codex-session-skills-design.md)

## Global constraints

Work from next/. Keep the existing 8000-character fallback, CLI modes, home
directories, project settings, proxy and permission checks. Use disposable
homes, base and runtime directories and private listeners for tests.

## Review focus

- A same-name skill elsewhere must not satisfy the image check.
- A disabled or missing entry requires clearing the partial setup.
- A failed reset or disconnected server must stop before the prompt.
- Resume, fork and steering must never duplicate the manual catalog.
- Parallel agents sharing a working directory must retain their own skills.

### Task 1. Session adapter

**Files** — libs/harnesskit/{skills,session,codex,codex_skills,skills_test,codex_skills_test}.go.
**Interface** — Config.PrepareImage retains the root, names and first-only
PromptPrefix in SkillLaunchConfig. (*Session).configureCodexSkills(ctx context.Context, c Config) error
runs between initialization and the thread request.

- [ ] Change TestImageSessionResume to expect prompt == "current" for both starts.
  Add TestCodexSessionSkills with a fake server asserting the exact root, cwd,
  forceReload, set/list/reset order, thread method and first input. Include
  unsupported methods, wrong path, disabled/incomplete lists, failed reset,
  disconnect, no skills and a follow-up.
- [ ] Run go test ./libs/harnesskit -run 'ImageSessionResume|CodexSessionSkills'
  and observe the premature catalog or missing skill requests.
- [ ] Defer only Codex session catalogs, check enabled names and exact paths
  in skills/list, clear unverified roots and apply fallback once at turn/start.
- [ ] Run go test -race ./libs/harnesskit/... ./core/shim ./core/internal/execution
  and GOWORK=off go test -C libs/harnesskit ./... to green. Commit the adapter.

### Task 2. Real delivery and documentation

**Files** — scripts/agent-image-mcp.py, libs/harnesskit/README.md,
docs/docs/{architecture/iteration-loop,development}.mdx.
**Interface** — real Codex 0.180.0 and OpenCode 2.6.6 with a local Responses server.

- [ ] Run the existing fixture against make build-core and confirm its unconditional
  Codex catalog assertion fails on a native session.
- [ ] Assert fresh model input contains image metadata without the manual catalog,
  exec retains the catalog, and resume and fork introduce no duplicate.
  Distinguish parallel and reassigned images and preserve MCP and config assertions.
- [ ] Run python3 scripts/agent-image-mcp.py to green. Document verified versions
  and fallback rules. Run make check and git diff --check. Commit.

## Delivery

Review the complete diff. Rebase merge the feature PR after successful checks.
From merged main pin published HarnessKit in go.mod and core/go.mod, use
bash scripts/set-version.sh for the next minor and update docs/docs/releases.mdx.
Run make full-check, both CLI version forms and the published consumer check.
Rebase merge the green release PR and tag the merged commit. Verify the eight
assets and stable Latest, inspect active work, update this managed installation
and verify the daemon, binaries and rollback target.
