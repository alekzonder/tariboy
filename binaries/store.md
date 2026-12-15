---
title: tariboy-store
description: A standalone image registry server that stores agent-image blobs and serves a token-authenticated push/pull API.
sidebar:
  label: Image registry
  icon: server
---

A standalone **image registry** server (`cmd/tariboy-store`,
`internal/storesvc` + `internal/storeui`): stores agent-image blobs plus a SQLite
catalog/token DB and serves an HTTP(S) push/pull API with bearer-token auth.
Uploads are capped at 256 MiB and are digest-checked and manifest-validated
before replacing a published image. Slow clients are bounded by HTTP header and
idle timeouts.

## Flags

- `--addr` — default `:8443`,
- `--data-dir` — required,
- `--db`,
- `--tls-cert` / `--tls-key`,
- `--token-file`,
- `--anon-pull`,
- `--allow-insecure`.

The registry runs independently of the [Stores module](/architecture/modules#the-stores-module),
which manages build sources on agent hosts. They have separate data directories.

## Registry clients

`tariboy login` saves credentials on the machine where you run the CLI.
`tariboy push` and `tariboy pull` transfer images directly between that
machine's image directory and the registry. All three commands work with
the local `tariboyd` stopped. A pull writes directly to the image directory
without taking the daemon's in-process locks.

`tariboy-store` embeds and serves its own registry UI (`internal/storeui`).
Tauri ships the [Desktop UI](/architecture/web-ui), which connects to
`tariboyd` over HTTP and WebSocket.
