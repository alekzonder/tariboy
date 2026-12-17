# Tariboy core

Use this Go module to run agents in a local application. The host owns the
runtime and controls access to the API. No daemon or product modules are
required. See the [standalone consumer](../scripts/testdata/core-consumer/main.go)
for a complete example.

From a source checkout, use Go 1.26.3 or later and run
`bash scripts/core-consumer-test.sh`. This builds the separate shim and mail
helpers, creates an external module with local source replacements and tests
a two-agent exchange in a temporary directory. To build just the helpers
run `go build -C next -o ../bin/ ./cmd/tariboy-shim ./cmd/tariboy-mail`.

```go
r, err := core.Open(core.Options{
    BaseDir: dataDir,
    RuntimeDir: socketDir,
    ShimBin: "tariboy-shim",
    MailBin: "tariboy-mail",
})
if err != nil { return err }
defer r.Close()
if err := r.Start(ctx); err != nil { return err }
_, err = r.Images.Build(sourceDir, "local", nil)
if err != nil { return err }
_, err = r.Agents.Create(ctx, core.AgentConfig{
    Name: "bob", Image: "local", Harness: "codex",
})
if err != nil { return err }
it, err := r.Iterations.Start(ctx, "bob")
```

Use absolute data and short private runtime directories. Each helper can
be an absolute path or a command on PATH. Use a fresh data directory.
A missing or empty directory receives a VERSION marker containing 1.
An existing unversioned installation is refused. Back up important files
before manually removing an incompatible directory. Removing the shared
base destroys images used by tbox as well as mail, agent and module data.

A created agent can run manually. Agents.Start enables wake on mail and
optional intervals. Agents.Stop disables automatic launches and requests
cancellation. Inspect Iterations.Get, List and Logs to track the outcome.
Shutdown detaches active shims. Reopen with the same paths and call Start
to recover their results and control sockets. Supply a host Environment
containing only values intended for child processes. By default children
inherit the embedding application's environment. On open the runtime
probes the user's login shell once for PATH and falls back to the inherited
PATH. Set `TARIBOY_SHELL_ENV=1` to preserve an already prepared PATH or
provide Options.Environment explicitly. Run only trusted code.

Agent images stay pinned to a verified digest until an explicit assignment
or reference change between iterations. A private archived copy survives
shared tag removal. Removing an agent retires its name to avoid reusing its
mailbox. Historical files and snapshots are retained. External working
directories are never removed.

Events.Subscribe gives live hints, with a closed channel on overflow.
Register a durable consumer with Events.Replay before its first change,
drain batches, and call Events.Ack after processing each event. On reset
refresh from the services before acknowledging the new boundary.

Prepare and Finished hooks run while the lifecycle lock is held. Do not
call lifecycle mutations from these callbacks. A launch claims up to ten
queued letters. If it fails, those letters remain readable and linked to
the iteration. Start a fresh iteration explicitly to retry the work.
