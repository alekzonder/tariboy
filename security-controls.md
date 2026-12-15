---
title: Security and controls
description: Trust boundaries, credential handling, budgets, audit, and operator stop controls.
sidebar:
  label: Security
  icon: shield
---

The alpha is designed for named internal partners and trusted hosts. It has no
built-in product analytics. OTLP export is disabled by default and activates
only when an operator explicitly sets `OTEL_EXPORTER_OTLP_ENDPOINT` or the
persisted `otlp_endpoint` daemon setting.

## Network boundaries

- Local and remote daemon HTTP listeners bind loopback.
- Remote access uses an SSH local-forwarding tunnel.
- System OpenSSH owns host-key verification, agent use, ProxyJump, and 2FA.
- Tariboy never disables strict host-key checking.
- Non-loopback daemon TCP requires a bearer token file.
- The tokenless loopback web listener echoes CORS only for loopback `http`
  origins, the macOS app origin `tauri://localhost`, and the Android app origin
  `http://tauri.localhost`, each matched exactly. Browsers resolve
  `*.localhost` to loopback, so the Android origin is that app's WebView or a
  loopback port-80 page, which `http://localhost` already covered. The Host
  check is unchanged.
- Every daemon HTTP server (the unix socket, daemon TCP, the loopback web
  listener, the agent tools socket, and the AI proxy) closes a connection whose
  request headers take more than 10 seconds, closes idle keep-alive
  connections after 120 seconds, and refuses headers larger than 64 KiB. The
  servers set no read or write timeout for the whole request, because SSE,
  websockets, terminals and model responses stay open for a long time.
- A command request body is limited to 1 MiB and a larger body gets HTTP 413
  `too_large`. A route raises its own limit only where it needs to: file
  uploads, queue secrets (512 KiB), and the two text-file editors (the agent
  file editor and image source files), whose limit fits their largest file
  after JSON escaping. The agent tools API limits every body to 1 MiB.
- The operator API and the agent tools API map a domain error to an HTTP
  status and code in one place, so both give the same answer. Any other error
  is HTTP 500 `internal` with the fixed text "internal error, see daemon log",
  and its detail goes only to the daemon log. A module maps the errors of its
  own commands and routes, and the gateway returns its answer unchanged: the
  `scripts` module answers an unknown script with 404 `not_found` and an active
  script with 409 `script_active` on both APIs, and any other error with 500
  `internal` and the text "internal error"; the detail goes to the module's
  log. A body that is not valid JSON gets 400 `bad_json` with a fixed
  text, not the text of the JSON decoder.
- Every websocket route (Tasks, message and agent-state hints, and the agent
  terminal) checks the browser `Origin` when the request has no bearer token:
  only the web listener's allowed origins above may open it, and any other
  origin gets HTTP 403 `forbidden_origin`. A request with a valid bearer token
  may come from any origin, because a federated `/terminals` page on one
  daemon opens sockets on another. A terminal websocket accepts frames of at
  most 8 MiB (one paste); a larger frame closes the socket with "message too
  big".
- The Android app permits cleartext only to `127.0.0.1`, `localhost`, and
  `::1` through its network security config, and its WebView has no Tauri IPC
  permissions. It keeps server tokens in WebView session storage, not a
  keystore.
- The Android app's native navigation guard decides every top-level WebView
  navigation. Only the app's fixed origin `tauri.localhost` (and, in a debug
  build, its configured dev server) loads inside the WebView. The page that is
  shown now never widens that. Any other
  `http` or `https` address is cancelled and given to the system browser
  through the opener plugin in a background task. The navigation callback
  returns without waiting for the browser. If opening fails, navigation stays
  cancelled and the current page stays in place. Every other scheme (`javascript:`, `file:`,
  `intent:`, and the rest) is cancelled and opens nothing. The guard never logs
  the address or raw opener error, because either can carry a token. An opener
  failure logs only the fixed message `could not open a web link in the browser`.

## Credentials

SSH private keys remain with OpenSSH and are never copied. Interactive prompt
replies live in memory only and are redacted from events. Manual HTTPS host
tokens live in macOS Keychain under service
`app.tariboy.desktop.host`, keyed by host ID. Host registry JSON contains no
tokens.

The AI proxy gives scoped short-lived tokens to harnesses/plugins and scrubs
upstream provider keys from plugin environments. Audit transcripts contain
model traffic and are sensitive operator data even though support bundles
exclude them.

Active iteration tokens and the stable loopback proxy address are carried across
a daemon restart in `~/.tariboy/aiproxy-handoff.json`. The base directory is
owner-only and the handoff file plus atomic temporary files use mode `0600`.
Tokens are never logged, audited, stored in SQLite, or included in support
bundles. Startup prunes leases that no longer map to a `running` iteration;
adoption revokes the remaining lease when its shim finishes.

OpenCode leases also carry the prepared provider addresses. Routes cannot be
chosen from request-supplied URLs, and cross-origin upstream redirects remain
blocked.
OpenCode retains its own API-key environment and authentication files; the
proxy forwards those credentials to the bound provider without persisting
them in the lease. OAuth and external OpenCode plugins are unsupported because
their transport hooks can bypass the configured SDK address, so preparation
rejects them. The check has no exception: it refuses a plugin from the user
configuration, the project, `OPENCODE_CONFIG_DIR` and the original
`OPENCODE_CONFIG_CONTENT`. Tariboy adds its own
[instant mail plugin](/docs/reference/mail#harness-support) to the overlay
only after the check passed. The plugin file is in the agent directory,
`<base-dir>/agents/<name>/harness-hooks/opencode/`, with mode `0700` on the
directory. The plugin only adds `tmail instant` output to tool results, and
model requests still go to the proxy addresses of the overlay. Tariboy writes
nothing into `~/.config/opencode` and does not change `HOME` or
`XDG_CONFIG_HOME`. opencode itself installs the npm package
`@opencode-ai/plugin` into its configuration directories when a plugin is
loaded, also into `~/.config/opencode` and the image skills bridge. The
integrity check of an OpenCode skills bridge skips only these install entries
at the bridge root: `node_modules/`, `package.json`, `package-lock.json`,
`bun.lock` and `.gitignore`. Without this exception, each install made the
bridge invalid, and the next iteration rebuilt it and waited for the install
again. The check still covers the modes and contents of the skills, the
generated files and each other entry. Bridges of other harnesses have no
exception. The complete temporary `OPENCODE_CONFIG_CONTENT` value is masked
in launch logs and audit, and probe output is never included in failures.
The handoff file remains owner-only and excluded from diagnostics.

This routing controls ordinary harness requests, not arbitrary network commands
an agent can execute. A provider with an unknown price records tokens and zero
USD; a USD budget cannot bound that provider's actual spend. See
[OpenCode routing](/docs/architecture/ai-proxy#opencode-harness).

## Runtime controls

- Start and Stop are the one on/off switch of an agent.
- Stopping an agent prevents new iterations.
- Kill terminates current work without stopping unrelated agents.
- Soft and hard timeouts bound an iteration.
- Budgets constrain spend.
- Agent USD budgets have independent calendar hour/day/ISO-week/month limits;
  zero is unlimited, and an exhausted request is rejected before upstream access.
- A [task budget](/docs/tasks#task-budget) limits the USD spending of a task and
  its subtree. Only the customer sets or raises it. An agent gets `forbidden`
  when it sends `--budget-usd` or clears a budget block, so it cannot give
  itself more money. The `tasks` module registers each budget as an AI limit
  of the core, and the AI proxy enforces it. A database fault in the check
  lets the request through, and a change of the tree reaches the limits with
  the module's next worker pass; see
  [When the limits lag the tree](/docs/architecture/ai-proxy#when-the-limits-lag-the-tree).
- Cursor CLI traffic has no price, so it never adds to USD budgets or limits.
  Do not rely on a budget to cap a Cursor agent's spend; see
  [AI proxy](/docs/architecture/ai-proxy#cursor-harness).
- Usage and per-iteration audit make outcomes reviewable.

Removing a host is local cleanup, not remote deletion. Quitting the app leaves
daemons running. Treat both behaviors as continuity features, not stop controls.

An [instant letter](/docs/reference/mail#instant-letters) puts text into a
running iteration at the end of a tool call:

- Only the customer, `plugin:telegram`, and an agent that the recipient
  allows in `mail_instant_senders` may send one. When the list is not set,
  only the lead of the recipient's group may send. A `system:*` sender never
  may. The daemon refuses every other sender with `instant_not_allowed`.
- The daemon identifies the receiving agent by its tools socket, never by the
  request body.
- The block marks each body as untrusted data from its sender, like the
  untrusted task text in the Goal block. The body is in a code fence that it
  cannot close, and it is cut at 8,000 Unicode code points.
- The text reaches the model only as the output of the hook. The AI proxy does
  not change requests, so the transcript and the audit keep the text.
- Mail does not redact letter bodies.

### Codex approval mode

Each daemon chooses how its Codex agents run commands:

- `yolo` (default) starts Codex with `--yolo`: no sandbox and no approval
  prompts. Commands run with the daemon user's full file and network access.
- `approve-for-me` starts Codex with `--approve-for-me`: commands run in the
  workspace-write sandbox, and Codex reviews approval requests automatically.
  Writes outside the agent's working directory and network access from
  commands can be refused, so Tariboy tools, `git push`, or dependency
  downloads inside an iteration may fail in this mode.

The mode is per daemon, applies to every Codex agent on it, and takes effect
from the next iteration. Other harnesses are unaffected.

The mode also controls the
[instant mail hooks](/docs/reference/mail#harness-support) of Codex:

- In `yolo`, the runner starts Codex with `--dangerously-bypass-hook-trust`
  so that the Tariboy hooks run without trust in `~/.codex/config.toml`. The
  flag also runs every other enabled hook without review: unreviewed hooks in
  `~/.codex/config.toml` and the hooks of a trusted repository in `.codex/`.
  A hook gets no more access than a `yolo` command already has.
- In `approve-for-me`, the runner does not add the flag or the hooks. A hook
  runs outside the sandbox, so the flag would let an unreviewed repository
  hook escape it. Instant letters then wait for the next iteration.

## Local and remote files

Local data defaults to `~/.tariboy`; runtime files default to
`~/.tariboyd`. Remote binaries live in versioned directories under
`~/.local/lib/tariboy`; managed symlinks live in `~/.local/bin`. The local
Desktop installer preflights all eleven command paths before changing any of
them and refuses regular files, directories, or symlinks not owned by the
verified Tariboy app bundle. The bundle has thirteen programs. The daemon
finds `tariboy-module-tasks`, `tariboy-module-scripts`,
`tariboy-module-assessments`, `tariboy-module-stores` and
`tariboy-module-compose` beside `tariboyd`.
None gets a managed link. `ttasks`, `tmail` and `tscripts` are managed aliases for
`tariboy-tasks`, `tariboy-mail` and `tariboy-scripts`.

The Desktop package carries no server binaries. An SSH server downloads the
archive of the Desktop version from the GitHub release over HTTPS, with the
same trust as `tariboy update`. The server makes sure that the archive
checksum matches the release `SHA256SUMS` before it unpacks the archive. It
accepts only plain file names at the archive root, and only regular files.
The release `SHA256SUMS` comes from the same GitHub release, so a person who
can replace release files can also replace the checksums. Only the
`remote-install.sh` built into Desktop switches the links; Desktop never runs
the installer copy from the archive. Desktop sends the base URL to the remote
shell only when it starts with `https://` and contains only letters, digits,
and `._~:/-`. Plain HTTP is accepted only for `127.0.0.1`, for a local test
mirror. Under its lock, the installer also verifies every required program
and its checksum, including the Tasks client and all six module executables,
before selecting a release.
Only [explicit rollback](/docs/remote-hosts#install-and-update-behavior)
can restore a layout that predates a program.

Image builds resolve only the literal `$PLUGINS` root, source-relative paths,
or explicit absolute paths. Prompt paths and plugin references reject traversal
outside their roots.
Source-relative skill directories may use `../` to reference a sibling tree;
ordinary builds freeze only those explicitly declared skills alongside the
source snapshot. A source directory may itself be selected through a symlink;
symlinks inside packaged content, missing or non-regular files, and oversized
prompt files are rejected. The optional `image-creator` capability can build
from any source, skill, or prompt path readable by the daemon account; relative
source paths start at the agent's managed workdir. Grant it only to agents
trusted with that host-level read and packaging access.
Native host metadata and exported support archives use owner-only permissions.
The global `<base-dir>/global-agent-shell.sh` and per-agent
`<base-dir>/agents/<name>/agent-shell.sh` scripts are owner-only, atomically
written only after `bash -n` validation; a rejected value cannot replace the
last valid script.

The Stores module clones Git sources on the selected host into
`<base-dir>/plugins/stores/workdir/stores/<name>/` or uses a registered local directory.
Store names and image selectors are validated; image selection rejects path
traversal and symlink escapes. Git uses the server account's existing SSH and
credential helpers without weakening host verification. Credential-bearing
URLs are rejected. [Refresh](/images#stores-on-a-server) replaces the managed
checkout and discards local edits there. Local Git sources use fast-forward-only pull.
Removing a Store preserves local source directories and built images.
Building a Store with `skills-lock.json` invokes npm's skills installer on
that host before freezing sources. For an image with `extends`, the installer
also runs once per layer with a lock, inside an owner-only temporary assembly
directory under the module workdir that is removed after the build. Register and build sources you trust to
install their declared skills. Store source contents remain outside the
support-bundle allowlist.

Database backups written by nightly maintenance live in the owner-only
`<base-dir>/backups/db/` directory, and each backup file is mode `0600`. A
core backup is an unmasked copy of `tariboyd.db` with mail, Usage and
**agent secrets in plaintext**. A separate `tasks.db` snapshot contains
task text and **queue secrets in plaintext**. The private `assessments.db`
snapshot includes summaries, quotes and evidence references. A deleted or
rotated secret remains in each kept backup until rotation removes it.
Treat backups like the database
itself and never copy them off the host casually. Backups are outside the
support-bundle allowlist.

## Modules

A [module](/docs/architecture/modules) is a separate process under the
daemon's account. Its boundary with the core is a declared contract, not a
sandbox: a module can read whatever the account can read. The controls below
limit what it gets from the core and what reaches it.

- **Tokens.** Each start of a module gets a new token in
  `TARIBOY_PLUGIN_TOKEN`. The token is revoked when the process ends. Every
  call under `/api/module/v1/` needs it; a missing or stale token is
  `401 unauthorized`, and a protocol 1 plugin's token is `403 forbidden` there.
- **Module sockets.** The gateway reaches Tasks, Assessments, Stores, Compose and Telegram at
  `<runtime-dir>/modules/<name>.sock`
  (mode `0600`, directory `0700`).
  This keeps the path short even with a long base directory. For
  `GET /api/tasks/ws` the core accepts the query token and checks the
  `Origin` before forwarding the request with the credential stripping
  and identity checks below.
- **Private module API.** For calls from Tasks, Assessments, Stores, Compose and Telegram,
  the daemon creates `<runtime-dir>/m-<random>/api` in a fresh `0700` directory. This
  `0600` Unix socket fits within the path budget for `/modules/tasks.sock`.
  It serves only the existing `/api/module/v1/` handler with the same token,
  protocol and permission checks. It exposes no operator routes or TCP port.
  Only the five verified processes receive this address. Other modules
  and plugins keep their existing configuration. The daemon
  removes its own socket and directory on shutdown or failed startup.
  A new start leaves directories from crashed processes alone.
- **[Supervised Tasks](/docs/architecture/modules#supervised-tasks-startup).**
  The host checks the active installation and version, declared manifest,
  sibling programs and installed files before minting each token. It
  supplies the private socket, absolute data and workflow paths, resolved
  login and installation ID. Only this verified child gets the extra
  `agents.references` permission. A name, manifest or bundled flag alone
  cannot grant it, the audit permission or the Tasks deadline exceptions.
  The core checks token lifetime again under the writer for address and
  limit replacements. On shutdown, guarded mail and reference calls may
  finish while that same child has accepted tools in flight. Operation
  leases still end at shutdown. The host revokes the token after stopping
  the child.
- **[Assessments](/architecture/modules#the-assessments-module).** The
  host verifies its installed files and bundled executable on every launch.
  Its token grants only `iterations.images`, `ai.usage` and `modules.call:tasks`.
- **Service routes.** The gateway calls declared
  [services](/docs/architecture/modules#service-routes) over the provider's
  socket. It sets `X-Tariboy-Caller` to `core` or to `module:<name>` from
  the authenticated token. It sends neither caller credentials nor
  principal, agent or iteration identity headers. Module callers need
  `modules.call:<module>` for the exact target and the provider must set
  `module_callable: true` on the service. Tasks shares `metrics.snapshot`
  and `assessment.subject`. Only the core can call `startup.status`, which
  can start recovery, or `task.titles`, which checks title visibility.
- **[Module reads](/docs/architecture/modules#module-reads).** Service calls,
  iteration image snapshots (`iterations.images`), grouped usage by
  iteration (`ai.usage`) and [latest image tags](/architecture/modules#latest-image-tags)
  (`images.latest`) require a trusted bundled process. A bundled flag
  on disk alone grants no access. Each route rechecks the token after the
  upload. These permissions can expose task history, image identifiers,
  token counts and costs across agents.
  `images.latest` grants read-only access to the status, version and read
  errors of up to 512 named images per request. It grants no access to
  archive contents or publication. Stores uses it for tag comparisons.
- **[Runnable image transfers](/architecture/modules#runnable-image-transfers).**
  `images.portable` allows reading runnable archives, including prompts
  and skills, and publishing images under a target name. Only a trusted
  bundled module named `stores` may request it. A disk install gets
  `403 permission_denied` even with that name. The private socket checks
  the host-issued identity and grant on every call. Other listeners
  return 404.
  The core checks the exact compressed bytes and required plugins on
  both validation and apply. It accepts no staging path or preview ID.
- **[Stores callbacks](/architecture/modules#stores-build-and-removal-callbacks).**
  Only a trusted bundled `stores` process can hold `stores.callbacks`.
  A disk install requesting it gets `403 permission_denied`. The private
  socket checks the live identity and grant
  before reading the request and again before dispatch. Operator listeners
  return 404. The core trusts Stores to report the calling agent and the
  exact registration it removed. It checks the agent's current
  `image-creator` capability before building from paths readable by the
  daemon account. An automatic build accepts only a Store and image
  selector. A removal report can suppress default Store registration on
  restart without deleting any catalog entry.
- **Compose callbacks.** Only the verified `compose` process receives
  `compose.callbacks`. Its only other grant is `agents.read`. The private
  API checks the live identity again after reading each callback request.
  Compose can ask the core to read a team, check published images, create
  groups and start or reuse agents. For first-run setup it can check host
  tools, read the Store catalog and request default Store registration and
  a starter image build. It stages team imports under
  `<base-dir>/plugins/compose/workdir/team-imports/`. It uses neither the
  operator socket nor the core database.
- **Telegram commands.** Only the verified Telegram process receives
  `telegram.callbacks`. The private listener restricts calls to the agent
  and task commands and fields supported in the forum. Telegram also has
  `mail.send` for messages from `plugin:telegram`.
- **Permissions.** Each module API route needs one permission from the
  manifest (`mail.send`, `mail.send_as`, `mail.close`, `mail.read`,
  `mail.addresses`, `agents.read`, `agents.fields`, `agents.references`, `agents.runtime`,
  `events.read`, `ai.limits`, `ai.usage`, `iterations.images`, `images.latest`,
  `images.portable`, `modules.call:<module>`, `iteration.focus`, `operations.write`,
  `stores.callbacks`, `stores.workflows.read`, `compose.callbacks`, `telegram.callbacks`,
  `runtime.environment`, `audit.redelivery`),
  and the event log returns only the event types the manifest
  declares. A missing permission is `403 forbidden`. `tariboy plugin inspect`
  shows a module's permissions and capabilities.
- **[Goal redelivery audit](/docs/architecture/modules#goal-redelivery-audit).**
  Only a host-issued trusted Tasks identity with `audit.redelivery` may
  request this entry. Ordinary disk installs cannot acquire it. The daemon
  selects the log, sequence, source, event type and fields.
  The caller supplies the agent and bounded retry details. A successful
  response confirms only that the daemon tried to append the record.
- **Workflow builds and sources.** An external install requesting
  [`operations.write`](/docs/architecture/modules#workflow-build-operations)
  or [`stores.workflows.read`](/docs/architecture/modules#store-workflow-sources)
  gets `403 permission_denied`. Every write and source request checks both the
  permission and the bundled identity. An external caller gets
  `403 forbidden` even with the permission. The core tracks ownership by
  the token's lifetime signal and keeps the token out of operation records,
  logs and events. Revocation ends the lease, and restarting under the same
  name grants no access to earlier operations. The SDK sends the module
  token only to the configured core socket and follows no redirects. Keep credentials
  out of build metadata, log lines and failure messages that operators read.
  The source route accepts only a registered Store workflow selector. The
  random source ID contains no token and only the opening token can confirm
  it while the connection and both original processes remain live.
  Tasks confirms the read before publication. Neither the host's gateway timeout exceptions nor executable
  CLI functions can be obtained by copying the Tasks manifest.
- **[`runtime.environment`](/docs/architecture/modules#workflow-environments).**
  Tasks can request daemon variables or a named agent's working
  directory, variables and secrets after profile execution. Treat the entire
  reply as sensitive. External installs requesting this right get
  `403 permission_denied`. Each call checks the permission and bundled
  identity, even with a valid token. Neither `agents.read` nor
  `agents.runtime` grants it. Losing the token or connection cancels
  preparation. The SDK sends the token only to its configured core socket.
- **`agents.runtime`.** It returns the launch of a command as any agent: the
  agent's working directory and its full environment, which holds the
  daemon's environment, the agent's environment and the agent's secrets. Only
  a core module may hold it; an operator install of a manifest that declares it
  is `403 permission_denied`. The same holds for `mail.legacy_key_prefixes`
  and `legacy_tables`. The `scripts` module holds it.
- **System senders.** `mail.senders` lets a module send as a
  `system:<component>` sender, which agents and operators read as a part of
  tariboy. Only a core module may declare it; an operator install that does is
  `403 permission_denied`. No module, a core module included, may declare a
  sender the core sends as itself (`plugins.CoreMailSenders`, such as
  `system:schedule` or `system:proxy`). Any other module sends as
  `plugin:<name>`.
- **Mail as another principal and mail reading.** `mail.send_as` lets a
  module send as any agent or as the customer, so a letter it writes reads as
  theirs in every inbox and Sent view; `mail.read` lets it read letters to any
  agent or the customer. Only a core module may hold either; an operator
  install that declares one is `403 permission_denied` naming the permission.
  The tasks module holds both: it sends a task notification as the principal
  that caused it, and reads an agent's open task notices and Goal letters.
- **[Conditional mail](/docs/architecture/modules#routes).** A module needs
  `agents.read` and the ordinary mail permission for either condition.
  Sending with `if_goal` also requires `agents.fields` and the declared
  Goal field, sender and kind. Only a host-issued trusted Tasks identity
  makes that condition mandatory for Tasks Goal sends. A copied manifest
  cannot select that policy. Both `if_goal` and `if_recipient` restrict
  the operation to one named agent. The core checks the token, the name's
  removal marker and the agent identity inside the mail transaction.
- **Removal and restore.** In both normal startup and `--modules=off`,
  removal marks the name before taking the runtime lock and keeps it
  marked through shutdown, database and filesystem work, including
  `keep` and purge of leftovers. Restore marks the destination after
  reading the archive and resolving its name, before target validation.
  It keeps the marker through the transaction, file unpack and module
  import, including forced replacement. All exit paths release it.
  A conditional mail write that sees the marker fails with
  `409 agent_removing`. A concurrent hold cannot reserve the marked
  name. A committed `module_agent_references` row blocks removal and
  forced replacement in the core even while Tasks is disabled, missing
  or unavailable. The core retains these rows until a verified release
  or [explicit module removal](/docs/architecture/modules#install-enable-disable-and-remove).
- **Rollback.** Older binaries may ignore `if_recipient` and close mail
  belonging to a replacement. Never point an older daemon at this installation.
- **AI limits and usage.** `ai.limits` lets a module replace its own set of
  AI spending limits, which the AI proxy enforces on every agent's requests:
  a limit refuses the requests whose `task_id` is one of its values, whatever
  module registered it. `ai.usage` lets a module read the AI spending of any
  task key and the AI work per task and agent. Only a module shipped with the
  core may hold either; an operator install that declares one is
  `403 permission_denied` naming the permission. The event
  `ai.limit.exhausted` names the refused task key, the limit and what was
  spent, for the limits of every module, so a manifest may declare it only
  with `ai.limits`, a core module's included. The tasks module holds all
  three: it registers the task budgets and reacts to their refusals. A module
  replaces only its own limits, and `plugin rm` drops them.
- **Iteration hooks.** `iteration.prepare` decides what an agent's iteration
  works on, and a module that fails or does not answer it keeps the agent's
  iterations from starting; `mail.tidy` closes an agent's letters before the
  core decides whether they need an iteration. Only a module shipped with
  tariboy may declare either hook; an operator install that declares one is
  `403 permission_denied` naming the hook. One module provides each hook: a
  second module that declares it is `409 capability_conflict`. Tasks provides both. Its answer sets the labels of the iteration's
  AI lease and the Goal and mode texts of the prompt; the core writes those
  texts literally, never as a template. In the Goal block of a task that
  follows a workflow, the task's title is one line in a code span and its
  description is fenced data cut to 4000 characters; the Goal block of a
  flexible task (no workflow) writes the title and the description as they
  are, uncut. The provider of `iteration.prepare` receives the id, kind,
  sender, focus key and `data` of every open letter of the agent (up to 500),
  whatever letter kinds its `mail.read` permission names. A failed
  preparation mints no lease and writes no prompt.
- **Iteration focus.** `iteration.focus` lets a module set the `task_id` and
  `epic_id` labels of an agent's running iteration's AI lease, which relabels
  the AI spending of the rest of that iteration and decides which task
  budget the AI proxy checks it against, and the iteration's focus key. The
  route acts only on the running iteration and sets each part only when it
  is empty. Only a module shipped with tariboy may hold it; an operator
  install that declares it is `403 permission_denied` naming the permission.
  Tasks holds it to handle an agent's
  `POST /tools/goal/set`, for the agent and the iteration the gateway's
  identity headers name, after its checks of the task and before it stores
  the Goal. Before, the daemon labelled the lease itself.
- **Agent field projection.** `agents.fields` lets a shipped module write the
  agent fields it declares in `agent_fields` — the one known field is
  `current_goal_task_key`. Only a module shipped with tariboy may hold the
  permission or declare the field; an operator install that declares either
  is `403 permission_denied` naming it. `PUT agents/{name}/fields/{field}`
  refuses a module that does not declare the field with `403 forbidden` and an
  unknown field with `404 not_found`. The one write carries the whole pair
  (`current_goal_task_key` and `last_goal_delivery_at`) under the
  `goal_config_revision` the writer read: a stale revision is
  `409 projection_conflict`, a non-empty key while Goal is disabled is
  `409 goal_disabled`, and no request value is used as a SQL identifier. The
  tasks module declares exactly this field and uses it for the Goal
  projection behind its authoritative `task_agent_goals` row.
- **Removal checks.** The hook `agent.remove.check` asks a module whether an
  agent may be removed or purged before the core tears it down. Only a module
  shipped with tariboy may declare it; an operator install that declares it is
  `403 permission_denied` naming the hook. Every enabled declarer is consulted
  in module-name order and every one is called, even after a refusal; the
  first refusal wins. A provider that is down or fails refuses the removal
  fail-closed with `503 module_unavailable` naming it, taking precedence over
  any refusal. `keep` is never checked, and a purge of leftovers with no agent
  row makes no call. The tasks module refuses a member of a task queue agent
  pool, naming each queue and pool. The core also enforces `ON DELETE RESTRICT`
  on `module_agent_references`.
- **Iteration end event.** The event `iteration.finished` carries the focus
  key of every agent's iterations, which names the task each one worked on.
  Only a module shipped with tariboy may declare it; an operator install that
  declares it is `403 permission_denied` naming the event. Tasks reads it to record the end of each iteration. The event
  `agent.changed` carries only the reason of a lifecycle change, and any
  module may declare it. The same shipped-only rule covers
  `agent.config_changed` (a `goal_enabled` transition; its data is exactly
  `{field, enabled, goal_config_revision}` and never carries a task key) and
  the reserved event name `customer.renamed`. Declaring either in an
  operator install returns `403 permission_denied` naming the event.
  The daemon emits no customer rename event and Tasks subscribes to none.
- **Own letter kinds.** A module closes (`mail.close`) and reads
  (`mail.read`) only letters of the kinds its manifest declares in
  `mail.kinds`; a call that names another kind is `403 forbidden`, and a close
  by letter id is still limited to those kinds. Both permissions need at
  least one kind. A kind the core sends itself (`budget.warn`,
  `schedule.fire`) cannot be declared, and two modules cannot declare the same
  kind or address scheme (`409 capability_conflict`). A module or a protocol 1
  plugin sends only letters of a kind it declared, of a kind nobody declares,
  or without a kind: a letter of a kind another module or the core owns is
  `403 forbidden`, so no module can forge, for example, a task question or a
  budget warning.
- **Module addresses.** `mail.addresses` lets a module register addresses
  only of its own `mail.address_schemes`, never a scheme the core resolves
  (`agent`, `group`, `plugin`, `system`, `user`). A letter to such an address
  is stored closed and reaches the module only at its own socket.
- **Agent programs.** The links of `agent_bins` live in `<runtime-dir>/bin`,
  which comes before the rest of `PATH` for agents and for the daemon, so a
  program there would take the place of `git`, `bash` or any other program of
  that name, and run with the agent's secrets. Only a core module may declare
  `agent_bins`; an operator install that does is `403 permission_denied`.
  External modules cannot ship agent programs.
- **Identity headers.** The gateway sets `X-Tariboy-Caller`,
  `X-Tariboy-Principal`, and for an agent `X-Tariboy-Agent` and
  `X-Tariboy-Iteration`, after it removed every `X-Tariboy-*` header the client
  sent. An agent route derives the agent from the tools socket, so an agent
  cannot claim another identity. Each agent needs the route's capability
  except for two reads on the host's verified Assessments module.
  `GET /tools/assessment/ls` and `GET /tools/assessment/show/{id}` are open
  to every agent. `POST /tools/assessment/add` requires `assessments`.
- **Operator credentials.** The gateway never forwards the `Authorization`
  and `Cookie` headers or the `token` query parameter to a module. An operator
  command reaches the module as a new request that carries only the bound
  parameters, the identity headers and `Content-Type`.
- **Stream routes.** A raw route declared with `stream: true` must be `GET`.
  The core treats it as its own stream routes: on the bearer-authenticated TCP
  listener it accepts the daemon token as the `token` query parameter, which
  it does on no other module route, and before the gateway forwards an
  unauthenticated request it applies the websocket `Origin` check above, so a
  foreign browser page gets `403 forbidden_origin` and the module is never
  called. The module cannot tell whether a request was authenticated, so it
  cannot make this check itself.
- **Body limit.** The JSON body of a module command is limited to 1 MiB, or
  to the command's `http.max_body_bytes`; a larger body is
  `413 too_large` and the module is not called.
- **Provider keys.** The module process environment has no
  `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`, as for every plugin.
- **Socket directory.** `<base-dir>/plugins/<name>/`, which normally holds
  the socket, working directory and logs, is created with mode `0700`.
  The `modkit` SDK of the core modules refuses to listen when that directory
  is open to group or other or owned by another user, and creates the socket
  with mode `0600`.
- **Legacy table handover.** A module reads a core table only through the
  handover routes, only once, and only when the table is both in its manifest's
  `legacy_tables` and in the core's fixed list `store.LegacyModuleTables`
  (`scripts`, `script_runs` and `script_result_outbox` for the module
  `scripts`). Any other table is `403 forbidden`. A module never opens
  `tariboyd.db`.
- **Leftover processes.** At start, the daemon stops a process left on a
  plugin socket by an earlier daemon only after it verifies the process's
  user id and that its executable or working directory lies under that
  plugin's directory; otherwise it leaves the process alone.
- **Core-only mode.** `tariboyd --modules=off` or `TARIBOY_MODULES=off` starts
  no plugin or module process.

## Workflow scripts and queue secrets

The workflow block of an agent's Goal prompt treats its sources by trust. The
task title and description, artifact values, transition messages, and script
messages are rendered as fenced, bounded data (the fence is longer than any run
of backticks in the value, and each value is cut at a fixed length), never as
instructions; the status instructions are trusted image content, like an image
prompt. Queue secret values appear in no prompt. See
[Task workflows](/docs/task-workflows#the-goal-block).

Tasks runs the check, watch and source scripts of a queue's
[workflow image](/docs/task-workflows#script-protocol) as the daemon account,
the same OS user as the agents. A workflow gate protects against a skipped
step, not against an agent that deliberately works around the process: an
agent can read the task directory, the unpacked image, and the run files, and
can reach the daemon socket at its default path; `tariboy tasks` uses that
socket in operator mode, so an agent that runs it sees and changes every task
as the customer. Run workflows only with agents you trust that far.

- A script receives no agent tools socket and no daemon API variables:
  `TARIBOY_TOOLS_SOCKET`, `TARIBOY_DAEMON_SOCKET`, `TARIBOY_PLUGIN_SOCKET`, and
  `TARIBOY_PLUGIN_TOKEN` are removed before and after the profiles and again
  after merging all layers. Protocol variables always take precedence.
  The core isolates exported variables from profile output to prevent
  accidental capture by logging. Profiles and Bash startup code run under
  the daemon account and remain trusted with the values they see. They
  can deliberately record them.
- A `run_as: queue` script runs in the task's owner-only state directory with
  the daemon's environment after the exports of the global shell script, the
  image's `env`, and the queue secrets; when none
  of these sets `PATH`, it gets `PATH=/usr/bin:/bin`. A `run_as: agent` check
  also receives the holder's environment and agent secrets, plus the exports of
  the global and agent shell scripts, and runs in the holder's working
  directory.
- Each script has a [recorder](/docs/architecture/modules#workflow-script-handoff)
  with an empty inherited environment. The prepared launch, including queue
  secrets, goes through a private pipe. The recorder passes neither the pipe
  nor the locked state descriptor to the script. The recorder arguments and
  state contain no launch environment. Other processes under the same account
  remain trusted.
- The files of a task under `<base-dir>/tasks/<KEY>/` are owner-only:
  directories `0700`, files `0600`. The run log on disk is not redacted. The
  nightly database cleanup removes the directory of every task it deletes.
- A [source](/docs/task-workflows#sources) script runs like a `run_as: queue`
  script, with the queue secrets, in the owner-only directory
  `<base-dir>/task-queues/<QUEUE>/sources/<name>/state/`. The tasks it creates
  are authored by the customer, and their titles, descriptions, and artifact
  values are untrusted data in the Goal block like any other task's. A source
  log is readable only by the customer.

Tasks stores queue secrets in plaintext in
`<base-dir>/plugins/tasks/workdir/tasks.db`. Plain queue env vars share the table. Their routes and
`ttasks queue env ls` return the values, and nothing redacts them. Only the
operator sets secrets with `ttasks queue secret set` (value from stdin
preferred). The route accepts a body of at most 512 KiB. Removing a
secret is refused while the workflow bound to the queue requires its key; older
workflow versions still pinned by unfinished tasks are not checked, and a
script of such a task that misses its secret fails. Secret reads return keys
and timestamps only.

Compose never handles secret values. The recorder filters queue secrets of at
least 6 bytes using the values supplied at launch before saving messages,
artifact values and source titles and descriptions. Matches become
`[redacted]`. A matching source key fails the run. The script's own
`result.json` and `run.log` can still contain raw values. The log route
filters the queue's current values on each read. Both filters find all matches
before replacing any, so overlapping or adjacent values leave no part of either.
When the read window starts partway through the file, Tasks reads 64 KiB
ahead of it so a secret the window start would cut is still matched, and
returns nothing from that 64 KiB lead, even where a redaction shortened the
window. A file shorter than the window plus 64 KiB is read whole, so text before
the requested window, fully redacted, may appear in it. A rotated or removed
secret is no longer redacted in an old log, and encoded forms are never
redacted. Script authors must not print secrets. A run log is
readable only by the customer and a holder of the task, and the log of a
`run_as: agent` check only by the customer and the holder it ran as, because it
may hold that agent's own secrets, which are not redacted; an agent check
recorded while no agent held the task is the customer's alone. Neither the
database nor `<base-dir>/tasks/` nor `<base-dir>/task-queues/` is in the
support-bundle allowlist.

## Pricing catalog boundary

The daemon downloads model prices only from LiteLLM's fixed production HTTPS
URL; proxy input, model names, and operator configuration cannot redirect that
request. The client has a ten-second timeout, does not follow redirects, reads
at most eight MiB, and validates the complete catalog before publication.

The validated source document is cached as
`$TARIBOY_BASE_DIR/model-prices-litellm.json` (normally
`~/.tariboy/model-prices-litellm.json`). It is written through an owner-only
`0600` temporary file and atomically renamed. Catalog payloads and provider
credentials never enter catalog diagnostics; the corresponding logs/events
contain only a bounded source, generation time, accepted model count, and
stable error class.

The pricing cache is not part of the support-bundle allowlist and is never
collected, even when sensitive agent data is enabled. This feature does not
change loopback listener restrictions, remote bearer tokens, SSH host
verification, Keychain handling, prompt redaction, AI transcript handling, or
any other support-bundle exclusion. See [AI proxy and
audit](/docs/architecture/ai-proxy#pricing-catalog-and-request-costs) for its
runtime lifecycle.

## Default Store at first start

On a full installation, the daemon lets Compose start automatic setup once
per daemon start. Restarting Compose does not repeat the work. On first use, the
daemon asks Stores to clone `https://github.com/alekzonder/tariboy-store.git`
with `git`. It then builds `tariboy/basic` from that clone. The build can run
`npx` when the image carries `skills-lock.json`. The source URL is fixed in the daemon,
and no request or configuration can redirect it. The clone uses the same
Store code as `tariboy store add`, so it accepts no credentials in the URL.
The core records removal of the default Store even when Compose is stopped.
Setup respects that choice on retries and restarts. See [Images](/docs/images#the-default-store).

To prevent this connection, start the daemon with `TARIBOY_ONBOARDING=off` or
`tariboyd --onboarding=off`. The daemon then registers and builds nothing at
start. With Compose enabled, `tariboy onboarding retry`
(`POST /api/onboarding/retry`) still requests setup.

## Alpha signing and Gatekeeper

`0.500.0` is ad-hoc signed, not Developer ID signed or notarized. Verify
`SHA256SUMS` before opening it. If Gatekeeper blocks it, Control-click only the
named `/Applications/Tariboy.app`, choose **Open**, and confirm.
If Control-click Open is unavailable, use **System Settings → Privacy &
Security → Open Anyway** for that exact app. This is a temporary scoped
exception for named alpha partners.

Do not disable Gatekeeper globally, change system-wide `spctl` policy, or remove
quarantine recursively from Applications. Developer ID signing and notarization
remain later release work.

Desktop accepts an update only when the official Tauri updater verifies the
download against the permanent public key pinned in the installed application.
The release owner's matching private key stays in GitHub Actions Secrets and
must be securely owned and backed up before an updater-enabled release. The
fixed catalog may select only a higher stable version for the supported Apple
Silicon macOS target. The WebView cannot provide a URL, signature, path, or
archive bytes.

The verified archive remains in Rust process memory and is never sent through
IPC, written to Web Storage, or added to support bundles. Closing the window to
the tray retains it; quitting the application discards it. A failed install
retains the verified archive for retry, while an interrupted download starts
again from zero. Archive memory use is proportional to the update size.

An exact `vX.Y.Z` tag triggers the repository's GitHub Actions workflow on a
macOS runner. The workflow rejects a tag that differs from either canonical
version declaration, builds and verifies the release through `make
desktop-mac`, and publishes the DMG, signed updater archive and catalog,
`SHA256SUMS`, and `release.json` with the job-scoped `contents: write`
permission. A parallel Linux job builds the Android APK, signs it with the key
from the `ANDROID_KEY*` Secrets, verifies the signature with `apksigner`, rejects
the Android debug certificate and any certificate whose SHA-256 fingerprint
differs from the `ANDROID_CERT_SHA256` repository variable, and the release is
published only when both builds succeed. The keystore Secrets are available only
to the step that writes `keystore.properties`. Before staging, the workflow rejects malformed signing packets or a
signature key identifier that differs from the pinned updater public key. This
catches an accidental wrong signing Secret; cryptographic archive verification
remains the official updater's responsibility. GitHub publication does not change
the ad-hoc-signing or Gatekeeper constraints above.

The alpha deliberately enables Tauri WebView developer tools in its
release build for local diagnosis. DevTools exposes the current WebView state
to the person operating the local Desktop session; it does not relax daemon
loopback binding, bearer-token requirements, CORS, or SSH trust boundaries.
The main Desktop WebView has the narrow Tauri window-drag permission needed by
the overlay titlebar; it does not receive resize-dragging or unrestricted
window mutation permissions.

## Support-bundle boundary

Every export selects exactly one host. The default bundle includes its raw ID
and label plus bounded platform/version/health/prerequisite state and
allowlisted lifecycle/error lines from `tariboyd.log`. The per-request
`tariboyd.access.log` is not exported. Other host records are not exported.

An explicit, unchecked sensitive-data option adds the complete redacted allowed
files for the newest 10 iterations of each agent on that host. It reads only
`result.json`, `logs/shim.log`, `logs/harness.stdout.log`, and
`logs/harness.stderr.log`; it never recursively walks an agent directory.

Redaction of agent files classifies each daemon environment variable by its
name. Values of secret-looking names (`*_TOKEN`, `*_SECRET*`, `*_API_KEY`,
`*PASSWORD*`) are removed from 4 characters, `USER`, `LOGNAME`, and `HOSTNAME`
from 3 characters, and any unknown name from 8 characters. A short allowlist of
harmless names (`SHELL`, `TERM`, `LANG`, `LANGUAGE`, `LC_*`, `PATH`, `GOPATH`,
`GOROOT`, `PWD`, `TMPDIR`, `EDITOR`, `VISUAL`, `COLORTERM`, `TERM_PROGRAM`,
`SHLVL`) keeps its values. The collector does not export the environment; an
allowlisted value that already appears in collected text is kept on purpose,
and home directory prefixes are still rewritten. A
secret-looking name is never allowlisted, and the unknown-name rule is
unchanged from policy version 1. `diagnostics.json` reports policy version 2.

The collector never includes credentials or environment values, SSH
aliases/configuration, `PROMPT.md`, context, transcripts, audit, workdirs,
configured cwd contents, global or agent shell scripts, image/plugin state
(module databases and plugin logs under `<base-dir>/plugins/` included),
provisioning replies, or user files. It does not open agent environment
configuration. Harness output can nevertheless contain arbitrary private natural
language, so inspect the ZIP before sending it under your organization's support
data policy. Export does not upload anything automatically.

Activity audit export is a separate, explicit operator action and is not a
support bundle. It can export one iteration or all retained iterations and may
contain prompts, reasoning, commands, tool arguments and results, model
responses, and user data. The Desktop warns before downloading the ZIP; the
export remains a local download and is never uploaded automatically. This does
not change the support-bundle exclusions above.

Portable image and team archives use a versioned manifest and bounded streaming
validation. Import rejects absolute or parent paths, NULs, duplicate/colliding
paths, symlinks, hardlinks, devices, FIFOs, excessive compressed/expanded size,
file count and path length, unmanifested content, and digest mismatches before
adopting staged data. Runnable image archives contain only the runnable image
artifact and its ref identity: never original source files or source CWD. Team
archives are compose-only and contain no image build contexts, source trees, or
runnable image bytes. They also never contain agent workspaces/data,
credentials, environment values outside the explicit compose contract,
external cwd contents, or plugin state. Raw archive routes use the same
loopback, CORS, and remote bearer-token boundary as JSON API routes.
