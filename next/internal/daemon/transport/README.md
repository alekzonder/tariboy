# Operator transport

Use JSON-RPC 2.0 over HTTP POST or WebSocket at `/rpc`.
`rpckit.UnixClient(socket)` works with `http://local/rpc` and
`ws://local/rpc`. Unix requests require a Unix listener and no Origin.
TCP requires loopback client and Host, an exact same-host HTTP Origin
when present and an `Authorization: Bearer <token>` header. The private
regular token file contains printable ASCII without spaces, up to 4096
bytes including surrounding whitespace. Replacing it revokes old access
at the next call or delivery. Each server accepts 64 concurrent requests
including open sockets. The limits and cancellation protocol in
[the RPC library](../../../../libs/rpckit/README.md) apply.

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
