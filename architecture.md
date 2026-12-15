---
title: Daemon architecture
description: How tariboyd owns core state, agent execution, APIs, plugins, policy, and recovery.
sidebar:
  label: Overview
  icon: layers
---

## The daemon (`tariboyd`)

`tariboyd` is the long-running process at the center of the system
(`cmd/tariboyd`, `internal/core/daemon`). It owns:

- the **agent lifecycle** — create, start/stop the loop, run iterations, reap,
  and remove in one of three modes (see
  [Agent-owned tables](/docs/architecture/state-model#agent-owned-tables));
- the **mailbox** — letters between agents, the customer, plugins and daemon components;
- the **core SQLite store** — `tariboyd.db` holds agent configuration,
  iterations, mail, AI accounting, module registrations and references.
  Each module owns its own data. [Tasks](/docs/architecture/modules#the-tasks-module)
  keeps queues, task trees, Goal and workflow state in `tasks.db`.
  [Assessments](/architecture/modules#the-assessments-module) stores
  assessment history in `assessments.db`. [Stores](/architecture/modules#the-stores-module)
  keeps the source catalog and automatic build results in `stores.db`.
- the **plugin supervisor** — spawns, health-checks, and restarts plugins and
  modules;
- the **module gateway, module API and event log** — they route operator and
  agent requests to modules and let modules call the core (see
  [Core and modules](/docs/architecture/modules));
- the **AI proxy** — every LLM call flows through it;
- API and WebSocket surfaces for clients. The Desktop UI is shipped by Tauri,
  not embedded in the daemon.

## System context and trust boundaries

The daemon is the one durable control plane on a host. Desktop and the
operator CLI are clients; harnesses are supervised workers; plugins are
supervised integrations. None of them owns a second copy of product state.

```mermaid
flowchart LR
  operator[Operator or automation] -->|tariboy CLI: Unix socket or authenticated TCP| api
  desktop[Desktop app] -->|loopback HTTP and WebSocket| api
  desktop -->|SSH local forward| remote[Remote loopback daemon]

  subgraph daemon[tariboyd on one host]
    api[Operator API and event hub]
    agentapi[Per-agent capability sockets]
    manager[Loop manager]
    proxy[In-process AI proxy]
    plugins[Plugin supervisor]
    gateway[Module gateway and module API]
    store[(SQLite and agent files)]
    api <--> store
    agentapi <--> store
    manager <--> store
    proxy <--> store
    plugins <--> store
    api --> gateway
    agentapi --> gateway
  end

  manager -->|one supervised iteration| shim[tariboy-shim and harness]
  shim -->|identity-bound capability calls| agentapi
  shim -->|short-lived scoped token| proxy
  plugins -->|mail and declared API| daemon
  gateway -->|commands, routes, hooks| modules[Module processes]
  modules -->|module API with a per-start token| gateway
  modules --> db[(Private module databases)]
```

| Surface | Typical client | Boundary and identity |
| --- | --- | --- |
| Operator API | Desktop, CLI, automation | Unix socket by default; a TCP listener requires the configured bearer-token policy. The optional HTTP/WebSocket listener accepts loopback addresses only. |
| Agent capability socket | Skill-local scripts plus the legacy `tasks` and `i-am-done` compatibility shims | One Unix socket per agent. The daemon derives the agent and current iteration, so request JSON cannot impersonate another caller. |
| Module API | A running module | `/api/module/v1/` on the daemon socket or the private socket for Tasks, Assessments and Stores. The module token lasts for one start and grants only the manifest's permissions. |
| AI proxy | Harness or plugin making an LLM request | Loopback listener plus a short-lived iteration- or plugin-scoped token. Upstream provider keys remain in the daemon. |

The Android app has no daemon of its own. It reaches a daemon through a port
the user forwards to the phone's loopback, or through an HTTPS server, and the
loopback listener allows its origin `http://tauri.localhost`.

Remote Desktop access is an SSH local-forward to the remote daemon's loopback
listener. System OpenSSH retains host-key verification, agent forwarding,
ProxyJump, and interactive authentication. See [Security and
controls](/docs/security-controls) for the full transport and credential rules.

## Components and ownership

| Component | Owns | Does not own |
| --- | --- | --- |
| Store and migrations | `tariboyd.db`, configuration, agent and message records, and durable outboxes | UI state or a second in-memory source of truth |
| Agent store and loop manager | Agent configuration, per-agent engines, iteration adoption, shim refresh, and orphan-session reaping | Harness business logic |
| Loop engine and shim runner | At most one iteration per agent, prompt preparation, timeouts, completion, and process supervision | Task state rules |
| Stores module | Source catalog, Git, automatic builds, skill installation, image transfers and `image-creator` | Image publication or local source directories |
| Image store and builder | Built plugin/prompt artifacts addressed by ref id, source snapshots and provenance | Harness/model/runtime policy or editable sources |
| Image artifact service (`internal/core/imageartifact`) | A consistent export of one published image, runnable archive validation and installation under the target name lock | Portable archive wrapper or preview lifetime |
| Portable image service (`internal/imageportable`) | [Import and export](/images#import-and-export) wrapper, preview IDs and staged files | Published image paths, image locks or provenance |
| Mail | Letters, recipient checks, inbox caps, attempts, dead letters, and the wake and hint hooks | Direct process-to-process delivery guarantees |
| Assessments module | `assessments.db`, immutable assessments of iterations and tasks, image and workflow snapshots, and on-demand metrics | Task state, AI accounting or writes through the operator API |
| Tasks module | `tasks.db`, Goal, queues, task trees, comments, relations, pools, triggers, notifications, workflow bindings, queue secrets, transition requests, and script run records | Agent authentication or core agent configuration |
| Workflow supervisor and recorders | Scheduling checks, watches and queue sources, supervising their process groups, recording exits and recovering unfinished runs | Applying verdicts to task and queue state |
| Plugin host | Plugin and module process lifecycle, plugin tokens, bundled discovery, leftover-process eviction, module agent program links, and delivery of each plugin's inbox to its `/deliver` | Provider credentials in plugin environments |
| Module gateway (`internal/core/gateway`) | Activating a module's commands and routes, forwarding operator and agent requests with identity headers, and `503 module_unavailable` while a module is down | What a module's command does |
| Module API and event log (`internal/core/moduleapi`, `internal/core/modevents`) | The routes a module calls, their permissions, the one-time legacy table handover, and the durable `module_events` log | A module's own database |
| AI proxy and pricing catalog | Provider routing, scoped tokens, budgets, immutable request costs, daily model-price refresh, usage, and transcripts | Durable provider keys or proxy leases in SQLite |
| API and event hub | Command registry, REST responses, and resumable event hints | State changes outside their owning services |

The daemon creates a shared audit recorder for each agent. Loop lifecycle
entries, mail actions, proxy decisions, and shim log tails therefore describe
one coherent agent timeline, while a WebSocket event remains only a replayable
delivery hint.

## Directories

Path resolution lives in `internal/core/paths`:

- **Data dir** — `$TARIBOY_BASE_DIR`, else `~/.tariboy`. Holds the DB,
  agent working dirs, built images, and side-by-side external plugin
  versions with each plugin's working directory under `plugins/<name>/`.
- **Runtime dir** — `$TARIBOY_RUNTIME_DIR`, else `~/.tariboyd`. Holds the
  control socket (`tariboyd.sock`), pidfile, and log.

Operator `PUT /api/files` (`files upload`) accepts a file `name` and base64
`content`, stores up to 16 MiB decoded under `files/<unique-directory>/<name>`
in the data directory, and remains available for compatible clients. Desktop
Send files, Attach, terminal-drop, and `tariboy cp` instead stream raw bodies up
to 1 GiB through `PUT /api/files/raw?name=...`. Both routes return `path`,
absolute `abs`, and `bytes`.
These uploads belong to the server independently of agents and tasks; agents
on the same server can read the returned absolute paths. The former
agent-scoped PUT route and `agent push` command are removed. Uploads
are ordinary owner-only files, excluded from support bundles, with no automatic
retention. The server rejects path components and control characters in names
and confines filesystem operations with `os.Root`. The raw route rejects a
declared oversized body before reading it, also bounds unknown-length streams,
and removes its partial file and unique directory after any failed upload.

The data directory also holds each agent's working/configuration files and
iteration evidence. The core database holds agents, iterations and mail.
Tasks stores task records, idempotency keys and notification outboxes in
`<base-dir>/plugins/tasks/workdir/tasks.db`. Assessments stores its records in
`<base-dir>/plugins/assessments/workdir/assessments.db`. Stores owns
`<base-dir>/plugins/stores/workdir/stores.db`. The global agent shell script lives
on disk at
`<base-dir>/global-agent-shell.sh`; an agent may additionally have
`<base-dir>/agents/<name>/agent-shell.sh`. Both are owner-only files, written
atomically after Bash validation, rather than SQLite configuration.
The owner-only proxy handoff file (`aiproxy-handoff.json`) intentionally sits
outside SQLite, audit logs, and support bundles because it contains active,
short-lived proxy leases required to adopt live harnesses after restart.
The same data directory contains `model-prices-litellm.json`, an owner-only
cache of validated external pricing data. SQLite remains authoritative for the
managed price rows derived from that cache. The cache is also excluded from
support bundles; see [Security and controls](/docs/security-controls#pricing-catalog-boundary).

## Startup, execution, and shutdown

```mermaid
sequenceDiagram
  participant O as OS or daemon command
  participant D as tariboyd
  participant S as SQLite
  participant M as Loop manager
  participant P as Plugins and AI proxy
  participant C as Clients

  O->>D: start with paths and listener options
  D->>D: resolve PATH, paths, socket guard, and PID file
  D->>S: open database and run migrations
  D->>D: resolve customer login and absolute paths
  D->>D: prepare the bare image and ensure proxy defaults
  D->>D: read and validate local model-price cache
  D->>S: replace managed price rows when the cache is valid
  D->>P: bind proxy and prepare plugin host
  D->>D: build manager and API, then serve the private module API
  D->>D: declare enabled Tasks, Assessments and Stores before link and registration cleanup
  D->>M: refresh shims and reconcile live iterations
  D->>P: start enabled plugins and modules unless modules are off
  D->>D: refresh stale prices without blocking clients; run background workers
  D->>C: bind the API listener and optional HTTP/WS listener, then serve them
  D->>D: wait up to ten seconds for enabled Tasks to attempt registration, then serve proxy and report ready
  O->>D: cancellation, controlled stop, or a listener failure
  D->>C: stop API listeners, then the proxy, and wait for them
  D->>D: cancel and drain background workers
  D->>M: drain managed loops and capability servers
  D->>P: stop plugins and modules
  D->>D: stop private module API
  D->>S: flush and close durable state
```

`daemon.Run` (`internal/core/daemon`) is a short sequence of phases, each in its own
function with a typed result: process setup (logger, `PATH`, paths, the socket
guard and PID file), store and telemetry, Tasks configuration, AI proxy, plugins, loop
manager, runtime start, background workers, and serving. Each phase pushes the
stop of every resource it creates onto one shutdown stack right after it
creates the resource. The stack runs last-pushed first on every return path, so
a resource always stops before the resources it uses. The order is:

1. Signal [module operation leases](/docs/architecture/modules#workflow-build-operations)
   and event long polls to end, then stop and await the API servers
   (Unix socket or TCP, and the HTTP/WS listener).
2. The access log.
3. The AI proxy, awaited.
4. Background workers, canceled and awaited.
5. Cancel and await the remaining image and workflow builds in the shared
   runner. Each records the status `interrupted`.
6. The loop manager, including agents' tools servers.
7. Plugins and modules in parallel, then the private module API, AI proxy
   listener and pending limit events. Each running module gets its
   `module.stop` hook before `SIGTERM`.
8. Telemetry flush, then the SQLite store, then the PID file.

All listeners bind before the daemon reports itself started, so a busy HTTP
port fails startup synchronously. A later API listener failure follows the
same shutdown order. During a controlled stop the private module API remains
available until the manager has closed the agents' tools sockets and the
modules have stopped.

An embedder or an in-process test can pass `Options.Ready`. Before serving
the AI proxy and calling `Ready`, the daemon waits for the primary API to
start serving and then up to ten seconds for the initial
[Tasks registrations](/docs/architecture/modules#tasks-startup). Cancellation
before serving skips both. Cancellation during the registration wait skips
the proxy and still calls `Ready`. Even a failed registration pass ends the
wait. The proxy uses the last committed limits.

[Tasks recovery](/docs/architecture/modules#supervised-tasks-startup)
runs independently of agent reattachment. The daemon can report ready
while Tasks still answers 503. Check `tariboy tasks list --limit 1` for
a successful read. An absent, disabled or removed provider or a daemon
started with `--modules=off` skips this wait. Agents then run with
ordinary mail and no Goal preparation.

A listener can fail while the daemon's parent context is still live.
The API shutdown step calls `StopOperations` before HTTP shutdown so that
held responses can end within the ten-second drain window. Leases also
observe parent cancellation directly so that concurrent token revocation
cannot turn a daemon interruption into a module failure.

The daemon fails before serving if it cannot prepare the data directory, bind a
safe socket, detects an already-live Unix daemon, cannot parse the requested
listener, or receives a non-loopback HTTP address. A shim refresh failure is
logged for its agent without preventing unrelated agents from starting.

The daemon runs the schedule publisher, delivery to module addresses,
AI ingestion, pricing and budget workers, [nightly maintenance](/docs/architecture/state-model#nightly-backup-and-data-retention),
loop engines and plugin supervisors.

The supervised Tasks process runs the notification publisher, Goal
reconciler and workflow dispatcher. It runs checks, watches and queue
sources through `tasksmodule.Supervisor` in `internal/modules/tasks/workflow_supervisor.go`.
Each script runs under a separate recorder that enforces the timeout even
while the daemon is down. On restart or update the worker detaches. On a
plain stop it asks the recorders to interrupt their scripts. The next worker
accounts for both tables of running jobs before claiming new work. It follows
live runs and commits recorded results through the task service. A lost
run is interrupted individually. See
[Workflow script handoff](/docs/architecture/modules#workflow-script-handoff).

### Background operations

An image build and a workflow build are operations (`internal/core/operations`).
`POST /api/images/build` and `POST /api/workflow-images/build` check their
arguments in the request. An argument error answers at once with its error
code. Otherwise the daemon records the operation and answers at once with
`{operation}` in the status `running`. The core runs image builds and
Tasks runs [workflow builds](/docs/architecture/modules#workflow-build-operations)
under an operation lease. With `wait: true` the caller waits for the finished
operation or the build error with its code. Compose and automatic Store builds
use `wait`. Disconnecting ends only the caller's wait. Once the runner accepts
an image build, the build uses the runner's context. If shutdown cancels
that context, the build stops waiting for the catalog lock immediately.

Each operation writes its log to `<base-dir>/operations/<id>.log`: the build
steps, the output of `npx skills experimental_install`, the wait for the image
name lock and the result or the error. Each status change and each log line
emits an `operation` event. Clients read operations with these routes:

| Route | Result |
| --- | --- |
| `GET /api/operations?page=N&limit=M` | One page, newest first, and the total. `limit` is 1 to 200, 50 by default. |
| `GET /api/operations/{id}` | One operation with its result or error. |
| `GET /api/operations/{id}/log?offset=N` | Up to 1 MiB of the log from byte `offset`, the next offset, the log size and whether the operation ended. |
| `GET /api/operations/{id}/log/download` | The whole log file. |
| `GET /api/operations/ws` | A hint frame `{id, status, ts}` for each `operation` event. The client then reads the operation and the log over HTTP. |

There is no operator command to cancel a build. A daemon stop interrupts
running builds, and the next start marks rows that are still `running` as
`interrupted`. A failed image build restores the previous image tags, so an
interrupted build leaves no partial image.

Shutdown stops the API listeners and the proxy first, then cancels and awaits
the pricing worker and the other workers before loops, plugins and SQLite stop.
That ordering prevents a request, a catalog publication, a final outbox, or a
usage write from racing a closed database.

### Store image builds

The core image builder opens a [source stream](/architecture/modules#private-store-source-stream)
on the supervised Stores process. For a
[`STORE/IMAGE` build](/images#automatic-refresh-and-build), the catalog takes
the same lock used for refresh and workflow sources. It opens the working
copy for a manual build or exports `HEAD` for an automatic build. The core
checks the image name and tags before the catalog installs skills and
assembles any `extends` layers.

The core freezes the prepared source once, recalculates default tags from
the snapshot and takes the image name lock for publication. It rechecks
the source under that lock. Losing the source before commit aborts publication
and restores previous tags. A committed result survives a later disconnect.
A direct `--path` build uses the same capture and publication steps without
opening the catalog. Git, installation and assembly run outside the image name lock.

The catalog keeps the source and its lock through publication because an
assembled layer can still refer to files in the export. On success, failure
or interruption, it removes the temporary assembly first, then any export,
and releases the catalog lock last.

## Harness model catalog

`GET /api/harnesses/{type}/models` (CLI: `tariboy harness models TYPE`) returns
`{harness, models: [{id, label, efforts}], efforts, error}` for one harness as
installed on the daemon host, so Desktop asks the host the agent will run on,
including a remote one behind its SSH tunnel. The daemon runs the harness CLI
in its own environment:

| Harness | Source |
| --- | --- |
| Claude Code | Fixed list: `fable`, `opus`, `opus[1m]`, `sonnet`, `haiku`; efforts `low`, `medium`, `high`, `xhigh`, `max` (the CLI has no model list command) |
| Codex CLI | `codex debug models`: models with `visibility: list`, each with its `supported_reasoning_levels` efforts |
| Cursor CLI | `agent models`: `id - Name` lines; no separate effort list |
| OpenCode | `opencode models`: one `provider/model` per line; no effort list |

Each run is bounded to 20 seconds and 4 MiB of output. A successful catalog is
cached in daemon memory for five minutes per harness; `refresh=true` (CLI
`--refresh`) asks the CLI again. A missing, failing, or unparseable CLI still
answers HTTP 200 with empty lists and an `error` text; only an unknown harness
is a `bad_harness` request error. The catalog reflects the daemon environment,
not an agent's own environment overrides such as a different `CODEX_HOME`, and
`codex debug models` may refresh its catalog over the network with the
account's login.

## First-run setup

The [Compose module](/architecture/modules#the-compose-module) starts a
background routine once per daemon start. It asks the daemon to register
the default Store `tariboy` through Stores and build
`tariboy/basic` through `image.build`, as an operation with the initiator
`onboarding`. The rules for when it registers and builds are in
[Images](/docs/images#the-default-store). `TARIBOY_ONBOARDING=off` or
`tariboyd --onboarding=off` skips the routine at start. Without Compose the setup routine and its two routes are absent.

Compose reads host facts and requests setup actions over the private
[module API](/architecture/modules#compose-callbacks). The daemon uses
the gateway to call [catalog.read and catalog.add](/architecture/modules#setup-services).
Only the background worker waits for an expected provider at startup.
`onboarding.status` reads names and sources without Git, filesystem scans or
the catalog lock. It reports `pending` during that wait and `failed` if the
catalog is unavailable, preserving the other status fields.

Onboarding matches the default Store by name (`tariboy`) or source.
The daemon config key
`onboarding.default_store` holds `registered`, `failed` or `removed`.
`store.remove` records `removed` even if the default source had another
name, preventing automatic registration on restart. Error messages and the
starter image state stay in Compose memory. Restarting the process does
not repeat the automatic work. An operator can retry explicitly.

Two commands read and drive it:

| Command | Route | Result |
| --- | --- | --- |
| `onboarding.status` | `GET /api/onboarding` | `OnboardingStatus` |
| `onboarding.retry` | `POST /api/onboarding/retry` | `OnboardingStatus` |

`OnboardingStatus` has these fields:

- `default_store`: `{state, name, source, error}`, where `state` is `registered`, `failed`, `removed` or `pending`.
- `starter_image`: `{state, ref, error}`, where `state` is `ready`, `building`, `failed`, `skipped` (an image named `basic` already existed) or `pending`.
- `harnesses`: `{type, found, install}` for `claude`, `codex`, `opencode` and `cursor`. `stub` is never in the list.
- `agents`: the number of agents on the host.

A Store that exists is `registered`, whatever the config key says. On a daemon
with onboarding off, a missing Store is `failed` with the reason, so a client
stops waiting. `onboarding.retry` starts the routine in the background, also
on such a daemon, and returns the current status. A call while the routine
runs only returns the status. Harness detection uses the PATH lookup of the
missing-tools check. It is cached for five minutes, and `refresh=true` (CLI
`--refresh`) looks again. When a clone or a build fails and `git` or `npx` is
missing on the daemon PATH, the error starts with that tool and its install
hint. `daemon.status` does not change.

## Managed model-price lifecycle

The daemon owns one model-price catalog sourced from LiteLLM's fixed published
HTTPS document. Startup synchronously reads the local cache because that read
is bounded and does not use the network. A missing, stale, or rejected cache
does not prevent the proxy from becoming ready: built-in fallback prices and
operator-managed overrides remain available, while a missing or 24-hour-old
cache triggers a network refresh in the background. The same awaited worker
checks again every 24 hours until daemon shutdown.

A refresh validates the complete candidate before changing published state.
It atomically replaces the owner-only cache, replaces only `litellm` database
rows in one transaction, and finally swaps the complete in-memory generation.
Those ordered recovery points ensure requests see one full generation. If
database publication fails after the cache rename, the active runtime
generation remains unchanged and the next startup reconciles the valid cache.
See [AI proxy and audit](/docs/architecture/ai-proxy#pricing-catalog-and-request-costs)
for source precedence, request accounting, and diagnostics.

## Agent iteration and durable delivery

An agent has one on/off switch, **enabled**, set by Start and cleared by Stop;
**interactive** is a separate setting for the Terminal session. The loop engine
launches autonomous iterations only while the agent is enabled, carries no stop
policy `error_reason`, and does not use the terminal-only `bare:latest` image.
Its loop engine serializes work: a timer, explicit trigger,
or a letter in its inbox may request work, but only one iteration
runs at a time.

```mermaid
sequenceDiagram
  participant B as Mail or timer
  participant E as Agent loop engine
  participant R as Shim runner
  participant H as Harness
  participant T as Tools or Tasks socket
  participant DB as SQLite

  B->>E: coalesced wake
  E->>DB: reload config and inspect pending work
  E->>R: start one iteration
  R->>DB: persist a running iteration
  R->>H: launch tariboy-shim and harness
  H->>T: identity-bound mail, tasks, and completion
  T->>DB: durable mutation plus audit/event state
  H-->>R: done, error, timeout, or killed
  R->>DB: persist terminal outcome
  E->>DB: apply timeout, error, and idle policy
```

Message-triggered work requires an enabled loop and an open letter in the
agent's inbox, but no positive timer interval. Open letters enter the prompt
in bounded batches, requests before notices. A request closes only when the
agent replies to it; a notice closes only after an iteration that ends
`done`. Any other outcome, including `no_i_am_done`, a harness error, a
timeout, or a kill, leaves both open for redelivery. See [Agents and the iteration
loop](/docs/architecture/iteration-loop) and [The shim](/docs/architecture/shim)
for the detailed scheduler and watchdog behavior.

```mermaid
flowchart LR
  mutation[API or skill-script mutation] --> transaction[One SQLite transaction]
  transaction --> state[Authoritative rows and event]
  transaction --> outbox[Durable outbox intent]
  outbox --> publisher[Background publisher]
  publisher --> mail[Letter in the inbox]
  mail --> wake[Coalesced loop wake]
  wake --> read[Agent reads current state]
  state -. reconnect and replay .-> client[Desktop or operator]
```

## Failure, recovery, and observability

| Condition | Automatic behavior | Evidence or operator action |
| --- | --- | --- |
| Daemon restart during a live shim | Replacement daemon adopts persisted running iterations and proxy handoff leases. It reaps a tmux session only when no live iteration owns it. | Inspect agent/iteration state and audit; never start a second daemon against the same base directory. |
| Daemon or module restart during a script run | `tariboy update`, `tariboy daemon restart` and a module crash or restart leave the run running, and the next `scripts` module process publishes its original exit code. `tariboy daemon stop`, `plugin disable scripts`, or a process lost at restart, records `interrupted`. | Inspect the run with `script runs` and its log; rerun an interrupted run explicitly. |
| Harness timeout or error | The shim records a terminal outcome; loop policy may restart or stop future work. Open letters render again. | Review result, shim logs, audit, and agent loop policy. |
| Plugin or module failure | The host health-checks and restarts enabled plugins and modules; open letters to a plugin are delivered again. While a module is down, its routes answer `503 module_unavailable` and the rest of the daemon works. | Inspect `tariboy plugin ls` and `tariboy plugin logs NAME`; never place upstream AI credentials in plugin configuration. |
| Model-price refresh failure | The proxy keeps the last valid runtime generation, or built-in fallbacks when none has loaded. The next daily check retries. | Inspect `pricing_catalog_error` daemon logs/events; fields are bounded to source, generation time, model count, and a stable error class. |
| Missed notification or daemon crash | The durable notification and close outboxes and the address delivery cursor replay pending intent; task state remains in SQLite. | Inspect task event history; the publisher retries on its own. |
| Budget denial | Proxy rejects/reports before provider access and records usage/audit evidence. | Inspect usage, budgets, and the sensitive per-iteration transcript. |

Structured daemon logs, per-agent audit JSONL, iteration results, task
events, usage records, and optional OpenTelemetry signals make the system
observable.

The daemon writes two logs in its runtime directory (`~/.tariboyd` by
default). `tariboyd.log` is the application log: the launcher sends the
daemon's stdout and stderr to it. It has startup lines, warnings and errors,
and one `WARN` line `slow or failed http request` for each request on an
operator listener that takes 500 ms or more or ends with a 5xx status.
WebSockets, SSE requests and successful `POST /api/module/v1/operations`
responses stay open by design and are exempt from the slow request warning. A long poll, such as a module's
`GET /api/module/v1/events?wait_s=25`, is slow only when it takes 500 ms more
than the `wait_s` it asked for. `tariboyd.access.log` has one JSON
line per request on those listeners with the method, path, status and
`dur_ms`. Calls over the private module API bypass the access log. The daemon
rotates the access log at 50 MB and keeps three old copies
(`tariboyd.access.log.1` is the newest). The CLI and Desktop launchers move a
`tariboyd.log` that is larger than 50 MB to `tariboyd.log.1` before they start
a daemon. `tariboy daemon logs` shows only `tariboyd.log`.

The daemon has one writer connection for core SQLite writes. The reads that the
UI polls — daemon status, the agents list, the mailbox and
the image list — use a separate pool of four read-only connections. WAL mode
lets those reads see the last committed state while a write is open, so they do
not wait behind the writer. OTLP stays off until an endpoint is explicitly configured. Proxy
transcripts are sensitive data and support bundles intentionally exclude them.

## Key daemon flags

`tariboyd` accepts flags only. Unexpected positional arguments produce a
usage error and exit status 2.

- `--base-dir` — override the data dir.
- `--listen` — `unix` | `unix:/path.sock` | `tcp:HOST:PORT`.
- `--auth-token-file` — required for non-loopback TCP.
- `--http-addr` — loopback JSON API/WebSocket listener; pass `""` to disable
  it. `--web-addr` remains a deprecated compatibility alias.
- `--modules=off` — skip plugin and module discovery and startup,
  including Tasks, Scripts, Assessments, Stores, Compose and Telegram.
  `TARIBOY_MODULES=off` does the same; the flag wins. See
  [Core-only mode](/docs/architecture/modules#core-only-mode).
- `--log-level`, `--version`.

## Command registry

Every operator command of the core is one `registry.Command` in
`internal/core/commands`. A module's commands come from its manifest and are
registered through the gateway. The host declares
[Tasks](/architecture/modules#the-tasks-module),
[Assessments](/architecture/modules#the-assessments-module) and
[Stores](/architecture/modules#the-stores-module) before
agent reattachment when installed and enabled. The CLI parser, the daemon
HTTP router, `--help-json` and `/api/openapi.json` all use the registry.
[Service routes](/docs/architecture/modules#service-routes) use the
module socket and have a separate contract.

- **Arguments are bound once.** `registry.Call` runs `registry.Bind` before a
  handler: a missing required argument is answered `400 missing_param`, and a
  value of the wrong type (`"abc"` for a number, a number for a string) is
  answered `400 invalid_param`. The HTTP router, the CLI, plugin commands and
  internal callers all go through it. An empty query value such as `?limit=`
  counts as omitted for a number or a boolean. An argument with an OpenAPI
  `Schema` keeps the shape it was sent in, and undeclared keys pass through.
- **Handlers read typed values.** A handler receives `registry.Request` with
  the transport context and the bound `Params`, and reads them through the
  accessors in `internal/core/registry/params.go` (`String`, `Trimmed`, `Int`,
  `Bool`, `Strings`, `Has`, `Decode` and the optional forms). A guard test
  keeps raw map assertions and local coercion helpers out of
  `internal/core/commands`.
- **Errors map once.** `internal/core/api/errors.go` maps a domain error to its
  HTTP answer for both the operator API and the per-agent capability socket:
  `api.UserError` and errors implementing `PublicError()`, including Tasks
  domain errors and typed service errors, carry their own status, code,
  message and details. Mail errors also carry their own status and code.
  Parameter errors are `400` and not-found sentinels are `404`. The gateway
  passes through module errors, including assessment and metrics errors,
  with their status, code, message and details.
  Any other error is `500 internal` with a fixed text, and its detail goes only
  to the daemon log. Both servers decode JSON bodies with the same size limit
  and a fixed `bad_json` text.
- **Some commands run in the CLI.** A command with `Local` runs in the CLI
  process instead of over HTTP: `daemon start|stop|restart|status|logs`,
  `update`, the `compose` verbs, `image build`, `workflow build`,
  `operation ls`, `operation log`, `metrics task` and `metrics server`.
  `daemon status`, the build verbs, the operation verbs and the metrics verbs
  also keep their HTTP routes; the CLI side of a build starts the operation
  and reads its log over the socket, and the CLI side of a metrics verb reads
  the report over the socket and prints it as tables.
  `AbsPathArgs` names the path arguments the CLI makes absolute, and
  `ExitCodeFrom` derives the CLI exit code from a result.
- **Compose reads files on the operator's machine.** Both help surfaces
  list the same Compose verbs and flags. Only `cmd/tariboy` binds them to
  `internal/compose`, which resolves paths and environment variables and
  calls the daemon over the selected socket. Offline validation needs no
  daemon. The CLI and the server's team import handlers share the YAML
  types and validation rules in `internal/composefile`. Team imports
  require the referenced images to be present on the server.
- **Image registry commands run only in the CLI.** `internal/core/commands`
  defines `login`, `push` and `pull` once for both `tariboy --help-json` and
  `GET /api/help.json`. Before module and plugin discovery, `cmd/tariboy`
  passes the handlers that use `internal/regclient` to
  `BuildRegistryWithTransfers`. The daemon's `BuildRegistry` reserves all
  three names without linking the client. The commands have no daemon HTTP
  routes and their daemon handlers return `cli_only`.
- **Results are typed Go structs.** A handler returns a named struct, never
  `map[string]any`, and the command declares it with
  `registry.WithResult[T](registry.Command{...})`. The helper derives the JSON
  Schema of `T` with `github.com/invopop/jsonschema`, adds `T` and every named
  struct it reaches to `Schemas` under its Go type name, and sets
  `ResultSchema` to `{"$ref": "#/components/schemas/T"}`. For a slice of a
  named struct, such as `[]StoreView`, `ResultSchema` is an array of that
  reference. `/api/openapi.json`
  copies `Schemas` into `components.schemas` and puts `ResultSchema` under
  `result` in the `200` envelope. The rules follow `encoding/json`:
  - the `json` tag names a property;
  - a field without `omitempty` is required, a field with it is optional;
  - a pointer field must carry `omitempty`, or registration panics;
  - every struct schema has `additionalProperties: false`;
  - an embedded struct adds its fields to the parent;
  - an enum is a string type whose `JSONSchemaExtend` method sets `Enum` from
    its Go constants;
  - a value that can be JSON `null`, such as a nil slice, carries
    `jsonschema_extras:"nullable=true"`;
  - a result whose shape the code does not own, such as a plugin's action
    result or the daemon config keyed by config name, is a named struct with
    a `MarshalJSON` method that keeps the wire format and a `JSONSchema`
    method that describes the open shape.

  Two different schemas under one component name in one command also panic at
  registration. Every command in `internal/core/commands` uses this form. The
  result types of a domain are in its `*_types.go` file, for example
  `agents_types.go`. The task commands of `internal/modules/tasks` name their
  result types in its `taskResultTypes` table and declare them with
  `modkit.WithResult`, which derives the schema the same way. The field
  descriptions and enums of the `internal/modules/tasks/tasks` types come from
  `jsonschema:"description=..."` tags and `JSONSchemaExtend` methods. These
  methods use the `apischema.Schema` alias to preserve the generator's method
  signature. `internal/modules/assessments` also uses `modkit.WithResult`
  for its four commands. No command has a hand-written `ResultSchema`.
- **The spec is a checked contract.** These tests in `internal/core/commands` keep
  `/api/openapi.json` and the code together:
  - `TestHTTPCommandsDeclareResultSchema` fails for an HTTP command whose
    `ResultSchema` is not a component reference or an array of one. There is
    no exception list.
  - `TestCommandsReturnNoRawMaps` (`result_guard_test.go`) parses the
    package's non-test files and fails for a function with the handler result
    `(any, error)` that returns a `map[string]any` literal,
    `make(map[string]any)`, or a variable filled from one.
  - `TestCommandsDeclareConsistentComponents` fails when two commands declare
    one component name with different schemas. Give result types a domain
    prefix, such as `StoreView`, not a generic name such as `Item`.
  - `TestOpenAPISnapshot` compares the served spec with the committed
    snapshot `internal/core/commands/testdata/openapi.json`. The snapshot pins
    `info.version` to `snapshot`, so a release does not change it. A contract
    change is a change with an updated snapshot. Rewrite it with
    `go test ./internal/core/commands -run TestOpenAPISnapshot -update-openapi`
    and commit it with the code.
  - `TestTypedResponsesMatchOpenAPI` sends a request to every operation whose
    result is a component reference or has properties, and validates the
    response against the served spec with
    `github.com/santhosh-tekuri/jsonschema/v6`. A new typed operation needs a
    call in its table, its domain's `typedCallSets` entry or, for modules,
    `typedModuleCallSets`. The check finds a result that differs
    from its declared type: an extra field, a missing required field, a wrong
    type, or `null` where the schema does not allow it. Error responses are
    validated against the `default` error envelope.
  - `TestDaemonOpenAPIContract` runs only from
    `scripts/tariboy-tasks-e2e.sh`. It reads the spec of the isolated daemon,
    compares it with the snapshot apart from `info.version`, and validates the
    daemon's answers to typed `GET` routes.

  The spec stays OpenAPI 3.0.3. Before validation, the tests rewrite
  `nullable: true`, which JSON Schema does not know, into a type and enum that
  allow `null`.

The table in `internal/modules/tasks/tasks/wire.go` declares each task
action's request struct, CLI words, flags and operator route. The
`ttasks` parser, the operator HTTP decoder and the agent socket decoder are
all built from it, so a new flag is one tagged field.

## Version reporting

Every HTTP response from the daemon — the operator API and per-agent capability
socket alike — carries the daemon's build version in the `X-Tariboy-Version`
response header. It is stamped by one wrapper around each server's handler, so
successes, error envelopes and 404s all carry it; clients never need a dedicated
version route.

The daemon never refuses a request over a version difference: an older client
must keep working against a newer daemon. The header is diagnostic only — the
reaction to a mismatch belongs to the client, see
[Binaries & commands](/docs/binaries).

## Agent bin shims

Provisioning writes only the compatibility shims enabled by the image into
`<data dir>/agents/<name>/bin`: `i-am-done` and the legacy `tasks` shim. The
real `tariboy-tasks` executable is installed globally as `ttasks`. The daemon
prepends its shared runtime `bin` directory
to the resolved account `PATH`. The Tasks module registers `ttasks` as
an agent program. Its runtime link targets
`<base-dir>/plugins/tasks/<version>/tariboy-tasks`, so fresh Desktop agents
can use it before optional CLI installation. It survives restart handoff
and disappears on disable, removal or a start with modules off.
An explicit agent `PATH` override must retain a Tasks command location. When
`TARIBOY_TOOLS_SOCKET` is non-empty, it uses that identity-bound socket and
fails closed; when absent, it uses the host Unix daemon socket as the customer
actor. Each compatibility shim `exec`s its owning skill script by an **absolute
path** inside the active image's `image/skills` directory. Every other capability is invoked
through its packaged skill-local `scripts/*.sh` launcher.

The launch gate validates that each required launcher exists inside the
candidate image, is regular, and is executable before replacing the current
bridge or shims. Failure leaves the previous image and its shims active.

Lifecycle is normally driven through the `tariboy daemon` subcommands rather
than launching the binary directly. See
[The operator CLI](/docs/binaries/operator-cli).

## Read on

<CardGroup>
  <Card title="Agents & the iteration loop" href="/docs/architecture/iteration-loop" icon="repeat">
    What an iteration is, how the loop wakes, and the whoami / loop / mail
    core.
  </Card>
  <Card title="The mailbox" href="/docs/architecture/messaging" icon="mail">
    Letters between principals, requests and notices, and redelivery.
  </Card>
  <Card title="The shim" href="/docs/architecture/shim" icon="shield">
    One harness iteration under a watchdog.
  </Card>
  <Card title="State model" href="/docs/architecture/state-model" icon="database">
    Why the DB is the single source of truth.
  </Card>
  <Card title="Core and modules" href="/docs/architecture/modules" icon="boxes">
    Protocol 2 modules, the gateway, the module API, hooks, events, and
    core-only mode.
  </Card>
  <Card title="Native Tasks" href="/docs/tasks" icon="list-tree">
    Queue keys, recursive access, comments, answer tracking, and delegation.
  </Card>
  <Card title="Task workflows" href="/docs/task-workflows" icon="git-branch">
    Queues bound to workflow images, agent pools, dispatch, artifacts,
    outcomes, check and watch scripts, queue secrets, and queue triggers.
  </Card>
  <Card title="AI proxy & audit log" href="/docs/architecture/ai-proxy" icon="activity">
    Routing, budgets, usage, and the per-iteration transcript.
  </Card>
  <Card title="Desktop web UI" href="/docs/architecture/web-ui" icon="monitor">
    Where the Tauri UI lives and how it talks to host-local daemons.
  </Card>
</CardGroup>
