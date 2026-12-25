# Operator registry

Construct one registry per authenticated listener. Use `New(nil, Identity{}, nil)`
only to generate offline metadata from Commands and Registry.Methods(). The
CLI path omits the `core.` prefix. Args lists positional field names in order.
Pass named JSON objects to RPC. Fields outside the request schema are rejected.
For example, `core.iteration.start` takes `{"name":"bob"}` and
`core.iteration.get` takes `{"id":"..."}`. Actions without a payload return
`{}`. Watch contains the event prefixes for supported reads.

Call `daemon.discover` for current operator methods and commands. Running
providers contribute qualified service names and CLI bindings. Optional command definitions supply typed CLI parameters. Raw service schemas
remain unconstrained. Calls resolve
the provider again at invocation. Private process control stays out of
discovery. `daemon.status` returns pid, instance and version. `daemon.usage`
accepts optional agent and iteration filters or a single thread ID.
Use `core.transcript` with agent and iteration or thread, plus optional
after and raw. `daemon.reindex` takes no parameters and rebuilds the index.
The daemon provides all three from startup, including before the first request. See the [request audit](../../docs/docs/architecture/ai-proxy.mdx).

Resolve image source and module package paths to absolute paths on the
daemon host. Preview a package with `core.module.preview` and show the
permissions to the operator. Send the same path and exact permissions in
`approved` to `core.module.install` only after approval. Empty permissions
require an explicit `{}`. Uninstall keeps data unless `purge` is true.
Mail methods always use the local operator identity.

Invalid parameters produce -32602. Application failures use -32000 and
expose only safe messages. Error data includes the primary diagnostic, additional findings and request ID. A missing provider or denied service returns
-32003. Never retry writes automatically after losing a response.

## Operator discovery and terminals

`core.harness.inspect` accepts name and optional mode, model, cwd and refresh.
The result extends harness capabilities with optional Notice and Stale.
`core.iteration.screen` takes an id and returns a private string.
`core.iteration.send-keys` takes `{"id":"ID","items":[{"text":"Enter"},{"key":"Enter"}]}`.
Only a running tmux iteration accepts these terminal commands. See the
[operator guide](../../docs/docs/reference/commands.md#terminal-input).

## List cursors

`core.agent.list` and `core.iteration.list` return JSON arrays of up to
100 records and 1,044,480 encoded bytes. Agent configurations must fit in
a single page. Start without `after`. Pass the last agent's `name` or the
last iteration's `id` as `after` until the array is empty. For example,
`{"name":"bob","after":"..."}` reads older iterations for bob. Agent names
sort in ascending order. Iterations run newest first. Module callers can
also page through public agent metadata with `after`.

A watch refreshes its requested page. Mail watches include module purges
because purging a mailbox closes pending requests and retires its address.
They also refresh on iteration starts because claiming queued letters
marks them read in the sender’s mailbox.

## Authorized operation methods

Only the operator registry exposes `daemon.operation.*`. Send an absolute
path to `daemon.operation.preview` to obtain permissions and a digest.
Submit `{"method":"core.image.build","params":{"source":"/src","name":"basic"}}`
to `daemon.operation.start`. Install also requires the preview digest at
the top level and exact approved permissions inside params. A successful
submission returns `operation_id`. Direct service calls remain synchronous.

Use list with before and limit, inspect with id, logs with id, after and
limit, cancel with id, or cleanup with dry_run and older_than. Watch inspect
through daemon.watch. On each snapshot fetch logs after the last delivered
sequence until caught up, including the terminal tail. Notifications can
coalesce. After a lost connection, resume observing by ID. Never retry
start automatically. A crash marks unfinished rows interrupted on reopen.
The database and log files hold only public projections. Use module inspect
for the full installed manifest.
