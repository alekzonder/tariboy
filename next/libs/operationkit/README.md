# operationkit

Open a store once per exclusively owned base with the caller's SQLite
connection and a private operations directory. SQLite may use one connection.
Open changes any queued or running row to interrupted. Check published state
before retrying interrupted work. There is no replay. Run one Manager per
Store. Call Shutdown and wait for it to drain before Store.Close and closing
the database. A shutdown timeout leaves workers active. Shutdown reports
terminal database write failures.

Start accepts up to 32 running and waiting jobs by default, with four workers.
The request context governs admission. Once admitted, work survives caller
disconnect. Cancel and Shutdown request cooperative cancellation. Check
the worker context before side effects and return context.Canceled when
cancellation succeeds. Return the committed result after publication even
when cancellation arrives.

## Trust boundary

The host authorizes calls, supplies public Kind, Title, Initiator, Executor
and RequestID metadata (4 KiB total), and supplies trusted Spec callbacks.
ProjectLog selects safe Event fields before storage. ProjectResult validates
the command's public schema and returns only approved JSON. ProjectError
converts known errors to public diagnostics. Strip controls, secrets and
untrusted free text in these callbacks. Never use raw process output.
Missing projectors reject events, fail results or use a generic diagnostic.
The encoded limits are 32 KiB per event, 256 KiB for results and 64 KiB for
diagnostics. Handle Report errors independently of a successful publication.
Get reports missing or incomplete files in LogIssue. Logs marks malformed
records encountered while reading and returns a gap for lost records.

## Observation and retention

Subscribe before Get. Notifications coalesce. Read Logs after the last
delivered Seq, starting at zero, and reread the snapshot on notification.
Drain through the terminal snapshot's Seq before returning. List takes an
exclusive before ID, newest first, starting at zero. Both methods return
at most 256 records and 512 KiB of compact JSON per page. Continue from
the last returned record even after a short page.

Each numeric directory contains events.jsonl with the full timeline and,
when DEBUG events exist, output.log with those details. Each file gets
half the 50 MB operation budget. Trimming retains whole records at both
ends with a gap marker. Very small limits that cannot fit a record or
marker produce a journal error.

The host calls Cleanup at startup and hourly. Retry when CleanupNeeded signals a
completion after a non-dry-run cleanup reported OverLimit. Cleanup keeps
history for 90 days and logs for 30 days from completion, removing oldest completed logs first above 1 GB. Positive
olderThan replaces only the log age. Dry runs report projected counts and
bytes. Active rows and files remain protected. Policy zero values use
these defaults. Time intervals use time.Duration and sizes use bytes.

Terminal storage uses up to three guarded update attempts without repeating
the worker. On exhaustion, Get and List show an interrupted snapshot with
operation.storage_error while the store is open. Shutdown returns ErrStorage.
After restart, normal interruption recovery applies to unfinished rows.

The store records device and inode identities for each journal and its
directory. Replacements cause a log issue and cleanup refuses to remove
them. Expiring history also removes an empty owned directory. Sequential
reads reuse a bounded cache of file offsets, invalidated on trimming.

Cleanup skips journals that fail ownership checks and returns an error
alongside the counts for other verified operations.
