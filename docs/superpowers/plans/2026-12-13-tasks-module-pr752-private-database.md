# Store Tasks data and snapshots privately

**Goal** — prepare a private SQLite database that the module process can own. Preserve the final Tasks schema and prepare the backup path. Keep the existing embedded service active on the original database.

**Architecture** — use the SDK migration runner, one writer, a separate read-only pool, explicit SQL for trigger installation after loading and a short-lived source connection for consistent backup. No changes to the general SDK database defaults or archive protocol.

**References** — [design](../specs/2026-12-13-tasks-module-pr752-private-database-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-private-database` from `e61dff10`. Follow AGENTS.md. Use focused failing tests before production code and temporary isolated `TARIBOY_BASE_DIR`, `TARIBOY_RUNTIME_DIR` and `TARIBOY_HTTP_ADDR=127.0.0.1:0`. No user databases, configuration, tokens, backup paths or live listeners.
- Keep the work under `internal/modules/tasks`. Reuse SDK types, existing store test fixtures and migration conventions. Only tests may see an isolated core fixture. No new production imports from core or across the family boundary. Preserve 0/1/0. Keep distinct the host-provided file roots and private module workdir.
- No active Tasks handover, manifest grant, process switch, public API, script change, version bump, core schema modification or default queue creation. Build and verify the storage functions for the importer and module startup without changing embedded ownership. No second database on normal startup.
- Run the named focuses and `go test -p 2 -count=1` on affected packages. Run focused race tests serially. The controller handles aggregate checks. Inspect staged hunks and run `git diff --cached --check` before committing without trailers.

---

### Task 1: Open the database with private files and independent readers

**Files:** `internal/modules/tasks/database.go` and `database_test.go`, with a test-supplied migration filesystem until Task 2. Do not ship a dummy migration.

- [ ] RED — under a controlled umask of 022 in a subprocess, open a fresh test database through the current SDK. Verify database, WAL and SHM modes while open. Reproduce the unsafe default without changing process-wide flags in a shared test. Prove a blocked writer does not block the pool. Check all readers, including four concurrent pinned connections and a write after trying `query_only=OFF`. Include paths with spaces, apostrophe, +, #, %, ? and &.
- [ ] Reject relative or non-private roots, links, nonregular files and unsafe file modes before opening SQLite, including WAL, SHM and the rollback journal. Check the current UID and single link count for files. Reject orphan sidecars. Permit an existing symlink prefix above the workdir. Do not truncate or chmod an existing database or redirect access. Exclusively precreate a missing `tasks.db` with 0600. Reuse `modkit.OpenDB` and its migration runner. Open up to four readers on the exact escaped path using `mode=ro`, `query_only=1`, foreign keys and a bounded busy timeout. Check settings on real pooled connections.
- [ ] Close all resources on initialization failure and normal shutdown. Preserve errors. Reopen cleanly after each failure. Verify WAL, one writer, committed data only, read-only concurrency, repeat opens and no hidden file at an unescaped prefix.
- [ ] GREEN — `go test -count=1 ./internal/modules/tasks -run 'Database|Reader'` plus package and focused race suites. Commit `Open a private Tasks database and independent readers`.

### Task 2: Preserve the full Tasks schema

**Files:** module SQL migration, trigger definitions outside migrations, embedding code and parity tests under `internal/modules/tasks`.

- [ ] RED — compare with a fresh fully migrated core fixture. Include all 30 tables, 33 explicit indexes, 14 AUTOINCREMENT counters, eight triggers and all keys, collations, defaults, expressions, partial conditions and constraints. The only omitted relation is `task_agent_pool_members.agent` to `agents.name`. Check the retained pool reference and enumerate every internal foreign key. Include legacy compatibility tables even when empty. Compare sqlite_schema SQL and PRAGMA index_xinfo, compare FK relations independent of ordinal IDs and count AUTOINCREMENT declarations separately from actual sequence rows.
- [ ] Create only the tables and indexes using migration SQL. Keep one source for trigger definitions and execute it inside a caller-owned transaction when finalizing the import. Do not enable triggers before loading rows. Do not apply a migration or install triggers again on an ordinary reopen. Ensure production code is reachable through storage initialization or importer-facing methods, without dead registrations.
- [ ] Verify integrity, foreign keys, rollback and reopen. Check that inserting a migrated task before its historical visits cannot recalculate the saved owner. Verify the triggers after finalization against insert, update and deletion fixtures. Exercise normal service reads and writes with a synthetic agent source against the private database after simulated completion.
- [ ] GREEN — run schema, trigger and migration tests, the module packages and focused race tests. Commit `Create the Tasks schema and defer trigger installation until import`.

### Task 3: Take a consistent snapshot while writes continue

**Files:** private database snapshot implementation and tests under `internal/modules/tasks` and continuation roadmap.

- [ ] RED — demonstrate snapshot mode under 022 and a bounded reader while a transaction is writing. Verify the copied database includes the preceding commit in WAL and excludes uncommitted changes. Test cancellation, symlink, invalid or occupied directory, missing source and attempted overwrite. Preserve unrelated files.
- [ ] Require an absolute, empty, private destination directory. Exclusively create `tasks.db` with owner-only access. Use `VACUUM INTO ?` with a separate bounded `mode=rw` connection to the same escaped source file. Bind the raw absolute destination path as a parameter. Recheck source identity and respect cancellation. Remove only the incomplete file with the same identity as the one this operation created. Return the path to the caller. Only the request type is defined by the SDK. A future hook will return a local {path} result as in Scripts. Reject new copies at shutdown and drain outstanding snapshot connections before closing. Test close during a copy and requests after close. Do not register this hook in embedded Tasks.
- [ ] Reopen and check the copy, data, trigger definitions, indexes, counters and integrity. Prove the snapshot did not block the active writer from committing and that a second request never overwrites a previous snapshot. Document the future hook registration order and readiness gate in the roadmap.
- [ ] GREEN — run snapshot, database and affected package tests and focused race tests. Commit `Snapshot private Tasks data through a separate SQLite connection`.

## Integration and landing

- [ ] Check `git diff --check e61dff10` and inspect the whole diff. Confirm 0/1/0, exact wire snapshots, version, no new process or grant. Compare schema and file modes on newly created and reopened private files. Run `make backend-check` for Go and embedded SQL only, `make check` for mixed changes and full verification per AGENTS.md if scope expands into end-to-end scripts, packaging or Desktop behavior.
- [ ] Review the branch and resolve findings. Push, open a PR, verify both CI jobs on the reviewed SHA before rebase merge, fast-forward and push main, compare tips. No release.
