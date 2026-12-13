# Import Tasks data and resume interrupted acknowledgements

**Goal** — move a frozen set of Tasks tables exactly once in an isolated rehearsal, with safe restart at every commit boundary. Keep production ownership with the daemon until the process switch.

**Architecture** — import in dependency order through the strict handover adapter from `modkit.Env.Core`. Stage one page at a time in the private SQLite database. Commit each table, counter and mark together. Install triggers, check integrity and commit local readiness before sending the first acknowledgement. Resume the acknowledgements without running effects twice.

**References** — [design](../specs/2026-12-13-tasks-module-pr753-import-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-import` from `0266b29e`. Follow AGENTS.md. Start each behavior with a failing test. All tests under fresh temporary `TARIBOY_BASE_DIR`, `TARIBOY_RUNTIME_DIR` and `TARIBOY_HTTP_ADDR=127.0.0.1:0`. Synthetic data only, no live or user database, settings, credentials or sockets.
- Keep production under `internal/modules/tasks`. Preserve the 0/1/0 boundary, version, routes, generated files and existing embedded behavior. No production table grants, no switch, no release, no scripts changes. Authorize the test-only recipient on its private API only in nonparallel tests. Do not copy SQL definitions from the old database at runtime. No HTTP with a database connection checked out. No untrusted identifiers or row values in SQL or diagnostics.
- Run the named focuses and `go test -p 2 -count=1` on affected packages. Run focused race tests serially. The controller handles aggregate checks. Inspect all staged hunks and run `git diff --cached --check` before committing without trailers.

---

### Task 1: Load a table without losing keys or precision

**Files:** module handover implementation, tests and local import metadata migration under `internal/modules/tasks`.

- [ ] RED — exercise a page with a large integer, REAL including integer notation, text with NUL, empty value and SQL NULL. Include invalid types, missing nullable columns, zero or null automatic keys, unexpected or malicious names, invalid cursors and missing counters. Require no durable final rows and no acknowledgements on failure. Use a fake that probes the same single writer on every remote call.
- [ ] Define and test the ordered set of 30 names and the 14 counters against the private schema. Use local column definitions to check exact keys, types and required values before insertion. Require `json.Number` for numeric cells. Keep rowid as a transport cursor unless it is an explicit column. Never allow SQLite to implicitly allocate a missing primary key or coerce a nonsensical cell.
- [ ] Add a second private migration for the per-table import and confirmation marks and the single readiness mark. Keep metadata out of the set of imported tables. Update the schema parity test to explicitly account for those additional tables and the second migration. Keep exact assertions for all domain objects and assert no other table is present. Prove a reopen from migration 1 preserves data and adds no false readiness.
- [ ] Load each page into private disk-backed staging in its own local transaction. Check cancellation, cursor progress on all nonempty pages, continuation, empty initial page, done and first-page counter. Restart the entire current table from zero after a compaction conflict, including staging and sequence. Bound attempts at three. No retries for malformed input or ordinary errors. Recreate the API mid-pass, test first-page conflicts and exhaust the three-attempt budget. Simulate a crash after a middle page and resume with clean staging.
- [ ] Require empty unmarked final tables and no prior conflicting allocation state. Commit one table using deferred foreign keys. Include reparented children arriving before parents, missing parents, unique index conflicts and a real deferred-FK commit failure. Close and reopen the database to check durable rows, marks, staging and counter. Recreate staging on retry after rollback or cancellation. Restore the exact high-water mark including deleted tails and empty tables. Reject any sequence below the maximum ID. Drop staging and record the local table mark in the same commit.
- [ ] GREEN — handover tests including race focus, local schema tests and module packages. Commit `Stage Tasks handover pages and commit one complete table at a time`.

### Task 2: Guard local readiness and restart only unfinished work

**Files:** module import coordinator, database finalization and crash tests.

- [ ] RED — reopen after every table, partially restore an unready local copy after several matching core acknowledgements and remove individual local marks from a ready copy. Reject mixed histories. Verify zero readiness callbacks, effects, acknowledgements or snapshots on invalid startup.
- [ ] While not ready, require that the core has not accepted any acknowledgement, including for previously marked tables. On a resumed pass check those with a first-page probe. Require imported marks to be an exact prefix without gaps, no triggers or local confirmations before readiness and no leftover staging outside the current table. Skip reloading marked tables. Never continue a partially staged table. Assume the same frozen source and destination history across all attempts. No present wire field proves identity. A durable pairing check before activation is a PR 7.8 prerequisite.
- [ ] In one transaction check the full set of marks, install exactly eight triggers, verify integrity and foreign keys, and commit local readiness. Reopen before and after the commit and check no triggers were active during loading. Check all marks and triggers on every ready reopen. No acknowledgement before successful local finalization.
- [ ] Store per-table remote confirmation locally after each successful POST, apart from the local import mark and the global ready mark. On ready reopen check all previously confirmed tables with GET(0,1) before posting any pending ones. Require done without scanning the legacy rows for those already confirmed. Enforce a confirmed prefix. Probe the remainder serially before posting. Reject a later unexpected remote mark before sending new confirmations. Give each probe the same three attempts for a real compaction conflict. Only the first pending table can have an ambiguous POST outcome. Test missing remote marks after partial and full completion, including newer local rows. Never recreate a lost remote mark. Use idempotent POSTs for pending tables only. Treat an unknown outcome as possibly accepted. Handle cancellation, partial success, malformed 2xx, lost responses and process death between remote and local commits. Avoid rescanning old data on normal restarts. Return success only when every acknowledgement is confirmed. Never call an external service with the database writer held. Check that the normal ready path cannot silently discard newer local rows.
- [ ] GREEN — focused crash and recovery tests on real files, including race tests and affected packages. Commit `Finish Tasks import atomically before confirming ownership`.

### Task 3: Rehearse a full authenticated migration

**Files:** module integration tests and fixtures, continuation roadmap, owning architecture documentation if needed.

- [ ] Build a synthetic legacy database with all tables populated, nontrivial cursors, idempotency state, aliases, trigger-maintained columns, pending mail and outbox actions, source keys, overlapping IDs, a large comment ID, queue credentials and active runs. Exercise the real authenticated Unix API and SDK. Use a test-only grant. Exercise an empty installation, deleted tails, multibyte values and many small pages. Include another pass through a large table and a forced compaction restart. Check the names and count of every touched table and confirmation.
- [ ] Prove the checks detect a missing field, a damaged value and a failed acknowledgement. Reopen and compare all columns, order of generated IDs, trigger actions, integrity and the eight trigger definitions. Simulate initial post-import service startup twice in isolation. Verify pending effects, key migration, queue and image initialization, record adoption and replay protection. Assert no direct read of the legacy database by the production importer.
- [ ] Test verbatim transfer of pending close requests with permanent failures, retry fields and invalid JSON. Retain the indefinite retry policy and document that delivery uses one core cursor per module, independent of the legacy ingress table. Require explicit close results and a deduplication retention decision before activation. Document rehearsal results, freeze requirement, intentional deletion ambiguity, unsupported downgrade and the remaining switch prerequisites. Verify fixture files contain synthetic data only. Commit `Rehearse Tasks handover across a real module socket`.

## Integration and landing

- [ ] Inspect all changes and `git diff --check 0266b29e`. Confirm 0/1/0, exact wire snapshots, version, no active grant or second writer. Run isolated `make check` for the migration boundary. Run the independent 30-table rehearsal, targeted race tests and restart probes. Apply AGENTS.md full verification if the diff reaches end-to-end scripts, packaging or Desktop behavior.
- [ ] Complete branch review, resolve findings, push and open a PR. Verify both jobs on the reviewed SHA before rebase merge, fast-forward and push main, compare tips. No release.
