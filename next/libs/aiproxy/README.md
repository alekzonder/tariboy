# aiproxy

An application enables proxying by calling `Open` with an absolute, private
state directory (created with mode 0700 if absent). The application must
own the directory exclusively. By default the proxy binds an ephemeral
IPv4 loopback port and reuses it on restart. Set `Listen` to a numeric
loopback address and port to override it. Active leases prevent moving
the listener. Supply `Config.Active` to check retained agent and iteration
pairs before accepting traffic. A lookup error aborts startup.

The daemon uses `PrepareRoutes` to bind a run to validated destinations
and forward client credentials. Hand `ListenerFile` to the shim and close
the caller's copy after launch. Supply `RecoverListener` to reclaim it and
`VerifyPeer` for process-bound routes exposed in CLI arguments. Cursor
Connect RPCs retain only metadata. With `AutoPricing`, model-specific
estimates include cache usage. `RefreshPrices` enables daily catalog updates.
Unpriced requests retain their counters.

## Legacy embedded credentials

Pass `Prepare` results to the iteration only. They contain a bearer secret
in the URL and placeholder API keys. Treat URLs as credentials. `Finished`
revokes a lease for subsequent requests. `Close` cancels outstanding requests
and preserves leases for active iterations. The private SQLite database
holds those leases, the listener address and cumulative counters. It stores
no prompts, responses or provider credentials.

Provide keys in `OpenAIKey` and `AnthropicKey` for the providers in use.
Optional HTTPS provider roots accept a trailing `/v1`. Plain HTTP is allowed
only on numeric loopback. Defaults use api.openai.com and api.anthropic.com.
The proxy forwards POSTs for OpenAI Responses, Responses compact, Chat
Completions and Anthropic Messages and token counting. A lease grants
access to all configured endpoints. Provider failures return generic
errors. The proxy checks each event before forwarding it. An error after
streaming starts interrupts the connection and retains observed usage.
Requests, JSON responses and individual stream events are limited
to 16 MiB each. Up to 16 simultaneous upstream calls can run for up to
15 minutes each.

`Usage` includes reported spend from failed responses across matching iterations.
Empty filters match all. Prices are USD per million input and output tokens,
rounded to the nearest billionth of a dollar per request. Zero rates
record no spend. Agent and iteration budgets are cumulative USD limits.
Zero disables each limit. With limits enabled, concurrent calls for the
same agent receive 429. Once a limit is reached subsequent requests also
receive 429. A request can exceed the remaining budget. Accounting uses
provider-reported counters, so an interrupted stream or a provider omitting
usage can leave actual spend higher than recorded.

## Owners and transcripts

Pass either an agent and iteration or a thread ID in `Owner`. Use a unique
run ID for each execution with `PrepareOwner` and revoke it with
`FinishOwner`. The same active run retains its lease. A new run replaces it.
Supply `ActiveThread` to check thread and run IDs on startup. Without this
callback the proxy expires retained thread leases. `UsageOwner` follows a
thread across runs. Agent budgets and the existing `Usage` filters cover
agents only.

For an agent thread, pass its agent name and ordered iteration IDs to
`UsageIterations` or `TranscriptIterations`. Both read the original records.
Calls retain their iteration owner. Use the thread view's `Page.Next`
with the same list in execution order, appending new iterations at the end.
The thread cursor combines the iteration position and local request ID.
Individual iteration reads keep their original request IDs.

`TranscriptDir` defaults to the proxy state directory. Use an existing
private root (0700). Records go to `agents/NAME/iterations/ID/` or
`threads/ID/`, in `proxy-transcript.jsonl` and a gzip archive after finish.
Keep directories private and files at 0600. The proxy rejects links within
these paths.

Metadata is recorded by default. **Enabling TranscriptBodies stores prompts,
source code and potentially secrets, and can consume substantial disk space.**
Restrict both forms of `Transcript` to authorized operators. Pass zero for
the first page and use `Page.Next` while `More` is true. The normal view
shows changes to instructions and message history, answers and tool calls.
Raw mode returns captured bytes. Each body is capped at 16 MiB. Check
`Partial`, `Status`, `Diagnostic` and page warnings before interpreting
results. The proxy omits both bodies if a configured provider key or the
current lease token appears in raw or decoded content. Other sensitive
content may remain. A flushed terminal event completes a stream even when
the client closes before upstream EOF. A stream without a terminal event
is marked incomplete even if the transport ended cleanly.

`Reindex` restores per-owner request metadata from retained files by ID.
Request IDs advance independently of index deletion. Reindex continues
past damaged owners and reports an error. After repairing files, reindex
again to clear warnings. It never changes accounting. Audit errors do
not retry requests or undo recorded usage.

## Observing model calls

Set `Config.Observe` to receive one callback per authenticated HTTP request
or accepted WebSocket turn. A thread or iteration ID identifies the lease.
The returned function receives `Progress{First: true}` on the first nonempty
HTTP body read or first complete nonempty WebSocket message, then the
final status, upstream HTTP status and total payload
bytes read. Requests with no upstream body receive only the final callback.
Count HTTP body bytes including SSE syntax and WebSocket message payloads
excluding frame headers. Client disconnects and canceled WebSocket turns
report `client_closed` in diagnostics and retain the original audit status.
Observers run inline outside the audit lock and
must return promptly. They receive no agent name, credentials or body data.
