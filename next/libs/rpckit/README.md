# rpckit

Use one registry locally, as an HTTP POST handler, or on either side of a
WebSocket. A server application supplies the listener, authentication,
authorization, timeouts for HTTP reads and writes, and connection limits.
Authenticate before upgrading, put the verified identity in the request
context, and recheck privileges for every handler and event delivery.
WebSocket upgrades use the library's default same-host Origin check.

```go
type Input struct { Value int `json:"value"` }
var methods rpckit.Registry
err := rpckit.Register(&methods, "math.double",
    func(ctx context.Context, in Input) (int, error) {
        return 2 * in.Value, nil
    })
if err != nil { return err }
mux.Handle("/rpc", &methods) // mount behind the host's middleware
```

`methods.Methods()` returns a sorted local snapshot with JSON schemas for
params and results. Filter it before exposing discovery. Use
`methods.SetFallback` to route unregistered application methods. Registered
methods decode named or positional params using Go JSON types and reject
unknown struct fields. Schemas describe types for discovery. Handlers own
required-field and domain checks. Missing params become `{}`.

```go
transport := rpckit.UnixClient(socket)
defer transport.CloseIdleConnections()
client := &rpckit.HTTPClient{URL: "http://local/rpc", Client: transport}
var answer int
if err := client.Call(ctx, "math.double", Input{21}, &answer); err != nil {
    return err
}
peer, err := rpckit.Dial(ctx, "ws://local/rpc", transport, nil, nil)
if err != nil { return err }
defer peer.Close()
return peer.Call(ctx, "math.double", Input{21}, &answer)
```

The dial context governs the connection lifetime. Supply headers and a
client registry as the last two Dial arguments for authenticated callbacks.
Handlers can call `rpckit.PeerFromContext(ctx)` for the WebSocket peer.
To access it directly on upgrade, call `Accept` and wait for `peer.Done()`
before returning from the HTTP handler. Cancellation of a WebSocket call
sends the reserved `rpc.cancel` notification with `{"id":1}` for request 1.
Handlers must honor context cancellation. Calls have a 30 second timeout.

`Notify` sends a JSON-RPC notification without a reply. On a WebSocket,
success means queued. Use `updates, stop, err := peer.Subscribe("changed")`
before requesting events from the host. Read raw params from updates in
arrival order and select on `peer.Done()` for disconnect. Call stop to
remove the local subscription. This diverts notifications for that method
from registry dispatch. The host defines remote subscription methods and
resynchronization. Reconnect and request a fresh snapshot after disconnect.
The HTTP client rejects redirects to avoid replaying writes.
A lost reply leaves a write's outcome unknown.

Messages are limited to 1 MiB and batches to 32 entries. A peer supports 32
pending calls, 32 inbound operations, 32 queued frames and 32 subscriptions
with eight notifications each. Outbound calls over capacity fail with
`ErrBusy`. Inbound or queue overflow, duplicate active request IDs and
writes exceeding five seconds disconnect the peer. HTTP rejects oversized
requests with 413 and answers notifications with 204.

Wire errors use JSON-RPC codes -32700 (parse), -32600 (request), -32601
(method), -32602 (params) and -32603 (internal). Return a `*rpckit.Error`
with a public code, message and optional JSON data for application errors.
Other handler errors and panics become internal errors.

For revocable access, wrap the authenticated request context with
`WithAuthorization(ctx, check)`. The callback runs before each registry
invocation and immediately before each HTTP result or queued WebSocket
frame is written. Denial prevents dispatch, blocks HTTP results with 403
and closes WebSocket connections on attempted delivery. The host still
checks initial access and authorizes any work outside registry dispatch.

For a long-running method on a private connection, apply
`WithLongCall(ctx, method)` both to the calling context and to the
receiving peer's connection context. Only that method can exceed 30 seconds.
The caller owns its deadline. After cancellation the caller waits for
a result, an error or disconnect. A handler that returns context.Canceled
acknowledges cancellation with code -32800. A disconnect alone leaves
the outcome unknown. Close unresponsive peers during shutdown.

## Generated clients

The `sdk` subpackage owns the operator connection. Choose one credential
mode per target and reuse the connection for all generated clients. Set
`Options.Client` for a custom CA, mTLS certificate or Unix transport.
Use `sdk.WithWebSocket(ctx)` for a single call over WebSocket. The watch
context lasts for the subscription. Keep callbacks brief and invoke the
returned cancel function when finished. Call `Reconnect` to restore active
subscriptions, `Refresh` to reload discovery and `Close` on teardown.
A lost reply leaves the result of a write unknown.

Set `sdk.Options.Telemetry` to true to follow the selected operator
server's policy at discovery, refresh and reconnect. Admin connections
skip collection. Each RPC and subscription setup gets its own parent
when tracing is enabled. Look for `operator.cli` in the daemon's files.
The client tries one upload at completion. Subscription uploads run in
the background, dropping overlapping batches. Policy lookup and
upload each allow 150 ms and skip requests with a second or less left.
A refused batch (401, 403, 404 or 409) stops collection until rediscovery.
The original RPC result is independent of diagnostic delivery.

## Process diagnostics

The optional `observe` package scopes an OpenTelemetry provider to one
connection or launch. Pass the server policy to `observe.New` and use
constant names from the receiving service catalog. Keep a buffer per
trust boundary. Pass `observe.Parent(ctx)` only when tracing is enabled.
To accept a parent use `observe.Extract` after authenticating the call.
Use `rpckit.WithTraceparent` to opt in on a single outgoing call.
Incoming parents are available through `rpckit.Traceparent`.
If adding the parent would exceed the 1 MiB WebSocket limit, the client
omits it before sending. The original size limit still applies.

`Buffer.Begin` returns the child context and a completion function.
Complete exactly once with the operation error. Logs use safe outcomes
and exclude the error text. Drain returns one detached JSON array of
up to 64 records and 64 KiB, or nil. Drain before transport shutdown.
The buffer drops new records while full. It never writes to the
filesystem or connects to a server. Drop the buffer on identity changes.
