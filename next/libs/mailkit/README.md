# mailkit

This Go module stores letters in a SQLite connection owned by the host. The
host authenticates the caller, validates address ownership and existence,
reserves `system:mail`, enforces request limits, journals events and wakes
recipients after commit. Mailkit checks the syntax of `scheme:name` addresses
with `ValidAddress`. The client accepts no sender or mailbox identity.

## Storage

Use SQLite with RETURNING support. Configure a busy timeout or serialize
writers. The tests use modernc.org/sqlite. The host chooses the driver.

```go
policy := mailkit.DefaultPolicy()
store, err := mailkit.OpenWithPolicy(db, policy)
if err != nil {
    return err
}
tx, err := db.BeginTx(ctx, nil)
if err != nil {
    return err
}
defer tx.Rollback()
letters, err := store.Send(ctx, tx, "agent:a", mailkit.SendParams{
    To: []string{"agent:b"}, Text: "Ready?", Key: "check-42",
})
if err != nil {
    return err
}
if !letters[0].Duplicate {
    if err := journal(ctx, tx, letters[0].ID); err != nil {
        return err
    }
}
return tx.Commit()
```

All store methods take a transaction. Pass nil for automatic commit and
rollback. With a supplied transaction, always roll it back on any error.

A host can bind a private store handle using `store.WithIteration(id)` for
each authenticated iteration. Send and Reply record `Letter.IterationID`
in the same row as the delivery. The optional JSON field `iteration_id`
is output only. A deduplicated send retains the original producer.
The host store and generated deadline notices carry no iteration ID.

Each distinct recipient gets a separate letter and thread. A nonempty key
reuses the first row for the same sender and recipient, even if the body
changes. On a partial retry, Send marks only reused deliveries with the transient
Duplicate flag. Skip event and wake processing for those rows. This flag stays
out of storage and JSON. Send creates a pending request by default. A notice needs no reply
and cannot have a deadline. Read marks only the recipient's copy and leaves
the request pending. An inaccessible ID returns `sql.ErrNoRows`.

Reply marks a pending request read and answered, and sends a notice in its
thread. An unavailable or closed request returns `ErrClosed`. The host calls
`Expire(ctx, tx, now)` periodically and after restart, repeating until the
result is empty. Each call closes up to Policy.PageSize due requests.
The persistent mail_outbox holds deadline notices until the agent has space. The first committed transition wins.
Times use UTC with nanosecond precision in the Unix int64 nanosecond range.

## Client and tmail

Inject an authenticated caller that implements `mailkit.Caller`.

```go
client := mailkit.Client{RPC: caller}
return cli.Run(ctx, client, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv)
```

| Method | Input | Result |
| --- | --- | --- |
| core.mail.send | SendParams | []Letter |
| core.mail.reply | ReplyParams | Letter |
| core.mail.list | ListParams | []Letter |
| core.mail.read | ReadParams | Letter |
| core.mail.current (agent only) | CurrentParams | []Letter |
| core.mail.ack (agent only) | ReadParams | Letter |

Agents use Peek for read and Current for the assigned batch. Neither changes read state. Reply handles requests and Ack handles notices. Claim assigns a FIFO batch within BatchSize and MaxBatchSize.
FinishDelivery counts completed attempts and technical errors separately
and schedules retries in the iteration transaction. Pending requests and
unread notices count against MaxQueueSize per agent. A full queue returns
ErrQueueFull. MaxMessageSize counts subject and text bytes together.

`Client.Current` reads pages until the host returns an empty page. Letter IDs
must increase within and across pages. A repeated or out-of-order ID stops
the call with an error and discards the partial batch.

By default List returns a prefix of up to 100 letters and 768 KiB of compact JSON in
increasing ID order, including read and closed letters. Continue with After
(`--after`) set to the last ID until an empty page arrives. Sent selects
outgoing letters. Thread selects both directions visible to the caller.

Use a 1 MiB or larger RPC frame with enough space for the envelope. Bound
incoming requests at the host. Send checks the complete JSON array across
all recipients against MaxResultSize, reserving 1 KiB for status changes and
deadline notices. Reply checks the resulting letter including its inherited
subject against the configured page budget. Roll back the host transaction on
`ErrTooLarge` and reduce the text or recipient count before retrying.
Expire is an internal batch operation. Publish its notices individually.

```sh
tmail send --to agent:b --text 'Ready?' --deadline 2030-01-01T10:00:00Z
tmail --json inbox
tmail read 7
tmail reply 7 'Ready'
tmail thread 7
tmail sent --after 7
```

Use `TMAIL_FORMAT=json` for JSON by default. A dash as text reads up to
1 MiB from stdin. Exit codes are 0 for success or help, 2 for command
syntax errors and 1 for operation errors. The CLI starts no services.

Run `go test -race ./...` and `go vet ./...` in this directory.

When reusing an address for a new owner, call Store.Retire in the removal
transaction. It replaces the old address with a unique retired identity and
closes pending requests. Other correspondents keep their letters.
