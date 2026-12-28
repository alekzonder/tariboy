# Optional Library Web UI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox syntax for tracking.

**Goal:** Deliver the existing full-width Library, prompt management and dollar completions through UI Host.

**Architecture:** Library owns the screen, sidebar entry, generated client and composer widget. UI SDK provides typed slot context. Host owns draft state, thread and agent forms. No Library commands or fallback in Core.

**Tech Stack:** React, TypeScript, Vite, Vitest, Playwright and moduleproto.

**Spec:** ../specs/2026-12-28-library-prompts-design.md

### Task 1: Deliver and verify the optional module

**Files:** Move ui/features/threads/library components to modules/library/ui/src. Modify modules/library/module.json, libs/ui-sdk/src, ui/features/threads, ui/workbench/studio.tsx, ui/stories/agents, ui/e2e/library.spec.ts and docs/docs/modules/ui.mdx.

- [x] Add failing Vitest cases for prompt creation and Unicode insertion through composer.suggestions. Run npm test -- library. Expect missing controls and insertion.
- [x] Package the existing screen with assets.ui and register sidebar.sections, catalog and composer.suggestions. Use SDK slot data for shared forms. Keep draft persistence in host and check references before insertion.
- [x] Adapt Storybook fixtures and production form to generated prompt.show/create/edit/copy/delete. Test conflicts, aliases, late responses and keyboard selection.
- [x] Use a private UI Host in Playwright. Check module availability, creation, insertion, consent, image build and disable. Inspect desktop and narrow screenshots. Document installation and SDK contracts.
- [ ] Run make full-check. Expect all gates green. Inspect git diff --check and commit with message Deliver Library and prompt completion through the UI module SDK.
