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
A command named `source.add` with the command path `sample.source.add`
is invoked as `tariboy sample source add`. Each segment is an identifier.
The relative name is limited to 255 bytes. A command cannot also be a parent
of another command. Service, method and tool names remain single identifiers.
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

For background work, call `ServeWithClient(ctx, name, version, registry, run)`.
The host accepts calls after registering the session and its event cursor.
The callback `run(ctx context.Context, client moduleproto.Client)` runs once
per connection. Use that client with bounded contexts derived from the callback
context. Return promptly on cancellation or disconnect. ServeWithClient waits
for the callback to finish before returning.

## Caller identity

Set `"caller_context": true` in the manifest to receive a
`moduleproto.Invocation` for each service, tool and operation handler.
For example, the host sends this envelope for an agent tool call.

```json
{
  "caller": {"kind":"agent","name":"alice","instance":"A31F","iteration":"run-123"},
  "params": {"text":"sample"}
}
```

The host sets `caller`. Only the contents of `params` come from the sender.
Validate the raw parameters before use. Authorize the caller separately for
each method. Operator calls carry `kind: operator` and `name: local`.
Calls from another provider carry `kind: module` and that provider's name.
Agent calls require the current iteration and a live tool grant. The
instance stays stable across configuration changes and restarts. A new
agent under a reused name has a different instance.

Handlers without this opt-in continue to receive their original parameters.
The event handler always receives `moduleproto.Event`.

## Agent state and conditional mail

Request `core.agent.snapshot` and pass `{"name":"alice"}` to receive
`moduleproto.AgentSnapshot`. The result includes the name, instance and
live capability names. The `running` flag represents automatic scheduling.
The `active` flag means an iteration is in progress. The most recent
iteration supplies `latest_id` and `latest_status`, both empty before
the first run. Subscribe to `core.iteration.finished` to receive the
iteration ID, agent name and terminal status.

With `core.mail.send` permission, supply `if_instance` and a single
`agent:NAME` recipient to bind a send to the intended agent. The host checks
the instance in the mail write transaction. A missing agent on snapshot
or an absent or replaced recipient on conditional send returns
`MailboxUnavailable` (-32004). Use a stable mail key for retries.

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

## Operator commands

A command binding may include a serialized commandkit descriptor under
`command`. Its path is the module name and binding name joined by a dot.
The host accepts request and operation models. Local execution, stream
handlers, watches and tool metadata are reserved to the host. A binding
without a descriptor accepts a raw JSON argument.

For a long command, use a binding like this in the commands array.

```json
{
  "name": "count",
  "method": "text.count",
  "command": {
    "path": "sample.count",
    "summary": "Count words",
    "model": "operation"
  },
  "operation": {
    "stages": {"scan": "Scanning words"},
    "result": {"count": "integer"}
  }
}
```

Register the service method normally. Call `moduleproto.RegisterOperations`
on the same registry before serving. In the handler, call
`moduleproto.Report(ctx, "scan", current, total)` and respect cancellation.
A direct service or tool invocation keeps its normal return type and Report
does nothing. A background invocation carries the host operation ID over the
private channel. The host checks the session and declared stage and renders
the label itself. Keep all labels, examples and help public.

The durable result is an object containing exactly the declared fields,
each a boolean or signed 64-bit integer. Use at most 32 fields and
32 stages. The encoded result must fit in 4096 bytes. Extra fields, nulls,
duplicate keys and arbitrary text fail validation. Never include secrets
or private data in metadata, progress or results.

Serve advertises operation support during the authenticated handshake when
the registry contains OperationMethod. A package declaring an operation
must register the handler before connecting. Request-only packages need
no additional header.

## Public service contracts

Build the service registry first. Pass the manifest, independent API version
and only the public service methods to `NewContract`. For caller-aware
handlers describe the inputs before the host wraps them in `Invocation`.
Register the returned contract on the private registry before serving.
This opts into a single private `openrpc` call during the handshake. Export
that same value as JSON for offline generation. The host checks it against
the approved manifest before activating the provider. Keep the payload
including its RPC envelope within the 1 MiB frame limit.
