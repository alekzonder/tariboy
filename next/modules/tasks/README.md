# Tasks provider

See [Tasks and Goal](../../docs/docs/modules/tasks.mdx) for installation,
agent instructions and the access model. Build with `make build-module tasks`
from the workspace root. The release archive contains the host only.

This module depends on public protocol libraries. Only the server opens
`$TARIBOY_MODULE_DATA_DIR/tasks.db`. Operators and tools use the same
command descriptions. After changing them, regenerate the manifest here
with `go test ./internal/cli -run TestManifest -update`.

## Storage and recovery

Keep SQL and transaction boundaries in internal/store. Add numbered goose
migrations under internal/store/migrations/sqlite. Leave published migrations
unchanged and test upgrades with retained rows and rollback on failure.
SQLite is the only supported database. Another dialect needs its own driver,
migrations and concurrency tests. No existing task database is imported.

The provider resolves names to agent instances through the authenticated
host. A local transaction records changes and outgoing events or notices.
A worker checks access again before calling Mail. The recipient instance
is checked by the host inside its own write transaction. Replay uses the
same Mail key. Consumers of tasks.created, tasks.updated and tasks.commented
can deduplicate on data.id. Events contain identifiers, never discussion text.

Goal records the chosen task, pin, iteration, pause and delivery receipt per
agent instance. A pending attempt is persisted before calling the host.
A wake contains a hint. The first goal check in the iteration fixes the
choice. Only the host schedules work and retries unread mail.

Run `GOWORK=off go test -race ./...` here with isolated state. From the
workspace root, `bash scripts/tasks-test.sh` exercises both clients, a
module restart, notification delivery and permission checks with stub agents.
