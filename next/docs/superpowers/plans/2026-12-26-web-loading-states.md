# Web loading states implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal** Keep the Web workspace usable through first reads, model changes and message delivery.
**Architecture** Shared controls render loading states. Screens own request identity and validity, and the conversation store reconciles delivery by request ID.
**Tech stack** React, TypeScript, Vitest, Storybook and Playwright in `next/`.
**Spec** [Web loading states](../specs/2026-12-26-web-loading-states-design.md)

## Global constraints

- Work in a separate worktree. Isolate HOME, TARIBOY_BASE_DIR and TARIBOY_RUNTIME_DIR for tests.
- Preserve English labels, sizes, keyboard access and draft ownership. No new dependencies or RPC changes.
- No artificial wait for results. Static placeholders for first reads, no animation with reduced motion.
- Check staged diffs before each commit. All paths below are relative to next.

## Review focus

- A long model name must keep the submit control visible at 320, 470 and 471 px.
- A late inspection cannot re-enable another model or profile.
- A successful empty page clears retained rows even after several cursor changes.
- A late status read cannot replace a newer watch or another send.
- A follow-up during generation must keep its own delivery indicator and the next draft.

### Task 1: Shared controls and live examples

- [ ] In `ui/stories/loading.test.tsx` assert `button.disabled && button.getAttribute("aria-busy") === "true"`, unchanged accessible names, one decorative icon and a labelled first read.
- [ ] Run `npm test -- loading.test`. Expect missing controls.
- [ ] Add `busy?: boolean` to Button, Choice and SendButton in `libs/design-system/{controls,choice,composer}.tsx`. Export `Spinner()` and `Skeleton({label, rows})` through index.ts. Style in styles.css. Add component stories and use these controls in `ui/stories/loading.stories.tsx` and loading.css.
- [ ] Repeat tests and exercise Patterns/Loading at all review widths with reduced motion and a long model. Expect one icon in the affected control and no overflow.
- [ ] Commit shared controls and examples.

### Task 2: First reads, refresh and creation

- [ ] Add tests to `ui/features/threads/{pages.test.ts,session.test.tsx,create.test.tsx}`. Assert `rows.length === 0` after empty or profile change, retained effort and permission during inspection, disabled submit and only the latest valid result enabling it.
- [ ] Run `npm test -- pages.test session.test create.test` and confirm failures.
- [ ] In pages.ts retain the last page for the same profile during cursor changes. Render placeholders in `ui/workbench/studio.tsx` and launch.tsx. Anchor the form in `libs/design-system/studio.css`.
- [ ] In session.tsx and create.tsx keep controls mounted and scope last displayed fields by owner, directory and harness. Use busy on the model during inspection and the actual action during mutations.
- [ ] Repeat tests. Measure stable textarea and send coordinates through first reads and inspection with the same draft.
- [ ] Commit the thread creation and navigation changes.

### Task 3: Message delivery

- [ ] Extend `libs/conversation/src/store.test.ts` and `ui/features/threads/conversation.test.tsx` with both confirmation orders, late status read and failed refresh, follow-up, rejection and uncertain delivery. Assert one prompt, `Sending…` without Ready, next draft retained and no automatic retry.
- [ ] Run `npm test -- store.test conversation.test attachments.test`. Expect pending placement and status failures.
- [ ] Use delivery identity in `libs/conversation/src/{store,index}.ts` to request state once after confirmation if the watch has not advanced. Expose Sent or status unavailable while awaiting fresh state. Prefer newer watch data.
- [ ] In conversation.tsx render delivery at the end of Feed using Prompt and put progress in existing metadata. Preserve scrolling, first message, attachments, cancellation and recovery actions.
- [ ] Repeat tests and verify one bubble on screen before and after confirmation.
- [ ] Commit delivery changes.

### Task 4: Remaining screens and release

- [ ] Test partial search results and action feedback in `ui/playground/scenarios.test.tsx` and `ui/features/threads/permissions.test.tsx`. Check the pending action alone has aria-busy.
- [ ] Run `npm test -- scenarios.test permissions.test` and confirm failures.
- [ ] Apply shared states in `ui/runtime/provider.tsx`, `ui/workbench/{palette,servers}.tsx`, `ui/features/operations/index.tsx` and `ui/features/threads/{index,sidebar,settings,permissions}.tsx`. Update `ui/README.md` and `docs/docs/modules/ui.mdx`.
- [ ] Repeat tests. Run `make check frontend-check ui-visual-check ui-e2e`, inspect Playground, Storybook, keyboard and reduced motion. Resolve failures and review the complete diff.
- [ ] Commit, open a PR and rebase merge after all checks pass.
- [ ] From merged main follow `docs/docs/releases.mdx` in a separate release change. Run `make full-check`, merge after checks, tag, verify eight assets and stable Latest. Verify the current installation and workloads, update Core and the matching UI Host on this server, retain rollback and verify activation.
