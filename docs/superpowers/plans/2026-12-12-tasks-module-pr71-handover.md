# Exact SQLite handover for Tasks PR 7.1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Preserve 64-bit integers and the last allocated SQLite ID even when a legacy table is empty.

**Architecture:** Extend the authenticated handover GET with opt-in sequence metadata for an inactive table. Keep the existing Scripts paths and compaction guard. Decode cells precisely in the handover client alone.

**Tech Stack:** Go 1.26.3, database/sql, SQLite, encoding/json, module API v1 and its generated OpenAPI snapshot.

**Spec:** [PR 7.1 design](../specs/2026-12-12-tasks-module-pr71-handover-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md), [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Start from `4b53e1f0` on `tasks-module-handover-precision`. Follow AGENTS.md. Use focused RED before production changes, inspect the entire staged diff, run `git diff --cached --check` and commit only the listed files without trailers.
- Give tests fresh temporary `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and `TARIBOY_HTTP_ADDR=127.0.0.1:0`. Never contact live state or an existing daemon. Source `. "$HOME/.cargo/env"` before Cargo.
- No new rights, dependencies, tables, changes to data ownership, first-run behavior, packaging, version, operator or service APIs or generated UI types. Tasks stays embedded with the 13/1/0 boundary.
- Keep both table allowlists and authorization before any handover read. Preserve `409 handover_restarted`, existing pagination limits, mark idempotency and the exact legacy response when the option is absent. Never echo row data on decode failure.
- Keep the single writer available between SQL statements. Never hold a core connection during remote calls. Preserve the existing Scripts transaction and restart behavior. Reading the counter and rows separately assumes legacy writes have stopped.
- Only a requested unfinished first page includes `sequence`. Distinguish zero from absence. `next` is always the pagination cursor. Preserve `9007199254740993` through the full path.

## Review Focus

1. A previously used empty table still has an allocation history. Task 1 checks a deleted maximum and a table with all rows deleted.
2. Missing metadata and a corrupt counter need different outcomes. Task 1 checks zero and storage errors, Task 2 checks an older core's absent field.
3. An untrusted token might request the sequence without permission to see the rows. Task 1 covers both lists, `sqlite_sequence` itself and foreign modules.
4. A single-connection reader could block on a second lookup while the page iterator is still open. Task 1 exercises a short first page with more rows waiting.
5. The SDK could round IDs before validation or treat a missing payload as a successful empty page. Task 2 covers both through the Unix client and keeps the existing Scripts importer green.

---

### Task 1: Serve allocation counters on request

**Files:** `internal/store/{handover,handover_test}.go`, `internal/modproto/api.go`, `internal/moduleapi/{api,handover,runtime_handover_test}.go`, generated `internal/moduleapi/testdata/openapi.json` and `docs/docs/architecture/modules.mdx`.

**Interfaces:** Extend `moduleapi.Handover` and `*storeHandover` with `Sequence(table string) (int64, error)` delegating to `store.HandoverSequence(db *sql.DB, table string) (int64, error)`. Append `Sequence *int64` tagged `json:"sequence,omitempty"` to `modproto.HandoverResponse`. Leave `Rows`, `Done`, `MarkDone` and `store.HandoverPage` unchanged.

- [ ] Add `TestHandoverSequence` using a private SQLite database with one connection and `CREATE TABLE scripts(id INTEGER PRIMARY KEY AUTOINCREMENT)`. Assert `seq == 0` before insert. Insert 7, 8 and 9007199254740993, delete the highest, then delete all. Each deletion must leave `seq == 9007199254740993`. Require errors on malformed counters, including duplicate records, NULL, -1 and a text value such as `'123'` stored with SQLite type text. Add the new function to `TestHandoverRowsRejectsTableOutsideTheAllowlist` including `sqlite_sequence`. Never mutate the shared allowlist.
- [ ] Extend `TestHandoverRoutes`, `TestHandoverRoutePages` and `TestOpenAPIDocumentsHandoverQuery` using existing helpers. Pin `400 bad_request` for -1, 2 and x, `403 forbidden` for a missing manifest entry, foreign owner or `sqlite_sequence` even in a token, and the original exact done body with `after=7&include_sequence=1`. Exercise both omitted and explicit 0 on an unfinished page. Retain the empty-array and compaction cases.
- [ ] Add `TestHandoverSequencePage` through `NewStoreHandover` with a private one-connection fixture named `scripts` as above and `module_handover(table_name TEXT)`. On `?limit=1&include_sequence=1` after deleting the maximum expect `*first.Sequence == 9007199254740993 && first.Next == 7 && first.More`, then `second.Sequence == nil && second.Next == 8` on `after=7` even with the option. Check an untouched table returns explicit 0 and a malformed sequence fails with HTTP 500 only when the metadata is requested. Guard nil pointers before dereferencing. Simulate restart with a fresh NewStoreHandover. Require 409 on a continuation, then a fresh counter on restart from zero. After inserting a completion mark require done at after=0 even with a malformed counter and the option set.
- [ ] RED — `go test -count=1 -p 2 -timeout 60s ./internal/{store,moduleapi} -run 'HandoverSequence|HandoverRoute|OpenAPIDocumentsHandoverQuery'` fails on the missing function and field.
- [ ] Implement `HandoverSequence` after `handoverTable` validation with `SELECT COUNT(*), MAX(seq) FROM sqlite_sequence WHERE name = ?`. Return zero when the count is zero. Reject multiple matches because the name column has no unique constraint. Scan the value into `any` and require its concrete SQLite type to be `int64` and its value nonnegative. Propagate errors and keep malformed values out of the error message. Bind the name, never query arbitrary tables. Validate `include_sequence` through `intParam` with default 0 and range 0–1 alongside `limit`. After authorization and the done check, read the counter only for `after == 0 && includeSequence == 1`. Return through the existing API error writer on failure. Keep the cursor guard in `Rows` intact. Factor the page read if needed to fit the complexity gates.
- [ ] Document the integer query in `handoverQuery`. Regenerate with `go test ./internal/moduleapi -run '^TestModuleOpenAPISnapshot$' -update-module-openapi`. Inspect the snapshot for exactly one optional GET query and one optional integer property. Update the routes table and Legacy table handover in `modules.mdx`. Explain the frozen source, first-page field and replay. Correct the existing done example to `next=0`.
- [ ] GREEN — rerun the focus and `go test -count=1 -p 2 ./internal/{store,modproto,moduleapi}`. Run `go test -race -p 1 -count=1 ./internal/{store,moduleapi} -run 'Handover|ModuleOpenAPISnapshot'`. Expect all green. The controller runs combined checks.
- [ ] Commit `Expose the SQLite allocation counter on requested handover pages`.

### Task 2: Preserve numeric cells through the SDK and the Scripts importer

**Files:** `internal/modkit/{client,client_test}.go`, `internal/modules/scripts/{fakecore_test,handover,handover_test}.go` and `docs/docs/architecture/modules.mdx`. Add `internal/moduleapi/handover_client_test.go` in package `moduleapi_test` for a real client and handler on an isolated socket.

**Interfaces:** Keep `(*modkit.Client).Handover(ctx context.Context, table string, after int64, limit int) (modproto.HandoverResponse, error)`. Consume Task 1's optional `Sequence`, keep `Core` unchanged. Numeric cell values from this client become `json.Number`.

- [ ] In `TestClientHandoverNumbers` use `serveUnix`. On `after=0` check `include_sequence=1`. Assert `page.Rows[0]["id"] == json.Number("9007199254740993")`, `page.Next == 9007199254740993` and a non-nil equal counter. Include a negative fraction as `json.Number`, digit text as a string and a SQL NULL as nil. Keep `TestClientHandoverSendsCursorAndLimit` asserting the exact later URL.
- [ ] In `TestClientHandoverResult` accept an old first page with no sequence, zero via a non-nil pointer, a done result and an empty array. Reject missing or null result, missing or null rows, an object instead of an array and a malformed typed counter. Require a zero response on failure and no echo of a sentinel from the payload. Pin a forbidden answer as `*CoreError` and retain `TestClientHandoverRestarted`.
- [ ] Add `TestHandoverClientRoundTrip` using `moduleapitest.NewClient` with `moduleapi.NewStoreHandover` and a protocol 2 Scripts identity declaring `scripts`. In a one-connection SQLite test DB create `module_handover(table_name TEXT)` and `scripts(id INTEGER PRIMARY KEY AUTOINCREMENT)`, insert 9007199254740993. Require the exact row ID, cursor and sequence on the first fetch. Delete all rows between completed reads of the fixture and require an empty array, zero cursor and the same counter on a new pass.
- [ ] In `TestImportLegacyIntegerConversion` set `bigPID = 9007199254740993` and keep bad float cases. RED — `go test -count=1 -p 2 ./internal/{modkit,moduleapi,modules/scripts} -run 'ClientHandover|HandoverClientRoundTrip|ImportLegacyIntegerConversion'` fails on rounding and missing metadata or result validation.
- [ ] Add the query only on first pages. In `Client.Handover` use `c.do` with a local `json.RawMessage`, propagate its errors and decode that result via `json.NewDecoder(bytes.NewReader(raw))` with `UseNumber`. Reject decode errors or nil `Rows` with a constant error and a zero response. Keep `c.do` and decoding for every other method unchanged.
- [ ] Mirror that decoder in `fakeCore.setRows` only. Align the fake done response with the pinned `next=0` even with a nonzero after. Update the stale float64 comments there and in the importer and its tests. The importer already supports `json.Number`. Document SDK numeric cells, older host behavior and missing-row errors in the handover section.
- [ ] GREEN — rerun the focus, `go test -count=1 -p 2 ./internal/{modkit,moduleapi,modules/scripts}` and `go test -race -p 1 -count=1 ./internal/{modkit,moduleapi,modules/scripts} -run 'Handover|ImportLegacy'`. Expect all green, including repeat confirmation, compaction restart and bounded attempts.
- [ ] Commit `Preserve integer cells while decoding module handover pages`.

## Integration and landing

- [ ] Run `git diff --check 4b53e1f0` and inspect the whole diff. Confirm the only schema changes are the two optional additions. Check Tasks imports and SQL with `go test -count=1 ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross|ContractDependencies|ServiceOpenAPISnapshot'`. Expect 13/1/0.
- [ ] Run `make check` with isolated state. Review the branch independently, resolve findings, push and open the PR. Verify both jobs on the reviewed commit. Rebase-merge that exact head, fast-forward and push main, and compare the remote and local tips before starting the next branch.
