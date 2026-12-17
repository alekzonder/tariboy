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
