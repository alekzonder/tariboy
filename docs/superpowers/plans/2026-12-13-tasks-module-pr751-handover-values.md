# Validate legacy rows before Tasks handover

**Goal** — preserve every value allowed by the Tasks schema, reject lossy pages and avoid accumulating a whole batch of large artifacts in the host.

**Architecture** — keep the two allowlists, existing cursor and SDK protocol. Check storage classes before converting rows and bound the encoded size of a page with one large-row exception. Preserve the existing Scripts compatibility path.

**References** — [design](../specs/2026-12-13-tasks-module-pr751-handover-values-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Use branch `tasks-module-handover-values` from `a9bee03a`. Follow AGENTS.md, Semble for discovery and TDD. All probes and tests run under isolated temporary `TARIBOY_BASE_DIR`, `TARIBOY_RUNTIME_DIR` and `TARIBOY_HTTP_ADDR=127.0.0.1:0`. No user databases, configuration, tokens or listener.
- No Tasks legacy grant yet. Keep the Scripts list, manifest checks, host-approved ownership, SDK wire contract, compaction conflict code, route and command snapshots unchanged. No activation or database migration.
- Run the named focuses and `go test -p 2 -count=1` on affected packages. Run focused race tests serially. The controller handles aggregate checks. Inspect all staged hunks and run `git diff --cached --check` before committing without trailers.

---

### Task 1: Refuse rows that cannot cross the current wire intact

**Files:** `internal/store/handover.go`, `internal/store/handover_test.go`, `internal/moduleapi/handover.go` and `internal/moduleapi/runtime_handover_test.go`.

- [ ] Use a temporary synthetic table allowed for one test-only module. Keep shared allowlist mutations out of parallel tests and restore them on failure. Write rows with negative and zero IDs, plus separate fixtures with invalid UTF-8 TEXT, a blob stored in TEXT, an empty blob, a mismatched storage class and a nonfinite REAL. Put a synthetic secret in each case. RED — `go test -count=1 ./internal/{store,moduleapi} -run Handover` shows omitted rows or altered bytes. Verify no row details in the response or logs, no acknowledgement and a successful reread after fixing the bad row.
- [ ] Keep `handoverTable` validation before assembling SQL. Make strict validation the default for new tables, with the old Scripts behavior scoped to its exact tables. Check page zero in rowid order without a lower bound and refuse nonpositive first IDs. Keep indexed continuation. Validate SQLite types against the declared column before converting any values. Include the legal cases of SQL NULL, strings with embedded NUL, large integers, finite REALs and empty pages. Preserve the Scripts outbox blob test and ensure the caller cannot select its conversion on new tables.
- [ ] Require a host-issued bundled identity as well as both lists before GET or POST on new tables. Reject an unbundled same-name token with an identical table list for both operations. Leave Scripts access unchanged. Exercise the actual route with all authorization checks, completed tables, an invalid later page, counter and compaction retries. If necessary replace low-level errors with safe errors at the narrowest boundary so values never appear in diagnostics. Preserve the existing conflict code for a restarted pass.
- [ ] GREEN — repeat focus, package tests and race focus. Commit `Reject lossy legacy values before encoding handover pages`.

### Task 2: Refuse cursors that overlap compaction

**Files:** `internal/store/compact.go` and tests, `internal/moduleapi/handover.go` and handover tests.

- [ ] RED — reproduce a two-row table with implicit rowids 10 and 20, limit one. Both queries observe the same in-progress generation. Run real SQLite VACUUM between them while the deferred completion increment is still pending. Prove the second record can silently disappear without a conflict.
- [ ] For strict tables require stable and idle compaction state on both sides of each page read, including the first. Reject an in-progress compaction even if the generation did not change across reads. Take generation and active count as a single snapshot. Account for two simultaneous attempts and errors. Keep the generation increments on both success and failure. On a new strict pass invalidate the old cursor before reading and publish the new generation only on success. Keep the existing 409 restart code. Avoid holding locks across calls to SQLite or the module boundary. Preserve the previous Scripts protocol.
- [ ] GREEN — verify the rejected pass cannot silently continue, then restart at page zero and recover both records once. Include failed compaction, normal paging and API-level conflict. Run store, moduleapi, maintenance and focused race suites. Keep the injected Scripts generation read counts in handover_guard_test.go. Commit `Reject handover pages read during database compaction`.

### Task 3: Limit the total bytes in a page without truncating records

**Files:** `internal/store/handover.go` and tests, `internal/moduleapi/runtime_handover_test.go`.

- [ ] Test a row set with control and HTML-escaped characters whose encoded size exceeds the selected page target despite the requested count. Include a row larger than the target followed by a small one, an exact boundary, a final oversize row, a sparse integer key, limit one and an empty table. RED — the current reader materializes all rows in a single response.
- [ ] Apply a soft target of 4 MiB to the JSON row array of strict pages, including separators and brackets. Retain the count cap. Permit one large row alone. When the next row will not fit, set `More` and stop without advancing `Next` past the last returned row. Avoid buffering a second whole page to measure it. Keep cursor progress, sequence on first request and conflict behavior when the table moves. Explain the largest-row and lookahead cost.
- [ ] GREEN — verify byte boundaries and compaction retries in store and moduleapi. Commit `Page legacy data by encoded size as well as row count`.

### Task 4: Validate complete pages and acknowledgements in the SDK

**Files:** `internal/modkit` handover client and tests, `docs/docs/architecture/modules.mdx` and the roadmap.

- [ ] Compare the source rows with concatenated SDK pages through authenticated Unix HTTP. Check exact integer, REAL and text values, pass restart after compaction and idempotent acknowledgement. RED — demonstrate that missing more can end a pass early and that a 200 response with no result acknowledges nothing. Test failures on mixed envelopes, duplicate keys including a row column, trailing values, stalled cursors, invalid UTF-8 and unpaired surrogate escapes. Accept legitimate U+FFFD and surrogate pairs.
- [ ] Offer a strict handover adapter using the same authenticated Client and Handover and HandoverDone signatures. Keep existing Scripts methods compatible with short replies from older versions and preserve TestClientHandoverResult and TestClientHandoverNumbers. Construct it from modkit.Env.Core without fallback to legacy mode. Never infer strictness from the reply.
- [ ] Require HTTP 200 on the original route. Do not follow redirects or accept partial responses. Test GET and POST with 302, 307 and 206. Inspect raw success and error envelopes. Reject case aliases and malformed errors, sanitize diagnostics and preserve CoreError status and code for genuine 409 handover_restarted on any page.
- [ ] An active page must advance if it returns rows. An empty active page keeps the cursor and has no more rows. Require explicit non-null rows, done, next and more on the wire and the complete canonical done response on POST and completed GET. Retain the actual Scripts responses from old hosts, 409 classification and number precision.
- [ ] Measure copies for large pages and reuse already decoded result bytes if warranted. Preserve SDK behavior for unrelated requests. Document the effective limit and the Scripts exception.
- [ ] GREEN — repeat the focuses and tests, including the existing large Scripts import under ordinary Go tests. Commit `Validate complete handover pages and acknowledgements for new importers`.

## Integration and landing

- [ ] Verify `git diff --check a9bee03a`, the full diff, the 0/1/0 boundary, version, both API snapshots and unchanged generated UI. On a synthetic database exercise all 30 tables and 14 counters through the SDK with strict reads, malformed values, small pages and a large row. Run isolated `make check`. Apply AGENTS.md full verification if the scope reaches end-to-end scripts, packaging or Desktop behavior.
- [ ] Review the branch and resolve findings. Push, open a PR, verify both CI jobs on the reviewed SHA before rebase merge, fast-forward and push main, then compare tips. No release.
