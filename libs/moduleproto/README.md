# Module protocol 1

This Go module defines the manifest and the private JSON-RPC connection between
one supervised process and its host. Keep ../rpckit beside it for local builds.
Run `GOWORK=off go test ./...` here.

## Package and names

Place a regular executable and a regular module.json together. For example,

```json
{
  "name": "sample",
  "version": "1.0",
  "protocol": 1,
  "binary": "sample-bin",
  "services": [{"name": "text", "methods": ["count"]}],
  "events": ["counted"],
  "commands": [{"name": "count", "method": "text.count"}],
  "tools": [{"name": "measure", "method": "text.count"}],
  "permissions": {
    "methods": ["other.text.count"],
    "subscriptions": ["core.agent.created"]
  }
}
```

Identifiers match `[a-z][a-z0-9_-]{0,62}`. The host reserves core, daemon and rpc.
Binary and version are single filename components. Decode limits the input to
1 MiB and rejects repeated, unknown or incorrectly capitalized fields.
The host checks real files, symlinks, executable mode, package contents,
and conflicts with installed modules or built-in commands before launch.

The host routes `sample.text.count` to `text.count` on this private channel.
The command `sample count` and tool `sample.measure` invoke that same method.
Published event names are qualified by the host, e.g. `sample.counted`.
Permissions list exact qualified methods and subscriptions, without wildcards.
Pass the catalog of available permissions to `moduleproto.Decode(reader, catalog)`.
An empty catalog permits no requests. The operator approves requests separately.
The host checks current grants on every call and delivery, and checks the agent's
capabilities for tools. A module always calls as itself.

## Connection

The host creates a private Unix listener inside an owner-only directory and sets
TARIBOY_MODULE_SOCKET to its absolute path and TARIBOY_MODULE_TOKEN to a fresh,
unpredictable token for this launch. The module supplies its own identity.

```go
func run(ctx context.Context) error {
    var registry rpckit.Registry
    type Input struct { Text string `json:"text"` }
    if err := rpckit.Register(&registry, "text.count",
        func(_ context.Context, in Input) (int, error) {
            return len(in.Text), nil
        }); err != nil {
        return err
    }
    return moduleproto.Serve(ctx, "sample", "1.0", &registry)
}
```

Serve connects to the WebSocket path / on that socket. The HTTP upgrade carries
X-Module-Name, X-Module-Version, X-Module-Protocol and Authorization (Bearer).
Before rpckit.Accept, check `moduleproto.HandshakeFromRequest(r).Validate(manifest, token)`
against the expected process. Accept only one connection per launch, bind the
identity to the connection, and close it and revoke the token on shutdown.
Never log handshake headers. The host waits on `<-peer.Done()` in the HTTP handler.

Inside a registered module handler, `rpckit.PeerFromContext(ctx)` provides a
moduleproto.Client for calls and notifications back to the host. Pass a bounded
context to Call. The host routes calls to other modules over their own connections.

## Durable events

Register a handler for `moduleproto.EventMethod` with input moduleproto.Event
and output moduleproto.Ack. The host calls `moduleproto.Deliver(ctx, peer, event)`
and advances the recipient cursor only on success. Use a stable nonempty ID
across retries. Deduplicate side effects by ID and return
`moduleproto.Ack{ID: event.ID}` only after handling succeeds. A reset carries
`reset: true` and the new boundary ID. Acknowledge it after resynchronizing.

A send to a missing mailbox returns the JSON-RPC code
`MailboxUnavailable` (-32004). An event handler can acknowledge a
greeting for an agent that was removed before delivery. Do not treat
transient transport or storage failures as successful delivery.
