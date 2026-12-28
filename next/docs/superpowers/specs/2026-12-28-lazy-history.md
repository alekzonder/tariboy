# Lazy conversation history

Open a thread at the newest page. Fetch an earlier page on upward scroll in Web and TUI. Keep live deltas, permissions, input and cancellation independent of older reads. Anchor the visible message across prepends. Preserve unread indicators and return to follow at bottom.

## Stateless cursor

Core API 1.14 exposes core.thread.history-page with id, optional run_id and optional cursor. A page contains up to 50 complete events in chronological order and optional next pointing strictly backwards. Stay within the 1 MiB encoded RPC budget. An oversized individual event fails explicitly. The initial request omits cursor. Each subsequent request repeats the scope. Treat next as opaque. An absent next ends scrolling.

Every request authenticates again. Verify installation, principal, thread and requested run binding before use. Verify the native session and adapter under the thread guard. The versioned cursor contains an adapter position and consistency checks. It is an untrusted locator, grants no access, and carries no event text, credentials or file paths. Reject malformed, mismatched and stale positions. A retry or daemon restart can use the same cursor. A changed run or replaced history requires a fresh head. No per-connection offsets or mandatory cursor table.

Codex reads descending native turn pages and reverses turns within each response. Retain the native continuation and a validated boundary inside a large turn. Claude reads JSONL backwards using a byte boundary and intra-record position under the session root. OpenCode replays ACP under exclusive access. An optional 60 second cache bounded to 64 MiB of encoded replay events avoids repeat loads. On a miss verify the prefix up to the saved count, ignoring appends. Defer unavailable ACP reads during a live turn. Keep old unpaged APIs for compatibility.

Active shims transfer a single page even above 16 MiB total history. Older shims can use their legacy history within existing limits. Native frame limits still apply. The selected thread and its history use the same operator connection. Ignore stale asynchronous results after a switch, disconnect or refresh. Never replay a mutation.
