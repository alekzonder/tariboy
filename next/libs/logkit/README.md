# System logs

Use one writer per path in an existing, trusted directory owned by the
current user. Reserve the filename and its numbered archives (.1 through
.999) for logkit. Files must be private, regular and singly linked.

```go
log, err := logkit.Open(path, logkit.Options{Component: "images"})
if err != nil {
    return err
}
ctx = logkit.WithIDs(ctx, requestID, operationID)
log.Logger.InfoContext(ctx, "Image built", "code", "image.built")
return log.Close()
```

Use constant public messages, validated IDs and trusted component and code
strings. Only those two top-level string attributes survive. Never interpolate
raw errors, process output, module content or credentials. Messages with
controls, URLs, common credential patterns or more than 2048 bytes are
redacted. Close reports write failures that slog discards.

Defaults are INFO, 20 MB per file, five files including current (maximum
1000), and 14 days since last modification. Open and rotation remove expired
archives. A single record can exceed a small size limit.

Read directly with `Read(ctx, path, filter, emit)`. Level is a minimum
(default INFO), Since is inclusive and Component, RequestID and OperationID
match exactly when specified. Tail selects the last matching records
(1–10000, zero streams all). Follow polls every 100 ms until cancellation or
an error. Files rotated out of retention between polls can be lost. The
reader skips malformed and oversized lines and waits for a newline before
emitting a record.

Use a local filesystem with advisory directory locks. Rotation takes an
exclusive lock while changing filenames. Readers take a shared lock while
selecting and opening each file, then release it before calling the consumer.
Expired current files are replaced so followers resume from the beginning
of the new file after a restart.
If a crash leaves only archives, Read still returns retained records in
order. Follow waits for the replacement file after draining the archives.

## Optional OpenTelemetry

Hosts can import the telemetry subpackage for isolated providers. Pass
a dedicated absolute directory below a private, existing parent. Use one
writer per directory. The host owns shutdown after producers stop.

```go
p, err := telemetry.Open(dir, telemetry.Options{
    Service: "example", Tracing: true,
    Local: telemetry.Levels{Level: slog.LevelDebug},
})
if err != nil { return err }
logger := slog.New(p.Handler(nil)).With("component", "core.thread")
ctx, span := p.Provider.Tracer("core.thread").Start(ctx, "core.thread.send")
logger.DebugContext(ctx, "Waiting for refresh", "code", "thread.refresh_wait")
span.End()
return p.Close()
```

Tracing writes private rotating spans.jsonl and logs.jsonl with trace_id and
span_id for correlation. Pass Rotation for the same limits as logkit.Open.
Only supply constant names, messages and event codes. Use validated runtime
IDs. The exporter omits arbitrary attributes, raw errors, status descriptions,
resource fields and environment configuration. A log can arrive before the
span ends. Console, system logs, local telemetry and OTLP each accept their
own minimum level and dotted component overrides. A supplied system handler
must accept DEBUG for lower component thresholds.

Remote.Logs works without tracing. Remote.Traces also requires Tracing.
Set Remote.Endpoint to an HTTPS base URL or numeric loopback HTTP endpoint.
Only the host should read Remote.Token from a private file. The sender
posts OTLP protobuf to /v1/logs and /v1/traces without following redirects.
It flushes every 250 ms or 64 records, with a two-second request timeout.
Each destination buffers up to 1024 records independently. A full queue
drops new records. Warn receives a loss estimate at most once per minute
and on close, counting an entire batch on partial rejection. Keep the
callback quick and independent of this pipeline. Shutdown allows up to
three seconds for network delivery. A crash can lose queued records.

Set Options.Allow to restrict names and messages to a host-owned catalog.
When omitted, the embedding application is responsible for those constants.
Do not pass untrusted input as a message. The telemetry writer drops a
record on rotation lock contention so a reader cannot stall shutdown.
