# Thread attachments implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal** — attach local files to first and subsequent web messages and deliver durable paths on the chosen thread server.

**Architecture** — stream multipart through the authorized connection to a private per-batch directory. Core owns the batch lifecycle. Send references the batch and uses the exact suffix issued with it. Restore history from confirmed metadata.

**Tech stack** — Go 1.26, SQLite/goose/goqu, OpenAPI and OpenRPC generation, TypeScript, React, Playwright.

**Spec** — [Threads attachments](../specs/2026-12-25-thread-attachments-design.md)

## Global constraints

Only next/. No TUI actions, no legacy changes. Temporary HOME, base, runtime and listeners for tests. Keep current text behavior with Core 1.8.0. Attachment support needs 1.9.0. Maximum 8 files, 25 MiB each, 50 MiB total. English UI and keyboard access down to 320 px.

## Review focus

- A connection can change accounts or installations while a form remains open.
- Empty files and repeated names must survive byte for byte.
- A turn can start or finish while the browser waits.
- A missing response cannot cause automatic redelivery.
- Old servers, shims and saved text drafts must remain usable.

### Task 1 — private storage and guarded send

Files — core/attachments.go, core/attachments_test.go, core/internal/storage/migrations/sqlite/00004_attachments.sql, core/threads.go, core/shim/session.go, libs/harnesskit/session.go and startup/removal paths.

- [x] Add failing TestThreadAttachments covering duplicate names, empty content, limits, expiry, restart, deletion, cross-principal send and suffix mismatch. Exercise the idle-only command under an active turn and with a legacy shim.
- [x] Run `go test ./core ./core/shim ./libs/harnesskit -run 'Attachment|IdleOnly'` and confirm red.
- [x] Expose methods on *core.Threads. UploadAttachments(ctx context.Context, principal string, meta AttachmentUpload, receive func([]io.Writer) error) (AttachmentBatch,error) checks sizes against the actual data written and rechecks authorization before publication. AttachmentUpload carries ThreadID, InstallationID, PrincipalID, CWD and Files []AttachmentFile with Name, Size int64, Path. JSON uses snake_case. AttachmentBatch carries BatchID, ExpiresAt (RFC3339 string), Files and Suffix. AttachmentInfo(ctx context.Context, threadID string, ids []string) ([]AttachmentBatch,error) returns pinned batches. SendAttachments(ctx context.Context,p ThreadSend,principal,batchID string) (ThreadSendAck,error) validates and pins before shim delivery. Keep grants unchanged. Export ErrAttachmentInvalid, ErrAttachmentLimit, ErrAttachmentBusy, ErrAttachmentQuota, ErrAttachmentConflict and ErrAttachmentNotFound.
- [x] Repeat tests and migration checks, expect PASS. Commit core and harnesskit.

### Task 2 — authenticated operator API

Files — internal/daemon/transport/{attachments,attachments_test,origins,server}.go, internal/api/threads.go and internal/contract/openrpc.go.

- [x] Add TestAttachmentUpload for invalid origins, identity substitution, overlong/missing parts, real POST round trip and authorization. Run `go test ./internal/daemon/transport -run Attachment` and confirm missing route.
- [x] Implement POST /thread-attachments (metadata JSON then repeated file parts) and POST /thread-attachments/info ({thread_id,batch_ids} → {batches}). Bound bytes and time. Bind optional attachment_batch_id on operator send only, call Task 1 with authenticated principal. Update CoreVersion and generated catalog.
- [x] Rerun transport, API and contract tests, expect PASS. Commit the routes.

### Task 3 — generated SDKs

Files — internal/daemon/transport/openapi.go, internal/clientgen/, sdk/go/http/attachments_test.go, libs/rpckit/sdk/, sdk/typescript/client/, libs/ui-sdk/src/, ui/runtime/, generated api/ and sdk/ files.

- [x] Test the generated multipart operation and info on Go and browser transports including prefix, cancellation, credentials and old server compatibility. Confirm failure with `go test ./internal/clientgen ./sdk/go/http ./libs/rpckit/sdk`.
- [x] Publish Task 2 operations in HTTP 1.1.0, type metadata and result as in Task 1. Generate both clients and add a public useThreadAttachments(serverId: string) returning undefined when unavailable, otherwise {upload(threadId:string,cwd:string,files:File[],signal:AbortSignal):Promise<UploadThreadAttachmentsResult>,info(threadId:string,ids:string[]):Promise<ThreadAttachmentsInfoResult>}. Runtime supplies verified IDs. Preserve 1.8.0 minimum for existing Core calls.
- [x] Run `make generate-clients clients-check`. Expect clean repeat generation. Commit changes.

### Task 4 — browser workflow

Files — libs/design-system/composer.tsx and styles, ui/features/threads/{launch,conversation,source,delivery,index,settings}, libs/conversation/src/store.ts, stories and tests.

- [x] Add failing tests for file-only first send, same-ID server switch, cancelled or failed uploads, retry, lost ack and reload. Run `make ui-test` to see failure.
- [x] Use Task 3 hook, first create then upload. Track local files per verified target and restore the missing-file warning. Send the exact suffix and batch ID, protect current turn, reconcile with client_request_id. Add accessible thumbnails and compact items with verified history paths. Cover both widths and keep existing draft formats.
- [x] Run UI tests, typecheck, lint and Storybook. Commit UI.

### Task 5 — end-to-end verification and delivery

Files — ui/e2e/threads.spec.ts, docs/docs/architecture/{index,state-model}.mdx, docs/docs/security-controls.mdx and ui/README.md.

- [ ] Test first and subsequent sends with a >1 MiB file and two isolated daemons. Verify received bytes and server isolation, then reload history.
- [ ] Update user documentation. Run make check, make full-check and inspect screenshots. Review the full diff including regenerated schemas.
- [ ] Push a PR, wait for green checks, rebase merge. Release the next minor from merged main with the next release scripts and checks. Verify published assets before upgrading this server with a backup and checking version, modules and connectivity.
