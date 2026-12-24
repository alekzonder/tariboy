# Operator transport

Use JSON-RPC 2.0 over HTTP POST or WebSocket at `/rpc`.
`rpckit.UnixClient(socket)` works with `http://local/rpc` and
`ws://local/rpc`. With no explicit access mode, Unix requests require a Unix listener and no Origin.
Local TCP requires a loopback client and Host and an exact same-host HTTP
Origin when present by default. Explicit local mode allows anonymous operator access.
Legacy TCP additionally requires an `Authorization: Bearer <token>` header. The private
regular token file contains printable ASCII without spaces, up to 4096
bytes including surrounding whitespace. Replacing it revokes old access
at the next call or delivery. Each server accepts 64 concurrent requests
including open sockets. The limits and cancellation protocol in
[the RPC library](../../../libs/rpckit/README.md) apply.

Secure mode replaces the Unix socket with a loopback admin listener.
It rejects Origin and requires the root Bearer token after the local client
checks the daemon proof. Public HTTPS and WSS require a registered client
certificate and a Bearer credential for its owner. Only POST `/login` omits
the Bearer credential for account access. By default an Origin must match the HTTPS origin exactly.
Send account commands via POST `/auth`. Public and legacy streams recheck credentials
on calls, writes and once per second while idle.

## Browser access

For direct cross-origin connections configure [allowed_origins](../../../docs/docs/security-controls.mdx#browser-access).
GET `/openapi.json` describes this listener. Fetch the aggregate OpenRPC
contract at `/openrpc.json`, the built-in contract at `/api/core/openrpc.json`
or a provider at `/api/modules/{name}/openrpc.json`. Use the same credentials
as for RPC. The admin and recovery listeners do not publish these routes.

For a legacy or secure browser, POST `/ws-ticket` with the usual Bearer
credential and an allowed browser Origin. Use `{"target":"rpc"}` or
`{"target":"terminal","id":"ITERATION_ID"}`. The response contains
`ticket` and `expires_in` (30 seconds). The server limits issuance to
30 per client IP per minute and 1024 outstanding tickets per listener.
An exhausted limit returns HTTP 429.

Pass the protocols `["tariboy.v1", "ticket." + ticket]` to the WebSocket
constructor. The server selects only `tariboy.v1`. Reconnect with a fresh
ticket. Leave Authorization off this upgrade. Native clients can continue
to use a Bearer header without a ticket. Local anonymous connections need
neither credential.

## Watching a read

1. Pick a method marked watchable in `daemon.discover`. Call
   `peer.Subscribe("daemon.changed")` **before** sending the watch,
   because the first snapshot can arrive before the acknowledgment.
2. Send `daemon.watch` with
   `{"id":"a","method":"core.agent.list","params":{}}`. The reply is
   `true` after the initial read succeeds. Use a distinct nonempty string
   up to 128 bytes per watch, with at most 16 active watches per connection.
3. Each `daemon.changed` notification has params
   `{"id":"a","result":...}` containing the complete read result.
   The server subscribes before the first read, coalesces events for 25 ms,
   rereads after event overflow and skips unchanged snapshots.
4. Send `daemon.unwatch` with `{"id":"a"}` to cancel. A false result means
   the ID was unknown. Ignore in-flight updates for retired IDs.
   A failed refresh or slow client can disconnect the peer. On disconnect
   subscribe again on a new connection to get current state. Never replay
   uncertain writes automatically.

## Terminal

Upgrade `/terminal?id=<iteration-id>&cols=80&rows=24` with the same
access rules. Binary frames carry raw PTY bytes in both directions.
Send a text frame such as `{"cols":100,"rows":25}` to resize. Dimensions
must be 1 through 65535. Input frames are limited to 64 KiB. Writes
time out after five seconds. Disconnect detaches from the iteration.

In local mode the TCP listener is anonymous on 127.0.0.1. In secure mode
the operator socket is disabled. Public TLS requires a registered client
certificate and an owner-matched bearer on both transports. POST /login
exchanges a JSON user and password for a session after mTLS. POST /auth
dispatches authenticated account actions. The separate loopback listener
requires the root bearer. CLI clients verify /proof on the same connection
before sending root credentials. See [configuration](../../../docs/docs/security-controls.mdx).
