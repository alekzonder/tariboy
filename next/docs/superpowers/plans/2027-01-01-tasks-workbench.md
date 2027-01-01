# Tasks in Workbench Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver Queue Ledger as a Tasks extension and manage each agent’s Goal from its own settings.

**Architecture:** The Tasks provider supplies the entire task interface and its agent settings contribution. The host offers a typed, module-neutral slot for existing agents. The provider orders both task lists and automatic Goal candidates.

**Tech Stack:** Go, SQLite, goose, React, UI SDK, generated Tasks and Core clients, Vite, Storybook and Playwright.

**Spec:** [Tasks and Goal](../../docs/modules/tasks.mdx) and the [UI extension contract](../../docs/modules/ui.mdx). Use the selected Queue Ledger design with the changes below.

## Global constraints

- Change only next. Preserve server and profile boundaries and require a compatible Tasks API on the selected server.
- Rank by P0–P3, then signed importance ascending, then creation order and ID. Preserve existing numbers and the default 0.
- Expose Goal in the settings of an existing agent only. Keep pin and reset independent of saving agent settings.
- Give tests a temporary home, base and runtime. Never write test data on the deployment.
- Open a separate PR per stage. Wait for successful checks on the latest head and rebase merge into main.

## Review focus

- Different priorities always take precedence over importance.
- An existing database retains assignments, keys and numeric values.
- Disconnects, hidden tasks and edit conflicts must not authorize stale writes.
- Disabling the extension removes its controls. An agent’s goal cannot target another server or agent.
- The deployed extension must load from the package and show real tasks without creating records.

## Stage 1 · Ranking

- [ ] In modules/tasks/internal/store test list and candidate order for 1 vs 2, negative values, ties and mixed priorities. Check automatic selection and pinning in modules/tasks/goal_test.go.
- [ ] Run go test ./modules/tasks/... and confirm the old descending order fails.
- [ ] Change the shared query in modules/tasks/internal/store/tasks.go and update the ranked indexes in the next SQLite migration. Test upgrading and reopening a populated database.
- [ ] Update CLI help, module.json, scripts/tasks-test.sh and docs/docs/modules/tasks.mdx. Run make backend-check. Commit and open the ranking PR.

## Stage 2 · Tasks extension

- [ ] Update the selected Storybook stories. Verify the queue, forms and agent settings on desktop and mobile against the revised design.
- [ ] Add failing tests for the existing-agent settings slot and the packaged Tasks extension. Cover cross-server isolation, status restrictions, write versions, pin/reset, short pages and disconnection.
- [ ] Expose agent.settings.sections with serverId and agent in libs/ui-sdk/src/slots.tsx and ui/features/threads/agents/settings.tsx. Register the server screen, link and settings contribution in modules/tasks/ui/src/index.tsx.
- [ ] Reuse the ledger views, forms and controls from Storybook inside modules/tasks/ui. Bind the generated clients to the current connection. Read complete pages, follow updates, preserve drafts and avoid replaying writes. Test owner/access changes, transfers, comments and goal ordering.
- [ ] Declare assets/ui in modules/tasks/module.json, add modules/tasks/ui/manifest.json, workspace metadata and lockfile. Document setup and behavior. Exercise a packaged provider in ui/e2e with an isolated host, then verify removal and visual alignment. Run make check and relevant browser tests. Commit and open the extension PR.

## Stage 3 · Source release and deployment

- [ ] Run bash scripts/set-version.sh 0.932.0 from next, document compatibility and backup in docs/docs/releases.mdx, verify both CLI version flags and run make full-check. Commit and open the version PR.
- [ ] Confirm the merged revision and current operations. Run the managed make install on this server with its original configuration. Retain the private backup and prior activation.
- [ ] Verify the active source revision, enabled modules, UI catalog, Tasks entry and rendered queue using read-only checks. If activation fails, check daemon and module health and use the matching backup for rollback before any retry.
