# Tasks Module, Pull Request 3: AI Proxy and Budget — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The AI proxy stops calling Native Tasks and Tasks stops reading `ai_requests`: a task budget becomes a spending limit Tasks registers in the core, the core checks it on each request and reports an exhausted limit as an event, and Tasks reads AI usage through the module API.

**Architecture:** The core gets a small store of *AI limits* owned by a module (`ai_limits`, `ai_limit_values`): a limit is an amount in USD over a set of values of a lease label (`task_id`). The proxy's task-budget step asks that store instead of a callback into Tasks, and on a refusal writes the event `ai.limit.exhausted` off the request path. Tasks keeps the limits in step with its task tree by replacing its whole set (`PUT ai/limits`) from the notification worker's pass, follows the event log to pause or block the task whose request was refused, and reads spending with `POST ai/usage/sum` and `GET ai/usage/by-label`, always before it opens a transaction.

**Tech Stack:** Go, SQLite (one write connection), `internal/aiproxy`, `internal/ailimits` (new), `internal/modevents`, `internal/moduleapi`, `internal/modkit`, `internal/modproto`, `internal/core/modulehost`, `internal/tasks`, `internal/tasknotify`, `internal/modules/tasks`, `internal/daemon`.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` — sections «Ограничения», «Что меняется в поведении» (decision 2), «AI proxy (PR 3)», «Кому доступны новые права и хуки», «Как измеряется прогресс», «Порядок PR» (row 3), and «Решения автора» → «Решения плана PR 3».

## Global Constraints

- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` do not change by a byte.
- `internal/moduleapi/testdata/openapi.json` only grows. Update it with `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi`.
- A request the proxy refuses for a task budget keeps its answer byte for byte: status `429`, the body `writeBudgetBlock` writes with the message `budget exceeded: task <KEY>`, the usage row status `budget_block`, and the audit event `budget_block` with data `{"scope":"task:<KEY>"}`. `<KEY>` is the current key of the nearest task, from the task of the request up to its root, whose limit its subtree spent.
- The moment of refusal does not move: a request is refused when `round(sum, 6 decimals) >= limit`, where the sum covers the task, its descendants and their old keys, as `subtreeSpend` computes it today.
- A failed limit check lets the request through and logs one warning, as today. The check never waits for a module.
- The reaction to a refusal keeps its text and effect: a workflow task is paused with reason `budget_exhausted` and the note `budget exhausted: task <KEY> spent $<S> of $<L>.`; a flexible task is blocked with that text (no final dot), gets the comment of `blockForBudgetTx` and the letter `task.budget_exhausted` from `system:budget`. A task already paused, blocked, closed or no longer over a limit is left as it is.
- `tasks.budget`, `tasks.update --budget-usd`, the resume refusal `409 budget_exhausted` and `tasks.activity` answer what they answer today for the same data.
- Neither the core nor Tasks calls across the boundary while it holds a database transaction or the write connection. A value Tasks needs from the core inside a transaction is read before the transaction opens.
- A second half that is no longer atomic with its first half is an idempotent call repeated until it succeeds, survives a daemon restart, and treats a core it cannot reach as "not an attempt" (`tasks.MailUnreachable`).
- `internal/modules/tasks/testdata/boundary.json` only shrinks (`-update-boundary`; never `-grow-boundary`). `internal/tasks` does not import `internal/modkit`.
- New permissions `ai.limits` and `ai.usage` and the event type `ai.limit.exhausted` are for modules shipped with tariboy: an external module that declares one is refused at install with `403 permission_denied` naming it.
- Tests: `t.Parallel()` unless a comment says why not; `testutil.WaitFor` instead of sleeps; sockets under `testutil.ShortDir(t)`; every test daemon has its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and no shared HTTP listener; never `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`.
- TDD: a failing test before each behaviour change. Complexity gates: gocyclo 25, gocognit 65.
- Commits: message `area: what changed` with a body that says why, written to a file and passed with `git commit -F`. No `Co-Authored-By`, `Signed-off-by` or "Generated with" line. No version bump. The branch stays linear.
- Product documentation is in English; the design is in Russian. Do not edit the OpenAPI snapshots or the generated UI types by hand.

## Review Focus

1. **A subtree that changed a moment ago.** A subtask is created (or a task moved, or requeued under a new key) under a task with a budget, and its first AI request arrives before Tasks has replaced its limits. Expected: that request is not counted against the limit until the next worker pass (a signalled pass, well under a second), and after it the whole spending counts, because the sum is computed on every request. A daemon crash between the commit and the pass is repaired by the sync at start. Tests in Task 4.
2. **The customer raises a spent limit.** Expected: the next request of the task is served as soon as the pass after the commit replaced the limits; the blocks that name the task are lifted in the same command as today. Tests in Tasks 4 and 6.
3. **A task unblocked by hand while still over its limit.** Today each refused request calls `HandleBudgetExhausted` again, so the task is blocked again. Expected: the same, within the event throttle (10 s). Test in Task 5.
4. **The lease label and the limit values must be the same strings.** The proxy matches the lease's `task_id` against the values exactly; the old check normalised the key first. Expected: every key the loop puts on a lease (`internal/loop/task_attribution.go`) is a current key or an alias as stored, so it is in the values of each limit above it. A test in Task 5 runs the old check and the new one on the same tree with keys, aliases and a requeued task and compares the answers.
5. **Upgrade of an installation with budgets.** Expected: after the first start the limits exist before the first agent request is served, up to the 10 s bound of the ready wait (the sync runs in the worker's start-up step that the ready gate already waits for, and the AI proxy starts serving only after that wait; its listener is bound before, so requests wait in its backlog), and a task over its limit is refused exactly as before the upgrade. Test in Task 5.

## File Structure

| File | Responsibility |
| --- | --- |
| `internal/store/migrations/0086_ai_limits.sql` | Tables `ai_limits` and `ai_limit_values` |
| `internal/store/migrations/0087_task_event_cursor.sql` | The cursor of Tasks in the event log |
| `internal/ailimits/ailimits.go` | The limits store: replace a module's set, check a label value, sum usage, remove a module |
| `internal/aiproxy/proxy.go` | The task-budget step asks `Limits`; the exhausted event |
| `internal/aiproxy/limitevents.go` | Throttle and write of `ai.limit.exhausted` off the request path |
| `internal/modproto/ai.go` | Wire types of the three routes and of the event data |
| `internal/moduleapi/ai.go` | Handlers of `PUT ai/limits`, `POST ai/usage/sum`, `GET ai/usage/by-label` |
| `internal/modkit/client.go` | `SetAILimits`, `AIUsageSum`, `AIUsageByLabel` |
| `internal/tasks/ledger.go` | `Ledger`: the AI accounting of the core as Tasks uses it |
| `internal/tasks/budget_limits.go` | The desired limit set from the task tree; the dirty flag; `SyncBudgetLimits` |
| `internal/tasks/budget.go` | Spending read through the `Ledger` before each transaction; no SQL on `ai_requests` |
| `internal/modules/tasks/budget_events.go` | Following `ai.limit.exhausted` |
| `internal/daemon/task_budget.go` | Deleted |
| `internal/core/modulehost/startup_sweep.go`, `internal/moduleapi/mail.go`, `internal/core/modulehost/api.go` | Follow-ups of pull request 2 (Task 1) |

---

### Task 1: Follow-ups of pull request 2

Two of the four items the pull request left open are fixed here; the other two stay (see Decisions).

**Files:**
- Modify: `internal/core/modulehost/mailrules.go`, `internal/moduleapi/api.go`, `internal/moduleapi/mail.go`, `internal/core/modulehost/api.go`, `internal/daemon/modules.go`, `internal/daemon/phases.go`
- Create: `internal/core/modulehost/startup_sweep.go`
- Test: `internal/moduleapi/mail_test.go`, `internal/core/modulehost/api_test.go` (or the file that tests the protocol 1 `mail/send`), `internal/core/modulehost/mailkinds_core_test.go`, `internal/daemon/tasks_queue_mail_test.go`
- Docs: `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`

**Interfaces:**
- Produces: `func (h *Host) MailKindOwner(kind string) (module string, ok bool)` — the owner of a declared kind, from the same in-memory snapshot as `MailKindRule`; `modulehost.CoreMailKinds` answers `("core", true)`.
- Produces: `moduleapi.Config.KindOwner func(kind string) (string, bool)`; the protocol 1 module API takes the same function.
- Produces: `func (h *Host) SweepOwnerless(owners []string, remove func(module string)) []string` — calls `remove` for each owner that is neither an installed record (enabled or disabled) nor an embedded module, and returns those names.

- [ ] **Step 1: Failing tests for the kind check on send.** `TestMailSendRefusesAKindOfAnotherModule`: a module without kinds sends `kind: "task.question"` while `tasks` declares it → `403 forbidden`, message `module <name> may not send letters of kind task.question: it belongs to tasks`; the same for `budget.warn` (`it belongs to the core`); the owner itself, a kind nobody declares, and an empty kind are accepted. The same three cases for the protocol 1 `mail/send` of `internal/core/modulehost/api.go`.
- [ ] **Step 2: Implement the check** in both send handlers, before `Mail.Send`. Extend `TestSentMailKindsAreCoreOrDeclaredByAShippedModule` so it also fails when a shipped module of either protocol sends a kind another one owns (the Telegram module: confirm with `rg` what kinds it sends and state the result in the report).
- [ ] **Step 3: Failing test for the sweep.** `TestStartDropsMailAddressesOfAModuleThatIsGone` (daemon): insert an address and a cursor of a module with no record, and an undelivered letter to it; start the daemon; the address and the cursor are gone, the letter is dead with `module_removed`; the addresses of `tasks` and of a disabled installed module are untouched.
- [ ] **Step 4: Implement the sweep.** In daemon start, after the embedded module is added and before address delivery starts: `mail.AddressOwners()` (new, lists the distinct modules of `mail_addresses` and `mail_address_cursors`) → `host.SweepOwnerless(owners, removeModuleMail)`. It runs with modules off too: it reads records, not running state. Task 2 adds the limits to the same call.
- [ ] **Step 5: Docs.** `modules.mdx`: the send rule under `mail/send` and in "Letter kinds"; "Current limitations": replace the sentence on a half-failed removal with the sweep. `security-controls.mdx`: a module sends only kinds it declared or nobody declared.
- [ ] **Step 6:** Run `go test -count=1 -p 2 ./internal/moduleapi ./internal/core/modulehost ./internal/daemon ./internal/mail`. Commit `mail, modules, daemon: a module sends only its own kinds; ownerless addresses are dropped at start`.

### Task 2: AI limits in the core

**Files:**
- Create: `internal/store/migrations/0086_ai_limits.sql`, `internal/ailimits/ailimits.go`, `internal/ailimits/ailimits_test.go`
- Modify: `internal/modproto/consts.go`, `internal/modproto/ai.go` (new), `internal/core/modulehost/manifest_v2.go`, `internal/core/modulehost/permissions.go`, `internal/daemon/modules.go`, `internal/daemon/phases.go`
- Test: `internal/core/modulehost/manifest_ai_test.go`, `internal/store` migration test in the style of `task_queue_addresses_migration_test.go`

**Interfaces:**
- Produces (`modproto`): `PermAILimits = "ai.limits"`, `PermAIUsage = "ai.usage"`, `EventAILimitExhausted = "ai.limit.exhausted"`, and

```go
// AILimit is a spending limit over the values of a lease label.
type AILimit struct {
	ID       string   `json:"id"`        // ^[a-z0-9][a-z0-9:._-]{0,63}$, unique in the module
	Label    string   `json:"label"`     // "task_id" or "epic_id"
	Values   []string `json:"values"`    // 1 to 100000 values, each 1 to 128 bytes (raised from 20000 while building: design decision 11)
	LimitUSD float64  `json:"limit_usd"` // finite, above 0
	Message  string   `json:"message"`   // one line, 1 to 200 bytes: the text of the refusal
	Scope    string   `json:"scope"`     // one line, 1 to 100 bytes: the scope of the audit event
}
```

- Produces (`ailimits`):

```go
func New(st *store.Store) *Store
// Replace makes limits the whole set of module in one transaction; an
// unchanged limit is not rewritten. It reports how many limits changed.
func (s *Store) Replace(module string, limits []modproto.AILimit) (changed int, err error)
// Check returns the exhausted limit with the fewest values among the limits
// whose label is label and whose values contain value.
func (s *Store) Check(label, value string) (Hit, bool, error)
type Hit struct{ Module, ID, Message, Scope string; LimitUSD, SpentUSD float64 }
// Sum returns round6(SUM(cost_usd)) of the requests whose label is in values.
func (s *Store) Sum(label string, values []string) (float64, error)
func (s *Store) RemoveModule(module string) error
func (s *Store) Owners() ([]string, error)
```

- [ ] **Step 1: Migration.** `ai_limits(module TEXT, id TEXT, label TEXT, limit_usd REAL, message TEXT, scope TEXT, n_values INTEGER, digest TEXT, PRIMARY KEY(module, id))`; `ai_limit_values(module TEXT, limit_id TEXT, value TEXT, PRIMARY KEY(module, limit_id, value)) WITHOUT ROWID`; `CREATE INDEX idx_ai_limit_values_value ON ai_limit_values(value)`. `digest` is the hash of the sorted values, so `Replace` can skip an unchanged limit.
- [ ] **Step 2: Failing tests of the store.** `Replace` twice with the same set changes nothing the second time; a limit left out is deleted with its values; `Check` on a tree of three nested limits returns the innermost exhausted one and its `SpentUSD`; a sum exactly equal to the limit is a hit and one micro-dollar below is not (`round6`); a value in no limit → no hit; `epic_id` sums the `epic_id` column; `RemoveModule` leaves the other module's limits; values over the bounds and a non-finite `limit_usd` are refused by `Validate`.
- [ ] **Step 3: Implement** `internal/ailimits`. `Check` reads `ai_limits` joined to `ai_limit_values` by value, ordered by `n_values`, then sums `ai_requests` for each candidate with `r.<label> IN (SELECT value FROM ai_limit_values WHERE module=? AND limit_id=?)`; confirm with `EXPLAIN QUERY PLAN` in a test that the sum searches `idx_ai_requests_task_cost` and the lookup searches `idx_ai_limit_values_value`. No cache: the sum runs on every request, as today.
- [ ] **Step 4: Manifest.** `ai.limits` and `ai.usage` join the known permissions; `ai.limit.exhausted` joins `knownEvents`. `CheckPermissions` refuses both permissions for a module that is not bundled, and refuses the event type unless the module holds `ai.limits`. Tests: an external manifest with each → `403 permission_denied` naming it.
- [ ] **Step 5: Lifecycle.** `module rm` drops the module's limits (the `OnModuleRemoved` hook, next to `removeModuleMail`); `module disable` keeps them. The start sweep of Task 1 also takes `ailimits.Owners()`.
- [ ] **Step 6:** Run `go test -count=1 -p 2 ./internal/ailimits ./internal/core/modulehost ./internal/store/... ./internal/daemon`. Commit `ailimits, modules: spending limits a module registers in the core`.

### Task 3: Module API and SDK for limits and usage

**Files:**
- Create: `internal/moduleapi/ai.go`, `internal/moduleapi/ai_test.go`
- Modify: `internal/moduleapi/api.go`, `internal/moduleapi/testdata/openapi.json` (regenerated), `internal/modkit/client.go`, `internal/modkit/core.go` (or where `Core` is declared), `internal/moduleapi/moduleapitest`, `internal/daemon/modules.go`, the fakes of `modkit.Core` in tests

**Interfaces:**
- Produces (routes, all under `/api/module/v1/`):

| Route | Permission | Request | Result |
| --- | --- | --- | --- |
| `PUT ai/limits` | `ai.limits` | `AILimitsRequest{Limits []AILimit}` — at most 10 000 limits, body at most 16 MiB | `AILimitsResponse{Limits int, Changed int}` |
| `POST ai/usage/sum` | `ai.usage` | `AIUsageSumRequest{Label string, Sets []AIUsageSet{ID string, Values []string}}` — at most 1000 sets | `AIUsageSumResponse{Sums []AIUsageSum{ID string, CostUSD float64}}` |
| `GET ai/usage/by-label` | `ai.usage` | query `label` (required), `agent`, `since`, `until` (stored-format time strings, passed to `aiproxy.UsageFilter` unchanged) | `AIUsageByLabelResponse{Rows []AIUsageRow}` |

`AIUsageRow{Value, Agent string; Iterations, Requests, Tokens int; CostUSD float64; FirstTS, LastTS string}` — the columns of `aiproxy.TaskUsageRow`.

- Produces (`modkit.Core`): `SetAILimits(ctx, []modproto.AILimit) (changed int, err error)`, `AIUsageSum(ctx, label string, sets []modproto.AIUsageSet) (map[string]float64, error)`, `AIUsageByLabel(ctx, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)`.
- Consumes: `ailimits.Store` (Task 2); `aiproxy.Store.TaskUsage` for `by-label` with `label=task_id` (the only label it accepts now; another answers `400 invalid_argument`).

- [ ] **Step 1: Failing route tests** with `moduleapitest`: `PUT ai/limits` stores a set and answers the counts; a second identical call answers `changed: 0`; an invalid limit is `400 invalid_argument` naming the field and stores nothing; without the permission `403`. `POST ai/usage/sum` returns one sum for each set, `0` for an empty set, the same rounding as `ailimits.Sum`. `GET ai/usage/by-label` returns the rows of `TaskUsage` for the same filter, compared field by field.
- [ ] **Step 2: Implement** the handlers and `moduleapi.Config.AI` (an interface the daemon fills with the limits store and the usage store; nil answers `503 unavailable`).
- [ ] **Step 3: SDK** methods and the harness; regenerate the module API snapshot; check that nothing was removed from it.
- [ ] **Step 4:** Run `go test -count=1 -p 2 ./internal/moduleapi/... ./internal/modkit ./internal/modules/...`. Commit `moduleapi, modkit: register AI limits and read AI usage`.

### Task 4: Tasks keeps its limits in the core

The old check stays in the proxy until Task 5; this task only makes the limits exist and stay true.

**Files:**
- Create: `internal/tasks/ledger.go`, `internal/tasks/budget_limits.go`, `internal/tasks/budget_limits_test.go`
- Modify: `internal/tasks/service.go`, `internal/tasks/tree.go`, `internal/tasks/keys.go`, `internal/tasks/transfer.go`, `internal/tasks/workflow.go`, `internal/tasks/requeue.go` (every commit that changes a parent, a key, an alias, a budget, or creates or deletes a task), `internal/tasknotify/publisher.go`, `internal/modules/tasks/module.go` (permissions `ai.limits`, `ai.usage`), `internal/daemon/phases.go`, `internal/daemon/tasks_module.go`
- Test: `internal/daemon/tasks_budget_limits_test.go`

**Interfaces:**
- Produces:

```go
// Ledger is the AI accounting of the core as Tasks uses it. modkit.Core
// satisfies it.
type Ledger interface {
	SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error)
	AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error)
	AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)
}
func (s *Service) SetLedger(l Ledger)
// BudgetLimits returns the limit of every task with budget_usd > 0.
func (s *Service) BudgetLimits(ctx context.Context) ([]modproto.AILimit, error)
// SyncBudgetLimits replaces the module's limits when the set is marked
// changed or was never sent in this process.
func (s *Service) SyncBudgetLimits(ctx context.Context) error
```

- A limit of task `T`: `ID = "task:" + <numeric id>`, `Label = "task_id"`, `Values` = the keys of `T` and of its descendants and their old keys (the inner `SELECT` of `subtreeSpend`, on task tables only), `LimitUSD = T.budget_usd`, `Message = "budget exceeded: task " + T.Key`, `Scope = "task:" + T.Key`.
- The worker pass becomes: repair queue addresses → **sync budget limits** → send → close. `Publisher` gets `SetLimits(interface{ SyncBudgetLimits(context.Context) error })`.

- [ ] **Step 1: Failing tests of `BudgetLimits`:** a tree with budgets on the root and on a grandchild, a task requeued under a new key, a task moved between parents, a closed task with a budget (it keeps its limit: its subtree can still spend), a task with budget 0 (no limit). The values equal what `subtreeSpend` sums over, checked by running both on the same store.
- [ ] **Step 2: Implement** `BudgetLimits` and the dirty flag: `markLimitsChanged()` is called after the commit of every command listed above (an `atomic.Bool` in the service, set before `s.signal()`); the flag starts set, so the first pass of a process always syncs.
- [ ] **Step 3: Failing tests of `SyncBudgetLimits`** with `moduleapitest`: a clean flag makes no call; a set flag makes one `PUT` and clears the flag only on success; an unreachable core leaves the flag set and returns an error `MailUnreachable` accepts; a change committed while the call is in flight is not lost (the flag is cleared before the read of the desired set, and set again on failure).
- [ ] **Step 4: Wire** the ledger (the same late-bound core client as the Mailroom), the pass, and the start: the worker's start-up step that already syncs the queue addresses also syncs the limits, so the ready gate covers both.
- [ ] **Step 5: Daemon tests.** `TestBudgetLimitFollowsTheTaskTree`: set a budget → the core holds the limit; create a subtask → its key is among the values after `WaitFor`; requeue → the old key stays as a value; remove the budget → the limit is gone. `TestBudgetLimitsAreRegisteredBeforeReady`: a store with a budget written before start holds the limit when `Ready` is called.
- [ ] **Step 6:** Run `go test -count=1 -p 2 ./internal/tasks ./internal/tasknotify ./internal/modules/tasks ./internal/daemon`. Commit `tasks: register task budgets as AI limits of the core`.

### Task 5: The proxy checks the core's limits; Tasks follows the event

**Files:**
- Create: `internal/aiproxy/limitevents.go`, `internal/aiproxy/limitevents_test.go`, `internal/modules/tasks/budget_events.go`, `internal/tasks/event_cursor.go`, `internal/store/migrations/0087_task_event_cursor.sql`
- Modify: `internal/aiproxy/proxy.go`, `internal/aiproxy/proxy_test.go` (the task budget tests), `internal/daemon/phases.go`, `internal/modules/tasks/module.go` (`events.read`, `Events: ["ai.limit.exhausted"]`), `internal/tasks/budget.go`
- Delete: `internal/daemon/task_budget.go`, `internal/daemon/task_budget_test.go` (its cases move to the tests below)
- Test: `internal/daemon/tasks_budget_test.go`, `internal/tasks/budget_parity_test.go`

**Interfaces:**
- Produces (`aiproxy.Config`), replacing `TaskBudget` and `TaskBudgetExhausted`:

```go
// Limits finds the exhausted limit of a lease label value. Nil skips the step.
Limits interface{ Check(label, value string) (ailimits.Hit, bool, error) }
// LimitExhausted is told of each refusal; it returns at once.
LimitExhausted func(agent, value string, hit ailimits.Hit)
```

- Produces: the event `ai.limit.exhausted`, agent = the agent of the refused request, data `modproto.AILimitExhausted{Module, Limit, Label, Value string; LimitUSD, SpentUSD float64}`. One event for each `(module, limit, value)` in 10 seconds; the throttle is in memory and empty after a restart. The write is its own transaction in a goroutine (`modevents.AppendTx`, then `Notify`); a failed write is logged and forgotten, so the next refusal writes it.
- Produces (`internal/tasks`, which does not import `modkit`): `func (s *Service) EventCursor(name string) (int64, error)`, `func (s *Service) SaveEventCursor(name string, seq int64) error` over `task_event_cursor(name TEXT PRIMARY KEY, seq INTEGER NOT NULL)`, and the existing `HandleBudgetExhausted`.
- Produces (`internal/modules/tasks/budget_events.go`): `func FollowBudgetEvents(ctx context.Context, core modkit.Core, svc BudgetEvents) error` — `modkit.FollowEvents` for the type `ai.limit.exhausted` with the cursor `budget`; for an event whose `Module` is `tasks` it calls `HandleBudgetExhausted(ctx, Value)`; a handler error leaves the cursor, so the event is read again; an expired cursor continues from the start of the kept log (a lost event is written again by the next refusal after the throttle).

- [ ] **Step 1: Parity test first** (`budget_parity_test.go`, external package): build a store with a tree (budgets at two levels, an alias, a requeued task, spending rows exactly at, just below and above the limits), run `exhaustedBudget` for every key and `ailimits.Check("task_id", key)` after `Replace(BudgetLimits())`, and compare key of the limit, spent and over. It passes on the code of Task 4; it is the net under this task. When `exhaustedBudget` is deleted in Task 6, keep the expectations as rows captured from the last run that had both.
- [ ] **Step 2: Failing proxy tests:** with `Limits` set, a request whose lease has a `task_id` under an exhausted limit gets the same `429` body, usage row and audit data as the existing task budget tests expect (reuse their expectations unchanged); a failing `Check` serves the request and logs one warning; an untagged lease skips the step; `LimitExhausted` is called once for each refusal.
- [ ] **Step 3: Implement** the step and `limitevents.go`. Test the throttle with an injected clock: two refusals of one value in 10 s write one event, a third after 10 s writes a second, another value writes its own.
- [ ] **Step 4: Failing daemon tests:** `TestBudgetRefusalPausesAWorkflowTask` and `TestBudgetRefusalBlocksAFlexibleTask` (the cases of `task_budget_test.go`, now through a real refusal, the event and the follower); `TestBudgetRefusalBlocksAgainAfterAManualUnblock` (Review Focus 3); `TestBudgetEventIsReadAgainAfterAFailedHandler`; `TestUpgradeKeepsARefusal` (Review Focus 5: a store written by the previous code, with a spent budget; after start the first request is refused with the same answer).
- [ ] **Step 5: Implement** the follower and wire it in the daemon as a worker of the tasks module (started with the notification worker, stopped with it). Delete `newTaskBudgetHooks` and the two `aiproxy.Config` fields.
- [ ] **Step 6:** Run `go test -count=1 -p 2 ./internal/aiproxy ./internal/tasks ./internal/daemon ./internal/modules/tasks` and `make tariboy-tasks-e2e`. Commit `aiproxy, tasks: the proxy checks the core's limits; Tasks follows ai.limit.exhausted`.

### Task 6: Tasks reads spending through the module API

**Files:**
- Modify: `internal/tasks/budget.go`, `internal/tasks/workflow.go` (`UpdateTask`), `internal/tasks/workflow_pause.go` (resume), `internal/modules/tasks/activity.go`, `internal/modules/tasks/module.go` (drop `Config.Usage` and the type `Usage`), `internal/daemon/tasks_module.go` (drop `taskUsage`), `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/tasks/budget_test.go`, `internal/modules/tasks/commands_test.go`

**Interfaces:**
- Produces: `func (s *core) budgetChain(ctx context.Context, key string) ([]budgetLevel, error)` — the tasks with a limit from the task of `key` up to its root, nearest first, each with its key, limit and value set, read on the reader connection; and `func (s *core) spendOf(ctx context.Context, levels []budgetLevel) error`, one `AIUsageSum` call that fills `SpentUSD`. `exhaustedBudget` becomes a pure function over filled levels.
- `TaskBudget`, `liftBudgetBlocksTx`, `HandleBudgetExhausted` and `resumeDecisionStatusTx` take the spending read **before** their transaction opens, and re-read the task inside it as they do today. A task whose budget or parent changed between the read and the transaction is decided with the spending read; that window is the one decision 1 of the design already accepts.
- `tasks.activity` reads its usage rows with `Ledger.AIUsageByLabel`; the stored-format bounds are passed unchanged (the test `TestActivityPassesStoredTimeBoundsToUsage` keeps its expectations against the query).

- [ ] **Step 1: Failing tests:** a `Ledger` fake that records calls and fails the test if a call arrives while a transaction of the service is open (wrap the store's `BeginTx` in the test, as the Mailroom tests do); `tasks.budget`, the lift on a raised limit, the resume refusal and the exhausted handler give the answers the existing tests expect; a `Ledger` that cannot be reached makes `tasks.budget` and a budget change fail with the error of the call, as `CreateQueueWorkflowTrigger` fails when `MailPosition` cannot be read (`internal/tasks/workflow_triggers.go`), and the budget change writes nothing.
- [ ] **Step 2: Implement.** Delete `subtreeSpend` and the SQL on `ai_requests`. Run `-update-boundary`: `internal/tasks/budget.go : ai_requests` leaves the list.
- [ ] **Step 3: Activity** through the ledger; delete `Config.Usage`, `Usage` and `taskUsage`.
- [ ] **Step 4:** Run `go test -count=1 -p 2 ./internal/tasks ./internal/modules/tasks ./internal/daemon ./internal/commands` and `make tariboy-tasks-e2e`. Commit `tasks: read AI spending through the module API; no SQL on ai_requests`.

### Task 7: Documentation and the numbers

**Files:**
- Modify: `docs/docs/architecture/modules.mdx` (permissions `ai.limits`, `ai.usage`; the three routes; the event; the limits of the tasks module; what `module disable` and `module rm` do to limits), `docs/docs/architecture/ai-proxy.mdx` (the task-budget step, the event, the stale-subtree window), `docs/docs/security-controls.mdx`, `docs/docs/architecture/state-model.mdx` (the new tables), `docs/docs/tasks.mdx` if it describes budgets, `docs/docs/development.mdx` ("The tasks module": the ledger, the pass order, the parity test), `docs/superpowers/specs/2026-12-08-tasks-module-design.md` (decisions taken while building)
- Create: `internal/aiproxy/limit_bench_test.go`

- [ ] **Step 1: Benchmark** `BenchmarkTaskBudgetCheck`: one check of a labelled request for a task three levels under a limit with 200 keys in its subtree — `before` runs the statement pair of `exhaustedBudget` as of the merge base, `now` runs `ailimits.Check`. Medians of `-benchtime=2s -count=5` go to the report for the pull request description, with the reruns of `BenchmarkNotificationSend` and `BenchmarkTaskGet*`.
- [ ] **Step 2: Docs**, each statement checked against the code. Run `cd docs && npm run doctor && npm run build`.
- [ ] **Step 3:** `make check` in the background with its output in a file; fix what it reports. Commit `docs: task budgets as AI limits of the core`.

## Decisions of this plan

Recorded in the design under «Решения плана PR 3». Each can be changed before its task starts.

1. **`ai/labels` moves to pull request 4.** Its only caller is the Goal choice in the middle of an iteration (`POST /tools/goal/set`), which stays in the loop until pull request 4; a route with no caller is not built here.
2. **One call replaces the module's whole set of limits** (`PUT ai/limits`), where the design had `PUT` and `DELETE` of one limit. It is the shape of `PUT mail/addresses`: idempotent, repaired by repeating it, and no limit can be left behind by a lost `DELETE`. The core skips a limit that did not change.
3. **The event names the value of the refused request, not only the limit**, and is written for each `(limit, value)` at most once in 10 seconds, not once at the first exhaustion. `HandleBudgetExhausted` pauses or blocks the task whose request was refused, and today it runs on every refusal: a task unblocked by hand while over its limit is blocked again.
4. **Among several exhausted limits the core reports the one with the fewest values.** For limits of a task tree that is the nearest task above the request, as today, without the core knowing what a tree is.
5. **A limit carries the text of the refusal and the scope of the audit event**, so both stay byte-identical.
6. **Usage is read with two routes**: sums over value sets (`POST`, because a subtree can have thousands of keys) and rows by label and agent for `tasks.activity`, which the design did not list.
7. **Spending needed inside a transaction is read before it.**
8. **The event type `ai.limit.exhausted` may be read only by a module that holds `ai.limits`**: its data names task keys and spending.
9. **A module sends only letter kinds it declared or nobody declared** (Task 1). Found after pull request 2: `mail/send` checked the sender but not the kind, so a module could send a `task.question` and get the reply rule and the prompt hint of Tasks on its own letter. It was so before pull request 2 as well.
10. **Left as they are from pull request 2:** a close intent the core keeps refusing has no terminal state (the notification outbox has behaved so since before the modules; both get one policy when Tasks has its own database, pull request 7); the delivery cursor stays one for each module until a second module registers addresses or Tasks becomes a process.
