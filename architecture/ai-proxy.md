---
title: The AI proxy & the audit log
description: Every LLM call routes through the in-process AI proxy, which enforces budgets and writes a per-iteration audit transcript.
sidebar:
  label: AI proxy & audit
  icon: activity
---

Every LLM call an agent or plugin makes is routed
through the daemon's **in-process AI proxy** (`internal/core/aiproxy`). The proxy:

- **routes** to the configured provider and model;
- enforces **cost budgets** (`tariboy budget …`) and records usage and cost
  into `ai_requests` (`tariboy usage`);
- writes a **per-iteration audit transcript** (`proxy-transcript.jsonl`) — the
  real request/response including thinking and tool calls — so an iteration can
  be replayed and inspected after the fact. `tariboy daemon reindex` rebuilds
  the `ai_requests` metadata from these transcripts.

The [Cursor harness](#cursor-harness) is the exception to the last two points:
its traffic is metered without bodies, prices, or cost budgets.

The proxy drops the client's `Accept-Encoding` header when it forwards a
request. The upstream response still travels compressed, but the proxy
decompresses it, so the usage parser and transcripts see plain SSE or JSON and
the client receives the response uncompressed over loopback. Passing the
client's header through would leave compressed bytes that the usage parser
cannot read, and requests would be recorded with no model, tokens or cost.

## Request status

Each `ai_requests` row and transcript entry has a `status`. The HTTP status
from the upstream stays in `upstream_status`.

| Status | Meaning |
| --- | --- |
| `ok` | The upstream answered below 400 and the response arrived complete. |
| `auth_error` | The request had no valid attribution token or upstream credential. |
| `budget_block` | A cost budget or a task budget refused the request before it reached the upstream. |
| `quota_probe` | The upstream answered 429 to the startup quota probe of Claude Code (`max_tokens` 1, one user message `quota`). This is not a failure. |
| `rate_limited` | The upstream answered 429 to any other request, for example at a usage limit. |
| `client_closed` | The client went away before the exchange finished. The daemon stops the session after `loop.sh done`, so an open request at that time gets this status. |
| `upstream_error` | Every other failure: an upstream status of 400 or more, an unreachable upstream, or a cut response. |

While the newest request of a running iteration is `rate_limited`, the agent
status endpoint returns `active_iteration.rate_limited_since` with the time of
that request. The next accepted request clears it.

## Task budgets

A [task budget](/docs/tasks#task-budget) limits the AI spending of a task and
its subtree. The proxy does not know tasks: it checks the spending limits that
modules register in the core (`PUT ai/limits` of the
[module API](/docs/architecture/modules#routes)), and the `tasks`
module registers one limit for each task with a budget. That limit is over the
label `task_id`, its values are the keys and old keys of the task's subtree,
its message is `budget exceeded: task KEY`, and its scope is `task:KEY`.

The proxy checks the limits after the agent and group budgets, on every
request with a `task_id`, with the value as the lease carries it. The check
reads the database through the read pool on each request, with no cache: of
the limits over `task_id` that hold the value, from the one with the fewest
values, the first whose values spent, rounded to 6 decimals, the limit or more
refuses the request. Limits of one task tree are nested sets, so the one with
the fewest values is the nearest task above the request. The index
`idx_ai_requests_task_cost` (migration `0079`) serves the sums. The module
reads the spending of a budget the same way, with `POST ai/usage/sum` over the
same values: for `GET /api/tasks/{key}/budget`, a changed limit, a resume and
its reaction to a refusal. It reads the spending before it opens its own
transaction. If the core cannot be reached, these commands fail and change
nothing.

A refused request gets 429 with the limit's message,
`budget exceeded: task KEY`, in the Connect format for Cursor. Its usage row
has the status `budget_block`, and the audit event `budget_block` has the
limit's scope, `task:KEY`. If the check itself fails, for example on a
database error, the request is served and the proxy logs the warning
`task budget check failed`.

### The event of a refusal

Each refusal writes the event `ai.limit.exhausted` to the
[module event log](/docs/architecture/modules#event-log). Its `agent` is the
agent of the request, and its data names the module and the id of the limit,
the label `task_id`, the value of the refused request (the task key the lease
carried, not the key of the task with the limit), the limit and what its
values spent. The write runs in a goroutine, off the request path, in its own
transaction bounded to 10 seconds, the wait for the write connection
included. The proxy writes at most one event for each module, limit and value
in 10 seconds; the throttle is in memory and starts empty at each daemon
start. A failed write is logged as `ai limit exhausted: event not written` and
forgotten, so the next refusal of that value writes it.

The `tasks` module follows the event with its cursor `budget` and pauses a
workflow task or blocks a flexible one. It checks the task's budgets again
with the current tree and the spending it reads through the module API, so
an event from a limit that no longer matches the tree changes nothing. If the
core cannot be reached, the module logs
`task budget exhausted: pause or block failed; the event is read again` and
reads the event again after a backoff of up to 10 seconds. Any other failure
is logged as
`task budget exhausted: pause or block failed; the next refusal retries` and
the event is passed over, so later events still get their reaction; the next
refusal of that task after the 10 seconds writes a new event.

### When the limits lag the tree

The module keeps its set of limits true as the tree changes. A command whose
commit can change the set (a task created under a parent, a move, a requeue,
an import or a budget change) marks it changed, and the next pass of the
task notification worker, which the commit wakes, sends the whole set again.
In the time between the commit and that pass, usually milliseconds, the
proxy checks the old set:

- a new subtask, a task moved under a budget, and a new budget do not limit
  yet, so their requests are served;
- a lowered budget still serves requests up to the old limit;
- a task moved out from under a budget, a removed budget and a raised one
  still refuse with the old limit (the module's reaction to such a refusal
  changes nothing, because it checks the current tree).

The window is longer when the core cannot be reached (the next pass sends the
set again; once that has lasted a minute, the pass logs
`task budget limits not synced: the core cannot be reached` at Warn with the
error and since when, at most once a minute while it lasts), or when the core
refused the set (it is sent again no sooner than a minute later, and the pass
logs `task notification flush failed` with `sync budget limits`).

When nightly cleanup deletes at least one task, Tasks marks the limits
changed and wakes the notification worker after commit. The next successful
sync removes the deleted tasks' limits. As a fallback, the worker resends
the set once an hour even without a change.

The daemon binds the proxy listener early. Requests from running iterations
can queue there. With Tasks enabled, once the primary API starts serving,
the daemon waits up to ten seconds for the first attempt to register
queue addresses and budget limits. Even a failed pass ends the wait. On timeout it logs
`task queue addresses and budget limits not registered yet; serving the AI proxy and reporting ready`.

The proxy enforces the **last committed set** in `tariboyd.db`. A failed
replacement leaves the previous limits active. If only the reply was lost,
the newly committed set already applies. An empty installation has no
task limits until the first commit. A successful retry updates the set
without a proxy restart. The [supervised Tasks process](/docs/architecture/modules#supervised-tasks-startup)
requires confirmation of both replacements before accepting work.
Disabling the module or starting with modules off preserves existing limits.
Without a provider, new iterations have no task labels.

## Transcript after iteration close

At iteration close the daemon compresses `proxy-transcript.jsonl` into
`proxy-transcript.jsonl.gz` and removes the plain file. A request that is still
open when the session stops finishes later. The proxy then adds its entry to
the `.gz` as a new gzip member, and does not create a new plain file. Go,
`zcat` and Python read the members as one stream. `tariboy transcript` reads
the `.gz` first and then a plain file, if one exists. Older daemons left such a
plain file next to the `.gz`, and its entries come after the archived ones.

Every agent may also have four independent USD limits for the local calendar
hour, day, ISO week (Monday start), and month. Each defaults to `0` (unlimited)
and is separate from the legacy global/group rolling budgets. When one or more
non-zero limits are exhausted from immutable `ai_requests.cost_usd` history,
the proxy denies the next request before upstream provider access.

After token authentication establishes both agent and iteration attribution,
the proxy records that iteration's activity timestamp before forwarding the
request. This drives the non-blocking stalled-agent signal described in the
[state model](/docs/architecture/state-model): it never rejects, cancels, or
otherwise changes the request or iteration lifecycle, and a recording failure
is diagnostic-only.

During preparation the Tasks module selects the iteration task once: the
Goal, or the task of the open letters when the Goal has none (see
[The iteration task](/docs/architecture/iteration-loop#the-iteration-task)).
It resolves the task's top-level root (see
[Root of a Goal in another queue](#root-of-a-goal-in-another-queue)). The core stamps the
AI-proxy lease with `task_id` and `epic_id`. All requests in the iteration are
therefore attributed without an agent command. An iteration task that the
agent may not take as a Goal, for example a task in a customer status, is read
with the rights of the customer. If Tasks cannot read it, the iteration
runs unattributed and Tasks logs a warning. An iteration without an
iteration task, with no Goal and only letters without `task_key`, remains
unattributed.

An agent that creates or claims work after its iteration starts may use
`scripts/goal.sh set <TASK-KEY>`. The `tasks` module validates that Goal,
resolves its top-level root, has the core update the live lease
(`POST iterations/focus`), and persists the Goal; see
[Selecting a Goal during an iteration](/docs/architecture/iteration-loop#selecting-a-goal-during-an-iteration). Only later requests use
the new attribution; already recorded requests remain unchanged. A tagged live
lease rejects a different Goal.

### Root of a Goal in another queue

The `epic_id` is the real root of the task tree, also when the agent cannot
read it. A Goal can be a child in another queue than its parent (see
[Subtasks in another queue](/docs/tasks#subtasks-in-another-queue)). The agent
then cannot read the parent. Tasks reads the Goal with the rights of the
agent. A Goal that the agent cannot read, or reads only as a former workflow
holder, is refused with `not_found`. Tasks reads the ancestors of the Goal
with the rights of the customer. Thus the cost of the iteration goes to the
root of the customer's project.

The agent does not get the key of a root that it cannot read. In that case the
answer of `scripts/goal.sh set` has an empty `epic_id`. Only the proxy lease
and the recorded requests keep the real root. The operator sees it in
`tariboy usage --group-by epic`.

If Tasks cannot read an ancestor, for example because the ancestor was
deleted or the store failed, the walk stops. The last ancestor that Tasks
read becomes `epic_id`. Tasks writes a warning with the agent, the Goal,
that root and the error, and the iteration starts. A cycle of parents still
stops the iteration with an error.

## Pricing catalog and request costs

The daemon owns a last-known-good model-price catalog from LiteLLM's fixed
published source:

`https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json`

At startup it loads and validates the bounded local
`model-prices-litellm.json` cache before proxy requests begin. A missing or
invalid cache is non-fatal. If the cache is absent or at least 24 hours old, an
awaited daemon worker refreshes it after startup without blocking proxy
readiness, then refreshes every 24 hours until shutdown. Downloads have a
ten-second timeout, an eight-MiB limit, no redirect following, and complete
catalog validation before publication.

Runtime price resolution uses this precedence:

1. an operator-managed `manual` database row;
2. the latest valid `litellm` database row;
3. the built-in fallback for selected models.

LiteLLM per-token values are converted to USD per million tokens. When a model
does not publish a cache-write or cache-read price, ordinary input pricing is
used for that bucket. Provider parsers make the four token buckets exclusive:
OpenAI cache-read and cache-write tokens are subtracted from total input, while
Anthropic's already-separated values remain separate. Negative values are
clamped to zero.

One request looks up one complete in-memory price generation and stores the
resulting `cost_usd` in `ai_requests`. A later catalog publication cannot mix
prices within that request or recalculate its historical cost. Unknown models
remain proxyable and are recorded at zero cost with a bounded warning.

A successful refresh writes and syncs an owner-only temporary cache, atomically
renames it, replaces all `litellm` database rows in one transaction, and then
swaps the complete runtime map. If any candidate, download, cache, or database
step fails, the last valid runtime generation remains active; when database
publication fails after cache replacement, the next startup can reconcile the
valid cache. `pricing_catalog_loaded`, `pricing_catalog_refreshed`, and
`pricing_catalog_error` logs/events expose only source, generation time,
accepted model count, and a stable error class. They never include the catalog
body, credentials, or model request data.

## Group snapshots and Usage

After request attribution is known, the proxy resolves the agent's current
group once and stores its identifier and display name with the Usage row. A
lookup failure records an explicitly ungrouped request rather than dropping
usage. Current groups use their name as both identifier and display name, but
the stored fields remain request-time snapshots: later group or membership
changes do not rewrite them.

The server `usage` command and `/api/usage` route apply one group predicate to
the aggregate rows, daily series, summary totals, and newest-first request list.
An absent group returns all snapshots, a group name selects that saved
identifier, and `__ungrouped__` selects null snapshots. Recent requests are
bounded to 200 rows. The Desktop behavior is described in [Web UI
architecture](/docs/architecture/web-ui#server-usage).

For task and epic grouping, `agent.usage` asks the Tasks service
`task.titles` for current titles visible to the reported agent. It sends
sorted, distinct nonempty keys in batches of up to 500. Tasks resolves the
keys with the agent's usual visibility rules and returns titles under their
original stored AI keys, including old keys that resolve to renamed tasks.
An unknown or inaccessible task, an empty title or a failed lookup leaves
the bare key. If a batch fails, other batches can still supply titles.
Untagged rows keep the label `untagged`, and iteration and model grouping
need no title lookup.

## Keys never reach plugins

Because the proxy is the only path to an LLM, plugins never receive the upstream
provider key: the daemon **scrubs `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` from
plugin environments** and hands out short-lived scoped proxy tokens instead.

## Codex harness

Codex harness iterations are configured automatically with a per-invocation
custom provider that uses this tokenized proxy (including Codex's Responses API).
Operators do not need to set `OPENAI_BASE_URL` or place an OpenAI provider key in
an agent environment for audit attribution. The transcript reader normalizes
Responses API messages, reasoning summaries, local shell actions, function and
MCP calls, and their results into the same readable Activity timeline used for
other harnesses.

Activity can copy that readable timeline as Markdown for one iteration or all
retained iterations. Its explicit ZIP export contains `audit.md` for human
review and lossless `audit.jsonl` records for downstream analysis. The JSONL
records preserve the raw proxied request and response bodies.

## OpenCode harness

Both OpenCode launch modes prepare provider routes before starting the shim.
After the global and agent shell scripts run, bounded `opencode debug config`
and `opencode models --verbose` probes resolve the main model, `small_model`,
and explicitly configured agent models. The main model must be an explicit
`provider/model` selection in the agent settings or OpenCode configuration.
When no small model is configured, it uses the main model.

Each selected provider's original address is bound to the iteration lease.
Address templates such as `${API_HOST}` use the final launch environment.
An unresolved template fails preparation before the harness starts.
An in-memory `OPENCODE_CONFIG_CONTENT` overlay replaces its `options.baseURL`
with a tokenized local route, limits enabled providers and their model lists,
and is checked again with `debug config`. Image skills keep their existing
`OPENCODE_CONFIG_DIR`. Original configuration and authentication files are not
rewritten, and API keys remain OpenCode's responsibility. The proxy forwards
provider authentication only to the bound upstream and removes its own token.
For example, `kimi-code-plan-global/k3` keeps Kimi's coding endpoint rather
than selecting OpenAI from the model name.

Supported transports are `@ai-sdk/openai`, `@ai-sdk/openai-compatible`, and
`@ai-sdk/anthropic` with API-key authentication. Missing proxy service, failed
probes, unresolved models, external OpenCode plugins, OAuth credentials, model
transport overrides, and incompatible transports fail preparation. Inline
`OPENCODE_CONFIG_CONTENT` must be a JSON object; JSONC configuration files
remain supported by OpenCode. No direct-provider fallback is installed. After
the probes pass, Tariboy can add its own
[instant mail plugin](/docs/reference/mail#harness-support) to the overlay.
The probes never see it, and it does not change the provider addresses.

Requests use the ordinary usage, budget, attribution, and full transcript path.
OpenAI-compatible streams request final usage. Provider routes survive daemon
handoff with the lease and disappear when it is revoked. This accounts for new
iterations; previous direct requests have no proxy transcript to recover.

Pricing uses the exact returned or requested model identifier, including `k3`,
without substituting a similar model. Unknown prices retain token counts and
zero cost with a bounded warning. OpenCode's zero Kimi catalog price does not
establish a per-token subscription price: a reliable manual or catalog price
is needed for nonzero USD accounting. Unknown prices also mean USD budgets
cannot cap actual provider spend.

## Cursor harness

The Cursor CLI speaks Connect RPC over HTTP/2, so the proxy listener also
accepts cleartext HTTP/2 (h2c) on its loopback address. Requests whose path is
`/auth…` or a method of an `agent.v1.*` or `aiserver.v1.*` service are routed to
the `cursor` provider and streamed unchanged to `https://api2.cursor.sh`, or to
`TARIBOY_UPSTREAM_CURSOR_BASE_URL` when the daemon environment sets it. The
same path-safety guard as other providers applies. The proxy never injects a
provider key: the client's own `Authorization` header is forwarded as sent.

Cursor metering differs from the other providers:

- Request and response bodies are binary Connect frames and are **not**
  written to `proxy-transcript.jsonl`. Each proxied request still produces a
  metadata row with the path, status, and latency, but zero tokens and no
  model.
- Batch iterations read token counts from the `result` event of the CLI's
  `stream-json` stdout and record one extra `cursor` row per result. It names
  the agent's configured model id, or the CLI's display name when the agent
  uses `auto` or no model. That row is also appended to the iteration
  transcript, so `tariboy daemon reindex` restores it. Interactive Cursor
  iterations have no machine-readable stdout and record no token counts.
- `tariboy usage` therefore counts the per-request traffic rows plus one usage
  row per result, so its Cursor request count is higher than the number of
  model calls.
- Cursor reports no price, so `cost_usd` stays empty. Cursor traffic never adds
  to any USD budget or calendar limit. A budget already exhausted by other
  spend still blocks Cursor requests; the proxy then answers HTTP 429 with a
  Connect `resource_exhausted` error instead of the Anthropic error envelope.

## Daemon restart continuity

The proxy listener remains in-process, so a daemon restart creates a brief
loopback outage. Its concrete `127.0.0.1:PORT` and active per-iteration token
leases are atomically stored in the owner-only
`~/.tariboy/aiproxy-handoff.json`. The replacement daemon prunes leases whose
iteration is no longer `running`, binds the same address, and accepts the
surviving harness's existing token. If that address is occupied while a live
lease exists, startup fails instead of silently moving the proxy and marooning
the harness on its old URL.

Adoption removes the carried lease after the shim produces a terminal result.
The handoff file is runtime-sensitive state: it is not part of SQLite, audit
logs, transcripts, or support bundles.

The pricing catalog cache has a different purpose and lifecycle from this
handoff file. It contains external model-price data, not active tokens, but is
also owner-only and excluded from support bundles. See [Security and
controls](/docs/security-controls#pricing-catalog-boundary).
