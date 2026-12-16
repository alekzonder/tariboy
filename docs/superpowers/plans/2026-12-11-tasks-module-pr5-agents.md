# Tasks Module, Pull Request 5: Agents, Goal State and Customer Adoption — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Remove every Tasks-family SQL access to `agents`, `groups` and `iterations` by introducing narrow core projections, Tasks-owned Goal state, snapshot-based task/workflow reads, module removal checks and event-driven customer adoption, without changing operator API or prompt behavior.

**Architecture:** Core serves additive read-only agent/group/iteration projections and one static, revision-guarded Goal projection write. Tasks commits `task_agent_goals` locally and repairs the core projection asynchronously with coalesced retries. All other Tasks reads use immutable snapshots loaded before transactions; iteration event work is preloaded outside the cursor lock. Customer adoption becomes a core event plus an idempotent Tasks follower whose completion gates the publisher and first Goal pass.

**Tech Stack:** Go 1.26, SQLite/WAL with one writer and a read pool, `internal/modproto`, `internal/modkit`, `internal/moduleapi`, `internal/core/modulehost`, `internal/agent`, `internal/tasks`, `internal/taskgoal`, `internal/modules/tasks`, `internal/loop`, `internal/daemon`, `internal/backup`.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` — «Агенты (PR 5)», «Кому доступны новые права и хуки», «Порядок PR», «Проверки» and decisions 94–109. The programme roadmap is `docs/superpowers/plans/2026-12-11-tasks-module-continuation.md`. Do not edit either document.

## Global Constraints

- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` remain byte-identical. No file under `ui/` or `desktop/` changes; there is no operator OpenAPI diff.
- `internal/moduleapi/testdata/openapi.json` is regenerated and only grows: agent fields, group and iteration projections, `PUT agents/{name}/fields/{field}`, `agents.fields`, `agent_fields`, `agent.config_changed`, `agent.remove.check` and `customer.renamed`. The latter three are protocol rules, not new module-API routes.
- `agents.read` is additive only. `agent_fields` is exactly `["current_goal_task_key"]`; `agents.fields`, `agent_fields`, `agent.remove.check` and `customer.renamed` are shipped-only. External declarations fail with `403 permission_denied` naming the field, permission, hook or event.
- Existing operator responses, ordinary refusal text, prompt bytes, Goal-set goldens, prepare goldens, letter senders/kinds and idempotency keys do not change. The one deliberate exception is the registry-derived `task_agent_goals` entry in `agent.rm`'s deleted list: it truthfully reports the mandated `PhaseCore` table and does not change the OpenAPI schema or UI types. Do not regenerate the other goldens.
- No core call occurs in a transaction or while the single writer is held. Module-facing core reads, `taskgoal.Check`, `Preview` and `Candidate` use the read pool. Projection writes happen only after commit and are retried.
- `iteration.prepare(dry_run)` remains no-core-call/no-write. Core supplies `agent_config`; the module never fetches it. `last_goal_delivery_at` is in scope everywhere current Goal state is migrated, projected, backed up or restored.
- The two iteration reads are distinct: recent history is any status, `rowid DESC`, maximum 64; terminal history is only `ended_at <> ''`, `ended_at DESC, id DESC`, maximum 64. One capped list must not implement both.
- Projection retries are conditional on the core-owned Goal configuration revision captured **before** the event drain and never refreshed afterwards. A disable/re-enable increments it, so an old retry cannot resurrect a previous Goal. Re-enabling clears first and selects from current task state. Workflow availability uses the authoritative local `task_agent_goals` key, not this eventually consistent core projection.
- `task_agent_goals` is not a `Legacy` table at this stage. It is a normal `store.AgentTables` entry (`PhaseCore`, `BackupOrder: 5`), so embedded-stage backup/restore carries both fields; lazy `AgentView` seed is only for old archives or missing rows. PR 7 includes it in the Tasks handover.
- Removal keeps the pool FK as defense in depth. `keep` skips the hook; `remove` and `purge` call every provider after the existing `Get` and before runtime/filesystem/deletion work. Purge-leftovers still purges retained history. Refusal is `400 rm_failed`; an unavailable provider is `503 module_unavailable`.
- Core's rename transaction touches only `mail`, `daemon_config` and `module_events`. Tasks changes exactly today's renamed task fields, not other principal-bearing tables. No bootstrap `service_routes`; the temporary daemon-facing discovery seam is marked for PR6a/PR7 replacement.
- Boundary lists only shrink (`-update-boundary`, never `-grow-boundary`). Expected: family imports 23→21, core imports 17 unchanged, SQL 39→19.
- Tests use `t.Parallel()` unless documented otherwise, `testutil.WaitFor` rather than sleeps, short sockets and isolated daemon base/runtime/listeners. Never touch the live daemon or its directories/listener.
- TDD: focused failing tests precede production changes. Complexity limits remain gocyclo 25 and gocognit 65. Product docs are English; do not edit the Russian spec. No version bump, merge commit or attribution trailer. Stage only each task's listed files and use the exact commit message supplied.

## Review Focus

1. **Stale Goal state across retries and restores.** A failed write followed by disable/re-enable, an old archive, or a missing row must not restore an obsolete key or lose delivery cooldown. Tasks 2–4 pin revision rejection, backup/restore, lazy seed and disable→failure→re-enable selection.
2. **History hidden behind newer rows.** More than 64 running rows may follow the last terminal row; latest-terminal must still be correct while failure streak remains insertion-ordered and capped. Tasks 1 and 4 pin both queries and their consumers.
3. **A read becomes a writer wait or a dry-run write.** Core projections must use the read pool and no agent/group/iteration/field call may run under a task transaction or the iteration cursor lock. Tasks 1, 3, 4, 5 and 6 include lock-order and dry-run tests; group/cross-queue visibility is pinned in Task 5.
4. **Removal has more than one stakeholder.** Every provider must be consulted in order for remove/purge; refusal and unavailability must stop before runtime teardown. Keep skips the hook, purge-leftovers keeps its existing no-hook path, and the FK remains. Task 7 owns the matrix.
5. **Rename replay or an unavailable startup follower sends too early.** A repeated event is harmless, an error holds the cursor, expiry causes full adoption resync, and neither publisher nor first Goal pass runs before adoption. Task 8 owns replay, expiry and barrier tests.

## File Structure

| Area | Files and responsibility |
| --- | --- |
| Wire contracts | `internal/modproto/{api,iteration,hooks,consts,manifest}.go`: projections, SDK DTOs, Goal-change event data, permissions, fields, hook/event names. |
| Core projection | `internal/moduleapi/{agents,groups,iterations,fields}.go`, `api.go`: read-only routes and static Goal projection route; `internal/agent/agent.go`, `internal/groups/store.go`: read-pool queries and projection mapping. |
| SDK and manifest | `internal/modkit/client.go`, `internal/core/modulehost/{manifest,manifest_v2,permissions,tokens,host,hooks}.go`: typed clients, identities, validation, core-only rules and multi-provider removal calls. |
| Goal ownership | `internal/store/migrations/0089_goal_config_revision.sql`, `0090_task_agent_goals.sql`, `internal/store/{agent_tables,timefmt}.go`, `internal/taskgoal/{store,projection,reconciler,redelivery}.go`: revision, backfill, backup registration, local state, retry worker and reconciler. |
| Tasks snapshots | `internal/tasks/agent_snapshot.go`, `facade.go`, `model.go`, `repo.go`, actor-taking services and workflow files: immutable agent/group views attached before transactions. |
| Module and lifecycle | `internal/modules/tasks/{module,prepare,goal_set,iteration_events,remove_check,customer_events}.go`, `internal/tasks/{agent_removal,customer}.go`, `internal/loop/{manager,iteration_task}.go`, `internal/daemon/{modules,phases,tasks_module,customer_login,daemon}.go`: hooks, workers, startup ordering and daemon wiring. |
| Backup and boundaries | `internal/backup/*_test.go`, `internal/moduleapi/testdata/openapi.json`, `internal/modules/tasks/testdata/boundary.json`, focused tests and English docs in Tasks 1–9. |

---

### Task 1: Read-only agent, group and iteration projections

**Files:**
- Modify: `internal/modproto/api.go`, `internal/agent/agent.go`, `internal/groups/store.go`, `internal/moduleapi/{api,agents}.go`, `internal/modkit/client.go`, `internal/modules/tasks/module.go`, `internal/moduleapi/moduleapitest/moduleapitest.go`, `internal/daemon/{modules,phases}.go`, `internal/moduleapi/testdata/openapi.json`
- Create: `internal/moduleapi/{groups,iterations}.go`, `internal/agent/module_view_test.go`, `internal/moduleapi/{groups,iterations}_test.go`, `internal/modkit/agent_projection_test.go`
- Test: `internal/moduleapi/api_test.go`, `internal/modkit/client_test.go`, `internal/groups/store_test.go`, `internal/modules/tasks/manifest_test.go`, `internal/moduleapi/moduleapitest` identities, `internal/modules/scripts/fakecore_test.go`, `internal/commands/scripts_module_test.go`

**Interfaces:**
- Produces:

```go
type AgentView struct {
    Name string `json:"name"`
    Enabled bool `json:"enabled"`
    Group string `json:"group"`
    Image string `json:"image"`
    GoalEnabled bool `json:"goal_enabled"`
    GoalWaitCustomerTimeoutS int `json:"goal_wait_customer_timeout_s"`
    GoalDeliveryCooldownS int `json:"goal_delivery_cooldown_s"`
    CurrentGoalTaskKey string `json:"current_goal_task_key"`
    LastGoalDeliveryAt string `json:"last_goal_delivery_at"`
    PolicyHalted bool `json:"policy_halted"` // ErrorReason only
    Halted bool `json:"halted"`        // Agent.HaltReason: policy OR idle
}
type GroupView struct{ Name string `json:"name"` }
type IterationView struct {
    ID string `json:"id"`
    Status string `json:"status"`
    EndedAt string `json:"ended_at"`
}
func (a agent.Agent) ModuleView() modproto.AgentView
func (c *Client) Groups(context.Context) ([]modproto.GroupView, error)
func (c *Client) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error)   // rowid DESC, any status, 64
func (c *Client) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) // ended_at DESC,id DESC, 64
```

Routes are `GET groups`, `GET agents/{name}/iterations` and `GET agents/{name}/iterations/terminal`, all under `agents.read`. `modkit.Core` gains the three client methods above, with every fake core updated rather than hiding history in `AgentView`:

```go
type AgentReader interface {
    ListAgents() ([]modproto.AgentView, error)
    GetAgent(string) (modproto.AgentView, bool, error)
    ListGroups() ([]modproto.GroupView, error)
    RecentIterations(string) ([]modproto.IterationView, error)
    TerminalIterations(string) ([]modproto.IterationView, error)
}
```

Add `groups *groups.Store` to `coreParts` and share it with the existing provisioner. Add `agents.read` to the Tasks manifest and test identity.

- [ ] **Step 1: Write failing projection tests.** Cover all Goal fields; error-only, idle-only, both and ordinary-status halts; sorted stored groups including an empty group; empty `[]` rather than `null`; unknown agent `404`; 65 mixed iterations proving recent `rowid DESC` cap 64; terminal ties proving `ended_at DESC,id DESC`; and 70 running rows after the last terminal row proving terminal history is not hidden by the recent cap.
- [ ] **Step 2: Verify RED.** `go test ./internal/agent ./internal/groups ./internal/moduleapi ./internal/modkit -run 'Projection|AgentView|Groups|IterationHistory|Terminal|Recent' -count=1`; expect missing fields, methods and routes.
- [ ] **Step 3: Implement narrow reads.** Use `Agent.ModuleView` for one halt mapping everywhere. Change module-facing `GetAgent`, stored group listing and both iteration queries to `s.read`; keep existing writer reads untouched. Check agent existence before returning history. Do not expose full `agent.Agent` or `agent.Iteration` records.
- [ ] **Step 4: Prove the read pool and SDK distinction.** With the writer held, `GetAgent`, both group reads and both history routes complete. SDK tests independently show `RecentAgentIterations` returning running rows and `TerminalAgentIterations` excluding them and selecting the correct row behind >64 running rows.
- [ ] **Step 5: Regenerate and verify.** `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi`; inspect additions only. Run `go test ./internal/agent ./internal/groups ./internal/moduleapi ./internal/modkit ./internal/modules/tasks ./internal/daemon -count=1 -p 2`; confirm operator OpenAPI/UI files are unchanged.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
moduleapi: project agents, groups and iteration history

Expose the narrow read-only state Tasks needs while preserving read-pool access and both iteration orderings.
EOF
```

### Task 2: `agent_fields`, `agents.fields` and the static Goal projection route

**Files:**
- Create: `internal/store/migrations/0089_goal_config_revision.sql`, `internal/moduleapi/fields.go`, `internal/moduleapi/fields_test.go`, `internal/agent/goal_revision_test.go`
- Modify: `internal/modproto/{manifest,consts,api}.go`, `internal/core/modulehost/{manifest,manifest_v2,permissions,tokens,host}.go`, `internal/agent/agent.go`, `internal/moduleapi/{api,agents}.go`, `internal/modkit/client.go`, `internal/modules/tasks/module.go`, `internal/moduleapi/moduleapitest/moduleapitest.go`, `internal/daemon/modules.go`, `internal/moduleapi/testdata/openapi.json`
- Test: `internal/core/modulehost/{manifest_v2,permissions,identity}_test.go`, `internal/modkit/client_test.go`, script fake cores, `internal/modules/tasks/manifest_test.go`

**Interfaces:**
- Produces: `PermAgentsFields = "agents.fields"`, `AgentFieldCurrentGoalTaskKey = "current_goal_task_key"`, `Manifest.AgentFields []string`, `Identity.AgentFields []string`, and `AgentView.GoalConfigRevision uint64`.
- `moduleapi.Config.Fields` is an `AgentFieldWriter`; `modkit.Core` gains `ProjectAgentField`. Tasks declares both the permission and `AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey}`:

```go
type AgentFieldWriter interface {
    ProjectAgentField(name, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
}
```
- `PUT agents/{name}/fields/{field}` consumes and returns:

```go
type AgentFieldProjectionRequest struct {
    Value string `json:"value"`
    LastDeliveryAt string `json:"last_delivery_at"`
    GoalConfigRevision uint64 `json:"goal_config_revision"`
}
func (c *Client) ProjectAgentField(ctx context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
```

The route's only switch arm is `current_goal_task_key`; it treats the body as one complete Goal projection and updates both `current_goal_task_key = Value` and `last_goal_delivery_at = LastDeliveryAt` in one static statement. An empty `Value` does not imply any special handling of delivery time: the supplied delivery value is projected verbatim after validation. There is no SQL identifier from the request.

- [ ] **Step 1: Write failing manifest and route tests.** Pin exact Tasks manifest field/permission, duplicate/unknown manifest fields, external `agent_fields` and `agents.fields` refusals, `agents.read`-only `403`, undeclared field `403`, hostile/unknown field `404`, missing agent `404`, malformed time `400`, stale revision `409 projection_conflict`, non-empty value while disabled `409 goal_disabled`, and successful pair projection.
- [ ] **Step 2: Verify RED.** `go test ./internal/core/modulehost ./internal/moduleapi ./internal/agent ./internal/modkit -run 'AgentField|GoalRevision|Projection' -count=1`.
- [ ] **Step 3: Implement revision and guarded write.** Migration adds `agents.goal_config_revision INTEGER NOT NULL DEFAULT 0`. `Update` increments it only when `goal_enabled` changes; disable also clears the projected key as today. The static write requires the presented current revision, permits empty only at that revision, and otherwise preserves existing Goal validation. `LastDeliveryAt` must be empty or canonical store time; the route writes exactly the supplied value rather than deriving it from `Value`.
- [ ] **Step 4: Verify generation and safety.** Tests prove enable and disable each increment once, unrelated updates do not increment, an old revision fails after disable→re-enable, a current empty clear succeeds, both key and delivery time round-trip, and a hostile field cannot alter SQL or another column.
- [ ] **Step 5: Regenerate and verify.** Regenerate module OpenAPI and inspect additive-only output. Run `go test ./internal/core/modulehost ./internal/agent ./internal/moduleapi ./internal/modkit ./internal/modules/tasks ./internal/daemon -count=1 -p 2`; operator snapshot and UI types remain untouched.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
moduleapi: guard Goal projection writes by configuration revision

Let shipped modules repair the current Goal and delivery projection without arbitrary fields or stale writes across Goal generations.
EOF
```

### Task 3: Tasks-owned Goal state and `taskgoal.Store`

**Files:**
- Create: `internal/store/migrations/0090_task_agent_goals.sql`, `internal/store/task_agent_goals_migration_test.go`, `internal/taskgoal/projection.go`, `internal/taskgoal/projection_test.go`, `internal/backup/goal_state_test.go`
- Modify: `internal/store/{agent_tables,timefmt}.go`, `internal/taskgoal/store.go`, `internal/tasks/keys.go`, `internal/modules/tasks/{prepare,goal_set}.go`, `internal/modproto/iteration.go`, `internal/loop/iteration_task.go`, `internal/commands/promptapi.go`, `internal/daemon/{phases,tasks_module}.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/store/agent_tables_test.go`, `internal/store/timefmt_test.go`, `internal/backup/backup_test.go`, `internal/taskgoal/store_test.go`, `internal/tasks/keys_test.go`, `internal/modules/tasks/{prepare,goal_set}_test.go`, `internal/daemon/tasks_goal_set_test.go`

**Interfaces:**
- `task_agent_goals(agent TEXT PRIMARY KEY, current_task_key TEXT NOT NULL DEFAULT '', last_delivery_at TEXT NOT NULL DEFAULT '')` backfills both values from `agents`.
- `AgentTables` gets `{Name:"task_agent_goals", Where:"agent = ?", AgentCol:"agent", OrderBy:"agent", Phase:PhaseCore, BackupOrder:5}`; `timeColumns` registers `last_delivery_at`.
- `taskgoal.Store` methods take `modproto.AgentView` (and `context.Context` where needed), never query `agents`, and enqueue after commit through:

```go
type GoalState struct{ Agent, CurrentTaskKey, LastDeliveryAt string }
type ProjectionSink interface{ Enqueue(agent string) }
type moduleAgentReader interface {
    Agent(context.Context, string) (modproto.AgentView, error)
    Agents(context.Context) ([]modproto.AgentView, error)
}
type ProjectionWorker struct {
    Store *Store
    Agents moduleAgentReader
    Project func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
    Log *slog.Logger
    BeforeSync func(context.Context) error // Task 4: IterationEvents.Drain; nil in isolated Store tests
    // per-agent pending set, buffered wake channel and injected retry clock
}
func (w *ProjectionWorker) Sync(context.Context, string) error
func (w *ProjectionWorker) SyncAll(context.Context) error
func (w *ProjectionWorker) Run(context.Context)

func (s *Store) EnsureGoalState(context.Context, modproto.AgentView) error
func (s *Store) Check(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, error)
func (s *Store) Set(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, error)
func (s *Store) ReconcileAgent(context.Context, modproto.AgentView, time.Time) (Goal, error)
func (s *Store) Current(context.Context, modproto.AgentView, time.Time) (tasks.Task, bool, error)
func (s *Store) Preview(context.Context, modproto.AgentView, time.Time) (tasks.Task, bool, error)
func (s *Store) Candidate(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, bool, error)
func (s *Store) GoalDeliveryAllowed(context.Context, tasks.Mailroom, modproto.AgentView, time.Time) (bool, error)
func (s *Store) MarkGoalDelivered(context.Context, modproto.AgentView, time.Time) error
```

`Sync` first reads the core view and captures its revision, then runs `BeforeSync` when set, aborting and retrying on error, then reads the latest owned pair and calls Task 2 **only with the view/revision captured before the drain**. It never refreshes that revision afterwards: a disable/re-enable that commits after capture makes the guarded PUT fail closed instead of accepting an older Goal under a newer revision. `SyncAll` likewise captures all views before the barrier, then calls `EnsureGoalState(view)` for restored/missing rows and projects only with those captured revisions. `Run` coalesces per agent, retries unreachable after 1s and other failures with a bounded one-minute cadence, and performs an initial `SyncAll`. `GoalSetter.Agents` is the narrow single-agent reader: it loads the view before `Check` and before the focus call, then passes that same snapshot to `Set`.

- [ ] **Step 1: Write failing migration/ownership tests.** Backfill key and delivery timestamp, schema registration and removal phase, time registry, deterministic backup order, renamed restore, and no data loss. An archive containing the new table restores both fields; an older archive lacking it lazily seeds both from `AgentView`; an existing empty Tasks row is never overwritten by a stale projection.
- [ ] **Step 2: Verify RED.** `go test ./internal/store ./internal/backup ./internal/taskgoal ./internal/tasks -run 'Goal|LegacyKeys|TimeColumns|AgentKeyed|BackupTables' -count=1`.
- [ ] **Step 3: Implement migration and local Store.** `Check`, `Preview` and `Candidate` are read-only pool transactions and use a virtual projected row only when missing; writes call `ensureStateTx` to seed missing rows before selection. `Set`, `ReconcileAgent`, `Current` and `MarkGoalDelivered` write only `task_agent_goals`, commit, then `Enqueue`. Disabling Goal clears the key but preserves delivery time. `MigrateLegacyKeys` rewrites `task_agent_goals.current_task_key`, leaves the old core projection for `Sync`, and performs no network.
- [ ] **Step 4: Write retry/dry-run tests and verify RED.** Cover a first projection failure retrying and publishing the latest key and delivery time once, coalescing dropping superseded values, no call before commit, and a stale revision never writing. Assert the core view/revision is read before `BeforeSync` and is not read again afterwards; a config transition between that read and the local Goal read must make the PUT fail with `projection_conflict`. `iteration.prepare` must carry `agent_config` from core's existing `Agent.ModuleView`; dry-run `Preview` makes no core call, write or enqueue. Run `go test ./internal/taskgoal ./internal/modules/tasks ./internal/loop ./internal/commands -run 'Projection|DryRun|GoalSet|Prepare' -count=1`; expect missing worker/snapshot behavior.
- [ ] **Step 4a: Implement projection delivery and snapshots.** The worker performs every field call after the owning transaction; Store never calls core. Core fills `agent_config` for real preparations and prompt previews; GoalSetter uses its one loaded view throughout. Do not regenerate Goal-set or prepare goldens.
- [ ] **Step 5: Verify.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only this task's two stale SQL entries and expecting 23/17/37. Then run `go test ./internal/store ./internal/backup ./internal/tasks ./internal/taskgoal ./internal/modules/tasks ./internal/loop ./internal/commands ./internal/daemon -count=1 -p 2`; `git diff --exit-code -- internal/daemon/testdata/goalset internal/modules/tasks/testdata/prepare internal/commands/testdata/openapi.json ui/src/lib/api-types.generated.ts`.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
taskgoal: own Goal selection and delivery state

Backfill and back up Tasks-owned Goal rows, then repair the core projection after commit with coalesced revision-guarded retries.
EOF
```

### Task 4: Reconciler without `agents` or `iterations` SQL

**Files:**
- Modify: `internal/taskgoal/{reconciler,redelivery,store}.go`, `internal/modproto/iteration.go`, `internal/modules/tasks/iteration_events.go`, `internal/agent/agent.go`, `internal/daemon/{tasks_module,phases,daemon}.go`, `internal/loop/manager.go`, `internal/commands/agents.go`, `internal/registry/registry.go`
- Test: `internal/taskgoal/{reconciler,redelivery}_test.go`, `internal/modules/tasks/iteration_events_test.go`, `internal/agent/agent_test.go`, `internal/loop/manager_test.go`, `internal/daemon/{tasks_iteration_end_test,tasks_goal_set_test}.go`, `internal/commands/agents_test.go`

**Interfaces:**
- `ReconcilerConfig.Agents` is a narrow interface of `Agent`, `Agents`, `RecentAgentIterations`, `TerminalAgentIterations`; `lateCore` forwards them:

```go
type AgentProjection interface {
    Agent(context.Context, string) (modproto.AgentView, error)
    Agents(context.Context) ([]modproto.AgentView, error)
    RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error)
    TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error)
}
```

`Prepare(agent,iterationID)` loads views/history before `Reconciler.mu` and returns immutable work for `reconcileAgent`:

```go
type goalWork struct {
    view modproto.AgentView
    recent, terminal []modproto.IterationView
    iterationID string
}
func (r *Reconciler) Prepare(context.Context, string, string) (goalWork, error)
func (r *Reconciler) Complete(context.Context, goalWork) error
func (s *Store) Reset(context.Context, modproto.AgentView) error // current key only; delivery time stays
```

- `IterationEvents` gains `Prepare func(context.Context, modproto.Event, uint64) (complete func() error, err error)`; the generation is the count of successfully applied events, not the log sequence (other event types create sequence gaps). Preparation and every projection read happen before the existing application lock. After acquiring it, a compare-and-retry check discards the prepared work and prepares again if another Run/Drain advanced that generation; an already-applied event is skipped by cursor as today. The returned completion then runs under the original lock in the existing `End`→completion→cursor-save order, and the generation advances only after the cursor save. Run/Drain locking, the 5-second drain rule, background application and event sequencing stay as PR 4b designed them—there is no new cursor mutex or second event sequencer. Projection writes remain queued.
- Prepare and completion errors preserve the old cursor rule by event type. For `iteration.finished`, the event-only `End` still runs, a Prepare or completion error is logged and the cursor advances exactly as a reconcile failure does today. For an ordinary `agent.changed`, either error is logged and the cursor advances for the one-minute recovery pass. For `agent.config_changed`, either error is returned, the cursor and generation do not advance and `BeforeSync` fails so no projection can pass an unapplied configuration transition. A failed `Reset` or `Reconciler.Complete` is therefore retried and cannot let a worker project an old local Goal under the new revision. The single exception is a deleted agent: a preload that answers `404 not_found` (checked by the `CoreError` status and code, never by message text) is logged and completed as a no-op whose completion succeeds, so the cursor and generation advance and nothing resets — the agent row and its `PhaseCore` Goal row are already deleted. Every other config error still holds.
- A separate shipped-only event `agent.config_changed` carries `{field:"goal_enabled", enabled, goal_config_revision}`. It never carries a task key, and the open `agent.changed` payload remains reason-only. `agent.Store.Update` appends the new event in the same transaction as an actual `goal_enabled` transition and its revision increment; other config changes retain the old payload. There is no independent Goal-event write to lose.

- [ ] **Step 1: Write failing history parity tests and run them.** `latestTerminalIteration` uses terminal row zero even after >64 newer running rows. `FailureStreak` consumes exactly recent 64 `rowid DESC`: running newest suppresses redelivery, `done` resets, `killed`/`failed` skip, failure timestamps parse, and `PolicyHalted` alone suppresses; idle-only `Halted` does not become policy halt. Run `go test ./internal/taskgoal -run 'LatestTerminal|FailureStreak|History' -count=1`; expect the old SQL implementation or missing projection interfaces to fail.
- [ ] **Step 2: Implement projection-based reconcile.** Full scans load `Agents`; single passes load one view and both required histories before `Reconciler.mu`. Remove `agent.Store`, all `agents`/`iterations` SQL and `internal/agent` imports from `taskgoal`. Status comparisons use wire strings/local constants.
- [ ] **Step 3: Write failing lock/dry-run/event tests and run them.** A blocked projection loader proves it runs before the existing application lock, while the 5s drain behavior still returns and background application finishes under the original lock. Force Run and Drain to prepare concurrently and advance the generation between preparation and lock acquisition: stale work is discarded and fully reprepared, an already-applied event is skipped, and sequence numbers with gaps from other event types do not cause a false retry. Pin Prepare and completion error rules: iteration End still applies and advances; ordinary change logs and advances; config change holds cursor, generation and projection after either a loader error or a local `Reset`/`Complete` error, then applies successfully on retry. Dry-run still makes no loader call. The new config event carries only enabled/revision; disable clears before completion, enable resets then selects current tasks, and `agent.changed` stays reason-only. Run `go test ./internal/modules/tasks ./internal/loop ./internal/commands -run 'IterationEvents|GoalConfig|GoalEnabled|DryRun' -count=1`; expect missing preloaded completion and config event data.
- [ ] **Step 4: Implement preloaded completion and atomic Goal config events.** `Prepare` runs before the existing application lock and before `Reconciler.mu`; its returned `func() error` uses only preloaded state, Tasks SQL/mail and projection enqueue under that original lock. Add the generation compare-and-retry around every Run/Drain application; do not compare log sequence with cursor+1. Keep `End` before completion and cursor save after completion, advancing the generation only after that save. Return a config completion error to the caller without saving its cursor; retain PR 4b's log-and-advance behavior for the other two event classes. Preserve Run/Drain concurrency, expiry and background-lifetime semantics exactly. Wire `ProjectionWorker.BeforeSync` to the same guarded iteration drain; a failed drain retries rather than projecting possibly stale Goal state, and because Store only enqueues, this cannot recurse into completion. `agent.Store.Update` opens a transaction, computes the old/new Goal transition, updates revision and appends `agent.config_changed` before one commit; an event-insert failure rolls back the setting/revision change (test it). `registry.GoalConfigControl.RefreshGoalConfig` only wakes the engine and writes no second event; `agentGoalEnabled` uses it for both changed and unchanged values, while other settings retain generic refresh.
- [ ] **Step 5: Prove disable→failure→re-enable.** With A selected, force the old projection write to fail, disable Goal (core key clears/revision rises), retry the stale write, then re-enable with B now the best task. Hold the retry until after re-enable to prove `BeforeSync` applies disable before enable rather than projecting A opportunistically. Ordered events clear A before any send, reject every old-revision write, select B from current tasks and project B with its delivery timestamp; no old key is resurrected.
- [ ] **Step 6: Verify and shrink.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only this task's stale entries and expecting 22/17/34. Then run `go test ./internal/taskgoal ./internal/modules/tasks ./internal/loop ./internal/commands ./internal/daemon -count=1 -p 2`; `go test ./internal/modules/tasks -run 'IterationEvents|Family|CoreImports|SQLAcross' -race -count=1`; goldens stay unchanged.
- [ ] **Step 7: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
taskgoal: reconcile from projected agents and iterations

Preload both history shapes outside the event cursor lock and order Goal generation changes so stale projection retries cannot restore a disabled Goal.
EOF
```

### Task 5: `AgentSnapshot` for ordinary Tasks operations

**Files:**
- Create: `internal/tasks/agent_snapshot.go`, `internal/tasks/agent_snapshot_test.go`
- Modify: `internal/tasks/{facade,model,repo,access,activity,admin,budget,comments,dismiss_waits,service,transfer,tree,workflow,workflow_artifacts,workflow_binding,workflow_requests,workflow_runlog,workflow_runs,workflow_triggers,workflow_view,orphan_waits}.go`, `internal/daemon/{phases,tasks_module}.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/tasks/{admin,comments,cross_queue,access,workflow_binding,orphan_waits}_test.go`, `internal/daemon/phases_test.go`, `internal/modules/tasks/{commands,tools}_test.go`, `internal/commands/tasks_module_test.go`, affected existing Tasks tests

**Interfaces:**
- `AgentSnapshot` holds `map[string]modproto.AgentView` plus a group-name set. Constructors build it from projection slices; `Exists`, `Group`, `View` and sorted `GroupNames` are pure:

```go
func NewAgentSnapshot([]modproto.AgentView, []modproto.GroupView) AgentSnapshot
func (s AgentSnapshot) Exists(name string) bool
func (s AgentSnapshot) Group(name string) string
func (s AgentSnapshot) View(name string) (modproto.AgentView, bool)
func (s AgentSnapshot) GroupNames() []string
func (s AgentSnapshot) WithCurrentGoals(map[string]string) AgentSnapshot // Task 6 overlay
func (s AgentSnapshot) CurrentGoal(name string) string
func (c *core) actor(context.Context, Actor) (Actor, error)
func (c *core) snapshot(context.Context) (AgentSnapshot, error)
```

`Actor` gains an unexported `snapshot *AgentSnapshot`; repository code may read its pure group value but never calls its source:

```go
type agentSnapshotSource interface {
    Agents(context.Context) ([]modproto.AgentView, error)
    Groups(context.Context) ([]modproto.GroupView, error)
}
```

`core.agentSource` loads `Agents` and `Groups` once per required operation. `core.actor(ctx,actor)` replaces `validateActor` at the same validation point, attaches a snapshot to agent actors before any transaction and leaves customer actors full-access without an unnecessary fetch. Explicit snapshot consumers load it themselves before `BeginTx`. `WithCurrentGoals` is used only by workflow availability in Task 6: a row present in `task_agent_goals` overrides the possibly stale core Goal projection (including an intentionally empty key); a missing row falls back to `AgentView` for old restores before lazy seeding. Ordinary visibility never consults Goal state.

- [ ] **Step 1: Write failing snapshot tests.** `Principals` returns sorted agents and the union of agent groups and stored empty groups; deleted/unknown mentions are plain text and an explicit unknown ask is `principal_not_found`; pool rebind reports `agent_not_found`; a group grants write only to members; and group/cross-queue cases keep read-only ancestor context without granting cross-queue write.
- [ ] **Step 2: Verify RED and implement pure visibility.** Run `go test ./internal/tasks ./internal/daemon -run 'Snapshot|Principals|Mentions|CrossQueue|Pool|Orphan' -count=1`; expect remaining core-table reads or missing snapshot types. Replace the `agents` subquery in `visibleCTE` with the actor's snapshotted group (`''` matches nothing), preserving every other CTE branch and argument order semantics. Replace mention and pool existence SQL with pure snapshot lookups. `Principals` unions, deduplicates and sorts exactly as before.
- [ ] **Step 3: Enforce load ordering.** Change every current `validateActor` call site to `core.actor`; eagerly load snapshots in `Principals`, `AddComment`, `RebindAgentPool`, `ReassignWorkflow` and other explicit consumers before opening a write transaction. No source method is called from repository SQL helpers. Tests record load-before-`BEGIN` and prove a held writer does not block the read-pool snapshot route.
- [ ] **Step 4: Startup orphan waits.** Change `CloseOrphanWaits` to accept an explicit snapshot. `buildTasks` constructs it directly from `coreParts.agents/groups` before the module API exists—no temporary network service—and closes invalid/missing principals while preserving registered agents and the customer. A daemon test proves startup before module API performs zero core calls.
- [ ] **Step 5: Verify.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only this task's stale entries and expecting 22/17/29. Then run `go test ./internal/tasks ./internal/modules/tasks ./internal/commands ./internal/daemon -count=1 -p 2`; `make tariboy-tasks-e2e`.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
tasks: read principals and visibility from agent snapshots

Load agent and group projections before transactions for principals, mentions, pools, visibility and startup orphan cleanup.
EOF
```

### Task 6: Workflow availability without `agents`

**Files:**
- Modify: `internal/tasks/{workflow_dispatch,workflow_reassign,workflow_stall}.go`, `internal/daemon/phases.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/tasks/{workflow_dispatch,workflow_reassign,workflow_stall,workflow_sticky,workflow_engine}_test.go`, `internal/daemon/tasks_iteration_end_test.go`

**Interfaces:**
- `unavailableCause(snapshot, poolMembers, name) string` returns exactly `deleted`, `disabled`, `bare`, `halted` or `left_pool`, using `Halted` (policy or idle), never `PolicyHalted`. Pool membership still comes from Tasks tables; Goal settings/current key are not availability causes:

```go
type poolKey struct{ Queue, Name string }
type poolMembership map[poolKey]map[string]bool
func unavailableCause(AgentSnapshot, poolMembership, poolKey, string) string
func (s *WorkflowEngine) snapshot(context.Context) (AgentSnapshot, error)
```

`poolMembership` is built from the existing pool/member queries in each pass. A missing agent view wins `deleted` before all other causes; then come disabled, any halt, bare and missing current membership, in the same priority as today's SQL `CASE`.

- `DispatchPending`, `CheckHolders` and `ReassignWorkflow` load one snapshot before their pass/transaction and pass it to pure eligibility checks. `freeMembersTx` and `checkHolder` continue to receive their open task transaction for Tasks rows only. `WorkflowEngine.snapshot` also reads `task_agent_goals` locally before the transaction and applies `WithCurrentGoals`: availability always uses the authoritative Tasks-owned current key, never the eventually consistent `AgentView.CurrentGoalTaskKey`. A missing local row falls back to the view only for an old restore awaiting its lazy seed.

- [ ] **Step 1: Write and run the failing availability matrix.** Cover deleted, disabled, bare, policy-halt, idle-halt and left-pool with exact existing causes/messages. Also prove Goal disabled or another current Goal makes a member non-free without becoming `agent_unavailable`, an ordinary status line is not a halt, and sticky holder behavior is unchanged. Give the core projection a deliberately opposite stale key from `task_agent_goals` in both directions and prove the local authoritative key wins. Run `go test ./internal/tasks -run 'Availability|Holder|Reassign|Dispatch' -count=1`; expect the old agents SQL or missing snapshot eligibility to fail.
- [ ] **Step 2: Implement dispatch from snapshots.** Remove the agents joins and `internal/agent` imports. SQL reads only pools/members/holders/tasks; Go filters availability, Goal enabled/current key and other assigned unblocked work in the existing order. Previous holder, released holder, least-recent dispatch and busy-map behavior stay identical.
- [ ] **Step 3: Implement holder and reassign checks.** `unavailableHolderTasks` selects candidate Tasks rows without core tables, then applies the snapshot cause. `checkHolder` preserves `unavailable_since` clearing/grace/pause behavior; reassign preserves `agent_unavailable` status, code, data and text. Snapshot loading precedes every transaction.
- [ ] **Step 4: Verify.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only this task's stale entries and expecting 21/17/26. Then run `go test ./internal/tasks ./internal/taskgoal ./internal/daemon -count=1 -p 2`; `make workflow-e2e`; verify no non-test Tasks file imports `internal/agent`.
- [ ] **Step 5: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
tasks: evaluate workflow availability from snapshots

Preserve every dispatch and holder-unavailability cause while removing direct agent SQL and distinguishing any halt from policy halt.
EOF
```

### Task 7: Multi-provider `agent.remove.check`

**Files:**
- Create: `internal/modproto/remove_check.go`, `internal/modules/tasks/remove_check.go`, `internal/modules/tasks/remove_check_test.go`, `internal/tasks/agent_removal.go`, `internal/tasks/agent_removal_test.go`, `internal/core/modulehost/remove_check_test.go`
- Modify: `internal/modproto/{consts,hooks}.go`, `internal/core/modulehost/{manifest_v2,permissions,hooks,modules}.go`, `internal/modules/tasks/module.go`, `internal/loop/manager.go`, `internal/daemon/phases.go`, `internal/commands/agents.go`, `internal/agent/agent.go`, `internal/modules/tasks/testdata/boundary.json`
- Delete: `internal/agent/pool_memberships_test.go` after moving its cases to Tasks
- Test: `internal/core/modulehost/{hooks,permissions}_test.go`, `internal/loop/{manager_test,remove_modes_test}.go`, `internal/commands/agent_rm_test.go`, `internal/modules/tasks/manifest_test.go`

**Interfaces:**
- `HookAgentRemoveCheck = "agent.remove.check"` with exact DTOs:

```go
type AgentRemoveCheckRequest struct {
    Agent string `json:"agent"`
    Mode string `json:"mode"` // remove or purge; keep is not sent by core
}
type AgentRemoveCheckResponse struct {
    Allow bool `json:"allow"`
    Message string `json:"message"`
}
```

- `Host.CheckAgentRemoval(ctx,agent,mode) (modproto.AgentRemoveCheckResponse,error)` enumerates `Modules()` in name order, including embedded providers, and calls **every** enabled provider declaring the hook before mapping an outcome. Any down/unreachable provider yields `api.UserError{Status:503, Code:modproto.CodeModuleUnavailable, Msg:"module <name> is unavailable"}`; otherwise the first refusal by provider order is returned. Any refusal or error stops the actual removal, never the remaining read-only checks.
- `ManagerConfig.RemoveCheck` receives the host method. Tasks implements the checker from its own sorted pool query and returns today's exact message.

- [ ] **Step 1: Write and run failing protocol and refusal tests.** External hook declaration is `403 permission_denied`; three shipped providers are all called in module-name order even after one refuses, the first refusal is returned when all answer, and any down provider takes precedence as 503. Tasks returns `allow:true` without memberships and the exact queue/pool message otherwise. Run `go test ./internal/core/modulehost ./internal/tasks ./internal/modules/tasks -run 'RemoveCheck|AgentRemoval' -count=1`; expect unknown hook/interfaces and the old direct pool check.
- [ ] **Step 2: Implement host and Tasks checker.** Do not add this hook to `singleProviderHooks`. Keep embedded providers visible even when down so they fail closed. Move `PoolMemberships` SQL/type into Tasks; delete the core agent version. Keep `ON DELETE RESTRICT` and add a direct store test proving the FK remains.
- [ ] **Step 3: Write and run the failing Manager/API matrix, then wire.** `remove` and `purge` check after the existing `Get` and before `runtimes.remove`; `keep` makes no call. Purge-leftovers after `ErrNotFound` makes no hook call and follows exactly the existing leftover discovery/deletion path. A normal refusal leaves a running agent/runtime/workdir intact and is `400 rm_failed`; a down module is `503 module_unavailable`; no leftovers returns the old not-found error. Run `go test ./internal/loop ./internal/commands -run 'Remove|AgentRm|RemoveCheck' -count=1`; verify the new cases fail before changing `Manager.Remove`.
- [ ] **Step 4: Preserve error mapping and lock order.** Return `api.UserError` unchanged from `agent.rm` when present, otherwise wrap with `Code:"rm_failed"` and default status 400 as today. Hook calls occur before `runtimes.remove` and never inside a database transaction; the existing lifecycle-gate acquisition/release order otherwise stays unchanged.
- [ ] **Step 5: Verify.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only the two `internal/agent` pool SQL entries and expecting 21/17/24. Then run `go test ./internal/core/modulehost ./internal/tasks ./internal/modules/tasks ./internal/loop ./internal/commands ./internal/agent ./internal/daemon -count=1 -p 2`; `make e2e`.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
modules: check agent removal through module hooks

Consult every removal provider before teardown while preserving keep, purge-leftovers, refusal responses and the pool foreign key.
EOF
```

### Task 8: `customer.renamed` and adoption startup barrier

**Files:**
- Create: `internal/tasks/customer.go`, `internal/tasks/customer_test.go`, `internal/modules/tasks/customer_events.go`, `internal/modules/tasks/customer_events_test.go`, `internal/daemon/customer_adoption_test.go`
- Modify: `internal/modproto/{consts,iteration}.go`, `internal/core/modulehost/{manifest_v2,permissions}.go`, `internal/modules/tasks/module.go`, `internal/moduleapi/moduleapitest/moduleapitest.go`, `internal/taskgoal/reconciler.go`, `internal/tasknotify/publisher.go`, `internal/daemon/{customer_login,phases,tasks_module,daemon}.go`, `internal/modules/tasks/testdata/boundary.json`
- Test: `internal/daemon/customer_login_test.go`, `internal/core/modulehost/permissions_test.go`, `internal/modules/tasks/manifest_test.go`, `internal/daemon/phases_test.go`, `internal/taskgoal/reconciler_test.go`, `internal/tasknotify/publisher_test.go`, `internal/daemon/tasks_iteration_end_test.go`

**Interfaces:**
- `EventCustomerRenamed = "customer.renamed"`; data `{previous,current}` contains full `user:<login>` principals. Tasks declares the event; external declaration is `403 permission_denied`:

```go
type CustomerRenamed struct {
    Previous string `json:"previous"`
    Current string `json:"current"`
}
type CustomerEvents struct {
    Core modkit.Core
    Cursor EventCursor
    Apply func(context.Context, string, string) error // previous, current
    Resync func(context.Context) error
    Log *slog.Logger
}
func (p *CustomerEvents) Run(context.Context) error
func (p *CustomerEvents) Adopted() <-chan struct{}
```

- Temporary, clearly commented for PR6a/PR7 replacement: `tasks.DiscoverCustomerPrincipals(ctx,db,current,account)` returns distinct `tasks.customer` values plus the account principal, excluding current. It is used only at bootstrap—no `service_routes`:

```go
func DiscoverCustomerPrincipals(context.Context, *sql.DB, string, string) ([]string, error)
```
- `CustomerEvents` uses cursor `customer`, `Apply(previous,current)`, `Resync`, and an `Adopted()` channel closed only after the initial drain/resync reaches an empty read on **every** startup. The initial cursor load retries with the same backoff as the initial drain until it succeeds or the follower's context ends, so one load failure never ends `Run` with the barrier permanently closed. Apply errors stop cursor advancement and retry. This covers a restart after config committed the new login but before Tasks applied its already-logged event; `resolveCustomerLogin` keeps its existing `(string,error)` signature.

- [ ] **Step 1: Write and run failing core transaction tests.** First-run discovery includes distinct task customers and account principal; the core transaction updates only mail sender/recipient, config and one event per previous principal, in deterministic order. A second resolve writes no event. No task table is read or written by `customer_login.go` itself; discovery runs before the core write transaction. Run `go test ./internal/daemon ./internal/tasks -run 'Customer|Rename|Adopt' -count=1`; expect old in-transaction task rewrites and missing event data.
- [ ] **Step 2: Implement core event and Tasks apply.** Core no longer calls `adoptCustomerPrincipal` for task tables. Tasks `Apply` updates exactly `tasks.customer/author/assignee`, `task_waiting_for.expected_principal/requesting_principal`, `task_comments.author`, `task_events.actor`, and unpublished `task_notification_outbox.channel`; no other principal-bearing table changes. Replay is idempotent and cursor saves only after successful apply.
- [ ] **Step 3: Write and run failing follower tests.** An apply error leaves cursor and barrier unmoved and retries; replay does not duplicate effects; expired cursor invokes one full discovery/adoption resync before following `first_seq-1`; a second error again holds the cursor. A no-op/current-only resync changes nothing. Run `go test ./internal/modules/tasks ./internal/tasks -run 'CustomerEvents|CustomerRename|Adoption' -count=1`; expect missing follower/cursor behavior.
- [ ] **Step 4: Implement follower and startup barrier.** `startWorkers` starts the customer follower. `Publisher.SetAdoptionBarrier` makes `Flush` itself wait on `Adopted()` or shutdown (therefore direct flushes are covered too), and `taskgoal.ReconcilerConfig` gains the same read-only channel with `Reconcile` waiting at its entry, so `Run`, signals and inline iteration-completion sends cannot bypass it. Add test-only `beforeCustomerEvents` and named `beforeTaskWorker` hooks. Startup before module API proves neither publisher nor any Goal path starts/sends while the follower is held; after release, all task fields are renamed before either begins. Include a restart where `customer_login` is already persisted but an earlier `customer.renamed` remains unapplied: the barrier must stay closed until that event and the first empty read finish.
- [ ] **Step 5: Verify.** First run `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`, removing only the five `customer_login.go` task SQL entries and expecting 21/17/19. Then run `go test ./internal/tasks ./internal/modules/tasks ./internal/core/modulehost ./internal/daemon -count=1 -p 2`; `go test ./internal/modules/tasks -run CustomerEvents -race -count=3`; `make tariboy-tasks-e2e`.
- [ ] **Step 6: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
tasks: apply customer renames from core events

Keep core adoption to mail and config, replay exactly the existing task rewrites, and gate publisher and Goal delivery on adoption.
EOF
```

### Task 9: Cleanup, boundary proof and documentation

**Files:**
- Modify: `internal/modules/tasks/testdata/boundary.json`, `docs/docs/architecture/{modules,state-model,iteration-loop,messaging}.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx`
- Modify only if a removed crossing remains: the owning production/test file from Tasks 1–8; do not touch the Russian spec or roadmap.

- [ ] **Step 1: Mechanical cleanup and contract proof.** `rg -n 'internal/agent' internal/taskgoal internal/tasks --glob '*.go' --glob '!**/*_test.go'` finds no import; `rg -n '\b(agents|groups|iterations|daemon_config)\b' internal/taskgoal internal/tasks --glob '*.go' --glob '!**/*_test.go'` is reviewed for prose only. Boundary test reports exactly 21 family imports, 17 core imports and 19 SQL crossings; no new exception was added.
- [ ] **Step 2: Document current behavior.** English docs cover projection fields and read pool, distinct iteration queries, revision-guarded pair projection/retry, Goal backup/restore and lazy seed, dry-run snapshot, snapshot visibility and availability, multi-provider removal/errors, shipped-only rules, exact rename fields/cursor recovery/startup barrier, and the temporary discovery seam's PR6a/PR7 replacement. Update development boundary counts to 21/17/19; do not claim the module process/database move happened.
- [ ] **Step 3: Full focused verification.** `go test ./internal/agent ./internal/groups ./internal/modproto ./internal/modkit ./internal/moduleapi ./internal/core/modulehost ./internal/store ./internal/backup ./internal/tasks ./internal/taskgoal ./internal/modules/tasks ./internal/loop ./internal/commands ./internal/daemon -count=1 -p 2`; `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1`; `cd docs && npm run doctor && npm run build`.
- [ ] **Step 4: Integration and final diff checks.** Run `make tariboy-tasks-e2e`, `make workflow-e2e`, `make e2e` sequentially, then `make check` in the background. Run `git diff --check`; inspect the complete diff; verify operator OpenAPI, generated UI types and all Goal-set/prepare goldens are unchanged and no version file changed.
- [ ] **Step 5: Commit.** Stage only this task's files, then:

```bash
git commit -F <<'EOF'
tasks, docs: close the agent projection boundary

Record the Goal, removal and customer-adoption contracts and finish with the 21/17/19 boundary and unchanged operator and prompt contracts.
EOF
```
