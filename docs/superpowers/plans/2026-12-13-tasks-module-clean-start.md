# Tasks clean start implementation plan

**Goal** — Initialize the private Tasks store from its own schema. Remove the unused legacy transfer and keep normal restarts and agent reference reconciliation.

**Design** — [Clean start](../specs/2026-12-13-tasks-module-clean-start-design.md) supersedes older data transfer requirements. See the [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Branch `tasks-module-clean-start` starts at `6ad3adb6` after #402. Use AGENTS.md, Semble and isolated temporary homes, base and runtime directories. Set `TARIBOY_HTTP_ADDR=127.0.0.1:0` or disable HTTP. Never touch live data or listeners. The operator owns any cleanup.
- Keep embedded Tasks unchanged in both modes. Keep the 0/1/0 dependency boundary, CLI and HTTP contracts, prompt and generated artifacts, permissions, versions, shared SDK and Scripts. Never publish a private writer or enable a new grant here.
- Use the existing SDK workdir lock and database opener. No old data copying, receipt checks, automatic deletion or upgrades. Distinguish an ordinary restart from a first start. Preserve the installation check before allowing a service to update references. No SQL connection across calls to the core.
- Add a failing test before the implementation, verify its cause, then repeat for green. Run the affected packages and focused race tests. Inspect the complete staged diff and `git diff --cached --check` before committing without trailers.

### Task 1 — Initialize the private store directly and remove the Tasks importer

**Files** — `internal/modules/tasks/{database*,handover*,pool_references*,remove_check_test}.go`, private schema SQL and trigger definitions. Keep shared API code unchanged.

- [ ] Prove that a fresh store needs all eight triggers immediately and has no import tables. Use an isolated authenticated two-store fixture with no legacy grant. Assert normal service startup with no handover calls or receipts and zero copied core rows. Refuse an unverified installation before touching references. Run `go test -count=1 ./internal/modules/tasks -run 'DatabaseSchema|DatabaseTrigger|Private|PoolReference'` against the previous behavior.
- [ ] Fold the private schema, local pool identities and triggers into the existing initial schema under the SDK opener. Remove transfer-only state, finalization and the unused Tasks importer. Start private pool reconciliation from local state with the existing installation check, context, reader, client and error propagation. Preserve shared storage, the Script module, snapshots and workdir lock. No new migration.
- [ ] Create only agent state on the core side and Tasks state on the private side of the fixture. Remove tests specific to the cancelled importer. Preserve independent tests for real initialization, reopen, triggers, outbox retry, workflow handling, recovery from lost replies, multiple pools, identity drift, cancellation, process interruption, removal and restart. Use direct private seeds or existing service calls. Keep the SDK lock and real socket fixture reusable.
- [ ] Verify ordinary creation, writes and two reopens with no shared Tasks reads. Repeat focused tests and run `go test -p 2 -count=1 ./internal/modules/tasks/...` and `go test -race -p 1 -count=1 ./internal/modules/tasks -run 'DatabaseSchema|DatabaseTrigger|Private|PoolReference|RemoveCheck'`. Commit `Create a self-contained Tasks store on first start`.

### Task 2 — Document first start and ordinary recovery

**Files** — `docs/docs/architecture/{modules,state-model}.mdx` and related fresh-start references in product documentation, plus the continuation roadmap.

- [ ] Describe fresh database initialization, automatic trigger setup, service readiness and the limits of the isolated fixture. Remove references to future Tasks imports, seeding or handover. Preserve the actual Scripts behavior, current embedded operation and ordinary restart semantics.
- [ ] Check the relevant references and inspect the staged diff. Commit `Document fresh Tasks initialization and restart behavior`.

## Integration and landing

- [ ] Verify 0/1/0, both modes, unchanged contracts, fresh start and restart, affected packages and isolated `make check`. Resolve important findings, check the entire diff, require both CI jobs on the reviewed SHA and rebase merge to main. Continue with steady-state Goal reconciliation.
