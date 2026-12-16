# Tasks Module, Pull Request 4b: Iteration End, Goal Wake-ups and Goal Selection — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The iteration loop stops calling Native Tasks after an iteration ends, on agent lifecycle changes and for `/tools/goal/set`: the core writes two events, serves one new module API route, and the tasks module does the rest. After this pull request `internal/loop` imports no package of the Tasks family.

**Architecture:** The terminal write of an iteration and the event `iteration.finished` (agent, iteration, focus key, prepared-at, finished-at, status) commit in one transaction of the agent store. The five manager operations that wake the Goal reconciler today write the event `agent.changed` instead. The tasks module reads both with one reader over one cursor; it applies an iteration's end exactly as the loop's direct calls do today (record the end, then reconcile the Goal, then wake the workflow dispatcher), and before it answers `mail.tidy` or `iteration.prepare` it drains the event log to an empty read. The core calls `mail.tidy` before it reads an agent's open letters for an iteration, as it already does before it counts them for a wake, so the next iteration of an agent always sees the previous end applied, in the letters too. `POST /tools/goal/set` becomes an agent route of the module; it sets the lease labels and the focus key of the running iteration through a new module API route, `POST iterations/focus`.

**Tech Stack:** Go, SQLite (one write connection), `internal/agent`, `internal/loop`, `internal/modevents`, `internal/modproto`, `internal/modkit`, `internal/moduleapi`, `internal/core/modulehost`, `internal/gateway`, `internal/agentapi`, `internal/imagecontract`, `internal/modules/tasks`, `internal/taskgoal`, `internal/tasks`, `internal/daemon`.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` — sections «Ограничения», «Что меняется в поведении», «Итерация и промпт (PR 4a и 4b)», «Кому доступны новые права и хуки», «Решения плана PR 4» (items 23–26, 29) and «Решения плана PR 4b» (items 50–63). Item 56 (the order of the Goal selection) was confirmed by the customer; Task 5 implements it.

## Global Constraints

- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` do not change by a byte. No file under `ui/` or `desktop/` changes.
- `internal/moduleapi/testdata/openapi.json` only grows: one route, `POST iterations/focus`, and its two schemas (`-update-module-openapi`). Nothing in it is removed or changed.
- What Tasks does when an iteration ends is what it does today for the same data, in the same order: the end is recorded (notices about the focus key created before the end are closed through the core, unsent notifications about it are marked, an idle iteration is counted on the workflow visit and the task is paused at its limit; a `harness_error` end closes only the Goal letter and counts nothing), then the Goal is reconciled for that agent with the iteration id, then the workflow dispatcher is woken. A terminal iteration without a focus key records nothing and still reconciles.
- One end is applied once. An event delivered twice counts one idle iteration.
- The next iteration of an agent is prepared after the previous end was applied: the open letters the core sends to `iteration.prepare` are read after the module applied every `iteration.finished` event that was in the log (so a Goal letter the end closed is not in the list, and one the reconcile sent is), unless the read of the log failed (design items 55 and 63).
- `POST /tools/goal/set`: the request body, every answer (status, code, message, result fields) and the effects (the stored Goal, the lease labels, the focus key the instant-mail filter and the iteration's end use) are what they are today for the same data. They are pinned by golden files written from the old handler in Task 5 before it is removed; those files never change afterwards. New on purpose: `503 module_unavailable` when the module does not answer.
- Neither side calls across the boundary while it holds a database transaction or the write connection.
- `iteration.finished` and the permission `iteration.focus` are for modules shipped with tariboy: an external module that declares either is refused at install with `403 permission_denied` naming it. `agent.changed` is open to any module, as `agent.created` is.
- `internal/modules/tasks/testdata/boundary.json` only shrinks (`-update-boundary`; never `-grow-boundary`). Expected after this pull request: core imports 18 → 17 (`internal/loop -> internal/tasks` goes); family imports 23; SQL 39 plus nothing (the new column is on a table of the module, written by `internal/tasks`).
- Out of scope, do not touch: the SQL of `internal/taskgoal` on `agents` and `iterations` (pull request 5), the Goal settings commands, the instant-mail filter's rule, `wakeForOtherTasks`, the prompt and the hooks of pull request 4a, the budget follower.
- Tests: `t.Parallel()` unless a comment says why not; `testutil.WaitFor` instead of sleeps; sockets under `testutil.ShortDir(t)`; every test daemon has its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and no shared listener. Never run anything against the live `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`.
- TDD: a failing test before each behaviour change. Complexity gates: gocyclo 25, gocognit 65.
- Commits: message `area: what changed` with a body that says why, written to a file and passed with `git commit -F`. No `Co-Authored-By`, `Signed-off-by` or "Generated with" line. No version bump. The branch stays linear.
- Product documentation is in English; the design is in Russian. Do not edit the OpenAPI snapshots or the generated UI types by hand.

## Review Focus

1. **An end delivered twice.** The daemon stops after the module applied an `iteration.finished` event and before it saved the cursor; after the restart the event is read again. Expected: the visit's idle count rose by one, not two; the task is not paused one iteration early; the Goal letter is not sent twice (its idempotency key carries the iteration id). Tests in Task 2.
2. **The next iteration starts before the reader got to the end.** The engine starts the next iteration of the agent at once; the background reader has not run. Expected: the preparation's `mail.tidy` call drains the log before the core reads the letters, so a workflow task that reached its idle limit with the previous iteration is paused and is not this iteration's Goal, the Goal letter of the previous iteration is closed and is not among the letters sent to `iteration.prepare`, and the choice between the Goal and a letter about another task is the one today's synchronous order gives. Test in Task 3 with the background reader held.
3. **The daemon stops between the terminal write and the handling, and the first preparation after the start cannot read the log.** Expected: the event is in the log after the restart and is applied by the reader (today the end is lost); a preparation that runs before the module API listens logs the failed drain at Debug and starts the iteration. Tests in Task 3.
4. **Goal selection that cannot complete.** The running iteration's lease already carries labels; or there is no live lease; or the Goal transaction fails after the labels were set; or the undo itself fails. Expected: the agent gets the same error as today; the lease labels, the focus key and the stored Goal are what they were before the call; a failed undo is logged at Warn with the agent, the iteration and the task. Tests in Tasks 4 and 5.
5. **The log moved past the reader.** The events the cursor points at were pruned. Expected: the reader resumes from the first kept event, runs one full Goal reconcile, logs one Warn, and does not loop on the error; a drain that meets the expired cursor returns the error and the preparation goes on. Test in Task 2.

## File Structure

| File | Responsibility |
| --- | --- |
| `internal/modproto/consts.go`, `internal/modproto/iteration.go` | Event names `iteration.finished`, `agent.changed` and their data; permission `iteration.focus`; request and answer of `iterations/focus`. |
| `internal/agent/agent.go` | `FinalizeRunningIteration` and a terminal `CreateIteration` write the event in their transaction; `AppendChanged`. |
| `internal/loop/manager.go`, `internal/loop/engine.go` | Pass the focus to the terminal write; write `agent.changed`; `SetIterationFocus` / `ClearIterationFocus` for the module API. Lose every Tasks callback. |
| `internal/core/modulehost/manifest_v2.go`, `internal/core/modulehost/permissions.go` | The new events and permission; shipped-only rules. |
| `internal/moduleapi/focus.go` (new), `internal/moduleapi/api.go` | Route `POST iterations/focus`. |
| `internal/modkit/client.go` | `(*Client).SetIterationFocus`. |
| `internal/store/migrations/0088_task_idle_last_iteration.sql` (new) | Column `task_status_visits.idle_last_iteration`. |
| `internal/tasks/workflow_stall.go` | The idle count skips an iteration it counted last. |
| `internal/modules/tasks/iteration_events.go` (new) | `IterationEvents`: the reader of the two events, `Drain`, `Run`. |
| `internal/modules/tasks/goal_set.go` (new) | `GoalSetter`: the agent route `POST /tools/goal/set`. |
| `internal/modules/tasks/prepare.go` | `Preparer.Drain` called before `Tidy` and before a real preparation. |
| `internal/loop/iteration_task.go` | The preparation calls `mail.tidy` before it reads the open letters. |
| `internal/taskgoal/store.go` | `Check` (validation without a write), `Set` without the callback. |
| `internal/imagecontract/contract.go`, `internal/agentapi/agentapi.go`, `internal/loop/tools_facade.go`, `internal/loop/task_attribution.go` (deleted) | The capability `goal` is routed to the module; the core's route and its code go. |
| `internal/daemon/phases.go`, `internal/daemon/tasks_module.go` | Wiring. |
| `internal/daemon/tasks_goal_set_test.go`, `internal/daemon/testdata/goalset/` (new) | Golden answers of `/tools/goal/set`, recorded from the core's handler, compared against the module's. |
| `docs/docs/…`, the design | Task 6. |

---

### Task 1: The core writes `iteration.finished` and `agent.changed`

Nobody reads the events yet; the loop's direct calls into Tasks stay until Task 3.

**Files:**
- Modify: `internal/modproto/consts.go`, `internal/modproto/iteration.go`, `internal/core/modulehost/manifest_v2.go` (`knownEvents`), `internal/core/modulehost/permissions.go`, `internal/agent/agent.go`, `internal/loop/engine.go`, `internal/loop/manager.go`
- Test: `internal/agent/iteration_events_test.go` (new), `internal/core/modulehost/permissions_test.go`, `internal/loop/iteration_end_test.go`, `internal/loop/manager_test.go`
- Docs: `docs/docs/architecture/modules.mdx` (the events table), `docs/docs/security-controls.mdx`

**Interfaces:**
- Consumes: `modevents.AppendTx(tx, typ, agent, data, at)`; the agent store's `appended()` notify hook; `Manager.goals` (the focus memory of pull request 4a: `iterationGoal{iterationID, key, readAt}`).
- Produces:

```go
// internal/modproto
const (
	EventIterationFinished = "iteration.finished" // shipped modules only
	EventAgentChanged      = "agent.changed"
)

// IterationFinished is the data of an iteration.finished event; the event's
// agent field names the agent.
type IterationFinished struct {
	Iteration  string `json:"iteration"`
	FocusKey   string `json:"focus_key"`             // "" when the iteration had no focus or the core lost it in a restart
	PreparedAt string `json:"prepared_at,omitempty"` // RFC 3339 with nanoseconds, UTC; the moment sent as At to iteration.prepare
	FinishedAt string `json:"finished_at"`           // the row's ended_at, in the stored time format
	Status     string `json:"status"`                // the row's terminal status
}

// AgentChanged is the data of an agent.changed event.
type AgentChanged struct {
	Reason string `json:"reason"` // start, stop, config, restart, image
}

// internal/agent
type IterationEnd struct {
	FocusKey   string
	PreparedAt time.Time
}
func (s *Store) FinalizeRunningIteration(it Iteration, end IterationEnd) (bool, error)
func (s *Store) AppendChanged(name, reason string) error
```

- [ ] **Step 1: Failing tests of the agent store.** `FinalizeRunningIteration` of a running row writes exactly one `iteration.finished` event whose agent, iteration, focus key, prepared-at, finished-at (equal to the row's `ended_at`) and status match, and calls the event hook once; a second call for the same row (the row is no longer `running`) returns `false` and writes no event; a failing event insert leaves the row `running` (one transaction — inject with a trigger on `module_events` that raises). `CreateIteration` with status `running` writes no event; with a terminal status it writes one with an empty focus key and `finished_at` equal to `EndedAt`. `AppendChanged("alice", "stop")` writes one `agent.changed` event with that reason and calls the hook.
- [ ] **Step 2: Run them; expect compile errors and failures.** `go test ./internal/agent -run 'IterationEvent|AppendChanged' -count=1`
- [ ] **Step 3: Implement in `internal/agent/agent.go`.** `FinalizeRunningIteration` opens a transaction, runs today's `UPDATE … WHERE status='running'`, appends the event only when a row changed, commits, then calls `appended()`. A zero `PreparedAt` gives an empty `prepared_at`.
- [ ] **Step 4: Failing tests of the manifest rules.** An external module that declares the event `iteration.finished` is refused with `403 permission_denied` and the text `event iteration.finished`; a bundled one is accepted; `agent.changed` is accepted from an external module.
- [ ] **Step 5: Implement** `knownEvents` and the case in `CheckPermissions`; extend its comment.
- [ ] **Step 6: Failing tests of the loop.** With a manager over a real agent store and event log: an iteration prepared with focus key `K` at moment `T` and finished `done` leaves one event `{focus_key: K, prepared_at: T, status: done}`; a focus recorded mid-iteration by `noteSelectedGoal` is the one in the event; a runner error gives `status: harness_error` with the focus key; an adopted iteration finalised by the manager (`recordAdopted`, `recordStaleAdoption`, the stale-shim kill) gives an event with the key the memory holds for that iteration id, or empty; `failManualCollision` gives an event with status `failed` and no key. `Start`, `Stop`, `RefreshLoopConfig`, `Restart` and a reprovision each write one `agent.changed` with reasons `start`, `stop`, `config`, `restart`, `image`. In this task the existing calls of `RecordIterationEnd`, `IterationCompleted` and `GoalSignal` still happen, with unchanged arguments: keep the existing tests green.
- [ ] **Step 7: Implement in the loop.** The manager reads the focus of `(agent, iteration)` from its memory without removing it and passes it to every `FinalizeRunningIteration` (`finalizeIteration`, and the engine's two calls through a function the manager installs next to `SetIterationCompleted`). `recordIterationEnd` keeps removing the entry afterwards. Next to each `signalGoals()` the manager calls `Store.AppendChanged(name, reason)`; an error is logged at Warn and the operation goes on. Update the `iterationStore` test seam's signature.
- [ ] **Step 8: Documentation.** In `modules.mdx` add both events to the events table with their data and who may declare them; in `security-controls.mdx` add `iteration.finished` to the shipped-only list with the reason (it carries the focus key).
- [ ] **Step 9: Verify.** `go test ./internal/agent ./internal/loop ./internal/core/modulehost ./internal/moduleapi ./internal/modevents -count=1 -p 2`; `make backend-check` in the background.
- [ ] **Step 10: Commit** `agent, loop, modules: the events iteration.finished and agent.changed`.

### Task 2: The module applies the events (not wired yet)

**Files:**
- Create: `internal/store/migrations/0088_task_idle_last_iteration.sql`, `internal/modules/tasks/iteration_events.go`, `internal/modules/tasks/iteration_events_test.go`
- Modify: `internal/tasks/workflow_stall.go` (`countIdleIteration`), `internal/tasks/workflow_stall_test.go`
- Docs: none (Task 6)

**Interfaces:**
- Consumes: `modproto.IterationFinished`, `modproto.AgentChanged` (Task 1); `modkit.Core.Events(ctx, after, types, wait)`; `modkit.FollowEvents`; `tasks.(*Service).EventCursor(name)` / `SaveEventCursor(name, seq)`; `tasks.IterationEnd{Agent, IterationID, GoalTaskKey, StartedAt, FinishedAt, HarnessError}`; `tasks.(*WorkflowEngine).RecordIterationEnd`.
- Produces:

```go
// internal/modules/tasks
type IterationEvents struct {
	Core   modkit.Core
	Cursor EventCursor // EventCursor(name) (int64, error); SaveEventCursor(name string, seq int64) error
	// End records one iteration's end (tasks.Service.RecordIterationEnd).
	End func(context.Context, tasks.IterationEnd) error
	// Completed runs after End for every finished iteration: the Goal
	// reconcile of that agent, then the workflow dispatcher's wake.
	Completed func(agent, iterationID string)
	// Changed runs for an agent.changed event: the Goal reconciler's
	// signal, then the workflow dispatcher's wake.
	Changed func()
	// Resync runs after an expired cursor: one full Goal pass.
	Resync func()
	Log    *slog.Logger
}
// Drain applies every event in the log after the cursor and returns after an
// empty read. It returns the error of a read; an error of End is logged.
func (p *IterationEvents) Drain(ctx context.Context) error
// Run follows the log until ctx ends.
func (p *IterationEvents) Run(ctx context.Context) error
```

Cursor name `iteration`; event types `iteration.finished`, `agent.changed`.

- [ ] **Step 1: Failing test of the idle count.** In `internal/tasks`: `RecordIterationEnd` twice with the same `IterationID` on a workflow task counts one idle iteration and, at the limit, pauses once; with two different ids it counts two (today's behaviour, keep the existing tests). A migration test: a store migrated from `0087` has `idle_last_iteration = ''` on existing visits.
- [ ] **Step 2: Migration and fix.** `ALTER TABLE task_status_visits ADD COLUMN idle_last_iteration TEXT NOT NULL DEFAULT ''`. In `countIdleIteration` the update becomes `SET idle_iterations = idle_iterations + 1, idle_last_iteration = ? WHERE id = ? AND idle_last_iteration <> ?`; when no row changed, the function commits nothing more and does not run `pauseAtLimitTx`.
- [ ] **Step 3: Failing tests of `IterationEvents`** with a scripted `modkit.Core` (events, an unreachable error, `cursor_expired`) and recording `End`/`Completed`/`Changed`/`Resync`:
  - an `iteration.finished` event becomes `tasks.IterationEnd{Agent: event.Agent, IterationID, GoalTaskKey: focus_key, StartedAt: prepared_at, FinishedAt: finished_at, HarnessError: focus_key != "" && status == "harness_error"}`, then `Completed(agent, iteration)`; `End` is called before `Completed`; an event without a focus key still calls both (the service ignores an end without a key);
  - an error of `End` is logged — Debug when `tasks.MailUnreachable` holds for every joined error, Warn otherwise, message `record iteration end` with agent, id and goal — and `Completed` still runs and the cursor moves on (design item 54);
  - `agent.changed` calls `Changed` once and nothing else; an event of unknown shape is skipped with one Warn;
  - `Drain` applies three pending events in order, saves the cursor after each, and returns after the empty read; a read error is returned and the cursor keeps the last applied event;
  - `Drain` and `Run` together: 200 events, `Run` in a goroutine and 20 concurrent `Drain` calls — every event is applied exactly once and in sequence order (run with `-race`); the saved cursor never decreases;
  - an event delivered again after a restart (a new `IterationEvents` over the same cursor store whose save of the last event failed) calls `End` again — and with the real `tasks.Service` as `End` the visit's idle count is one (Review Focus 1);
  - `cursor_expired`: `Run` calls `Resync` once, logs one Warn, continues from `first_seq - 1` and applies the next event; `Drain` at an expired cursor returns the error without calling `Resync` (Review Focus 5);
  - when ctx ends inside `End`, the event is not saved and `Run` returns nil.
- [ ] **Step 4: Implement `iteration_events.go`.** One mutex guards the in-memory cursor and every application. `Run` reuses `modkit.FollowEvents` for the long poll, the backoff and the expiry: its handler takes the mutex and skips an event at or below the cursor; its save only moves the cursor forward. `Drain` takes the mutex and reads with wait 0 from the cursor until a read is empty.
- [ ] **Step 5: Verify.** `go test ./internal/tasks ./internal/modules/tasks ./internal/store -count=1 -p 2`; `go test ./internal/modules/tasks -run IterationEvents -race -count=3`.
- [ ] **Step 6: Commit** `tasks: the module applies iteration.finished and agent.changed; an idle iteration is counted once`.

### Task 3: The switch — the loop stops calling Tasks at an iteration's end and on agent changes

**Files:**
- Modify: `internal/loop/manager.go`, `internal/loop/engine.go`, `internal/loop/iteration_task.go` (leftover helpers), `internal/modules/tasks/prepare.go`, `internal/daemon/phases.go`, `internal/daemon/tasks_module.go`, `internal/daemon/daemon.go`
- Test: `internal/loop/iteration_end_test.go`, `internal/loop/manager_test.go`, `internal/loop/goal_redelivery_test.go` (moved, see Step 5), `internal/modules/tasks/prepare_test.go`, `internal/daemon/tasks_iteration_end_test.go` (new)

**Interfaces:**
- Consumes: `IterationEvents` (Task 2), the events (Task 1), `withWorkflowDispatch` in `internal/daemon/daemon.go`.
- Produces: `Preparer.Drain func(context.Context) error` (nil means no drain); `RunnerConfig.TidyMail func(ctx context.Context, agent string) (bool, error)` (the manager passes its own). `loop.ManagerConfig` loses `GoalSignal`, `IterationCompleted`, `RecordIterationEnd`; the engine loses its iteration-completed hook if nothing else uses it. The manager removes an iteration's focus entry after a committed terminal write.

- [ ] **Step 1: Failing tests of the module.** `Tidy` calls `Drain` once before it closes stale letters, and `Prepare` (not a dry run) calls it once before the Goal reconcile; a `Drain` error is logged (Debug when `tasks.MailUnreachable`, else Warn, message `drain iteration events`) and the answer is the same as without the error; a dry run does not call `Drain` (extend the existing "dry run makes no core call" test).
- [ ] **Step 2: Implement** in `prepare.go`.
- [ ] **Step 2a: Failing tests of the loop, then the call.** In `askPrepare` (`internal/loop/iteration_task.go`; `readPrepareInputs` does not reach it for a `bare` agent) the runner calls `TidyMail` once before `prepareLetters` reads the open letters for the request (order asserted with a fake hook that sends a letter and closes another inside `TidyMail`: the request's letters show both changes). Its error is logged with the rule of the message peek (Warn; Debug for a module that is not running) and the preparation goes on to `iteration.prepare`. A `bare` agent makes no call. The prompt preview makes no call.
- [ ] **Step 3: Failing daemon tests through the real path** (`internal/daemon/tasks_iteration_end_test.go`: the real loop with a stub runner, the real agent store and event log, the module served on its socket, the real tasks service and Goal reconciler):
  - an agent with a flexible Goal runs one iteration to `done`: the Goal letter of that iteration is closed with the note `iteration-end:<id>`, and the next Goal letter is sent with the iteration id in its idempotency key (what `TestManagerReportsTheIterationEndBeforeTheGoalWake` and the reconciler tests pin today);
  - a workflow task one idle iteration below its limit, background reader held by a test seam: the iteration ends, the engine starts the next one at once, and its preparation answers without that task as the Goal because the drain paused it, and the closed Goal letter of the previous iteration is not among the request's letters; a second case with a flexible Goal whose delivery cooldown holds back the next Goal letter and one open letter about another task: the next iteration's focus is that other task, as with today's synchronous order (Review Focus 2);
  - a runner error: the Goal letter is closed, no idle iteration is counted, and the Goal is redelivered after its pause (the two cases of `goal_redelivery_test.go`);
  - the event is written, the workers are stopped before the reader runs, a second daemon over the same base directory applies it: the idle count is one (Review Focus 3, first half);
  - a preparation whose drain cannot reach the core starts the iteration and logs at Debug (Review Focus 3, second half);
  - `agent stop` wakes the Goal reconciler through `agent.changed` (the reconciler's pass count rises without waiting for the ticker).
- [ ] **Step 4: Wire the daemon.** Build one `IterationEvents` in the tasks module wiring: `End: tk.service.RecordIterationEnd`, `Completed: tk.goalIterationCompleted`, `Changed: tk.goalSignal`, `Resync: tk.goalSignal`, the cursor on `tk.service`, the core client the budget follower uses. `Preparer.Drain` is its `Drain`; the manager passes `TidyMail` to its runners. `startWorkers` runs its `Run` next to `followBudgetEvents`, with the same "retry until the module API listens" behaviour.
- [ ] **Step 5: Remove from the loop** `ManagerConfig.GoalSignal`, `IterationCompleted`, `RecordIterationEnd`, `signalGoals`, `recordIterationEnd`, `iterationCompleted`, `iterationStatus` when unused, `onlyMailUnreachable`, the import of `internal/tasks` where this leaves it unused, and the daemon's three wiring lines. Port the loop's tests: what they asserted about the *arguments* of the direct calls becomes an assertion about the event (already in Task 1); what they asserted about *behaviour with the real reconciler* (`goal_redelivery_test.go`) moves to the daemon test of Step 3. Each deleted test is listed in the report with its replacement.
- [ ] **Step 6: Verify.** `go test ./internal/loop ./internal/modules/tasks ./internal/daemon ./internal/tasks ./internal/taskgoal -count=1 -p 2`; `make tariboy-tasks-e2e`, `make workflow-e2e`, `make e2e` in the background, one after the other; then `make check` in the background.
- [ ] **Step 7: Commit** `loop, tasks, daemon: the end of an iteration and agent changes reach Tasks as events`.

### Task 4: `POST iterations/focus`

**Files:**
- Create: `internal/moduleapi/focus.go`, `internal/moduleapi/focus_test.go`
- Modify: `internal/modproto/consts.go`, `internal/modproto/iteration.go`, `internal/moduleapi/api.go`, `internal/core/modulehost/permissions.go`, `internal/loop/manager.go`, `internal/modkit/client.go`, `internal/daemon/phases.go`, `internal/moduleapi/testdata/openapi.json` (regenerated)
- Test: `internal/loop/iteration_focus_test.go` (new), `internal/modkit/client_test.go`, `internal/core/modulehost/permissions_test.go`
- Docs: `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`

**Interfaces:**
- Consumes: the proxy's `SetTaskIfEmpty(key, taskID, epicID string) (int, bool)` and `UpdateTask(key, taskID, epicID string) int` (keyed by the iteration id); the manager's focus memory.
- Produces:

```go
// internal/modproto
const PermIterationFocus = "iteration.focus" // shipped modules only

// IterationFocusRequest sets, or with Clear takes back, the focus of an
// agent's running iteration. Without Clear it sets the lease labels when the
// lease has none and the focus key when the iteration has none.
type IterationFocusRequest struct {
	Agent     string               `json:"agent"`
	Iteration string               `json:"iteration"`
	Key       string               `json:"key,omitempty"`
	Labels    IterationLabels      `json:"labels"`
	Clear     *IterationFocusParts `json:"clear,omitempty"`
}
type IterationFocusParts struct {
	Key    bool `json:"key"`
	Labels bool `json:"labels"`
}
type IterationFocusResponse struct {
	Leases int                 `json:"leases"` // live leases of the iteration the call matched
	Set    IterationFocusParts `json:"set"`    // what this call set (or cleared)
}

// internal/loop
func (m *Manager) SetIterationFocus(agent, iteration, key, taskID, epicID string) (leases int, set modproto.IterationFocusParts)
func (m *Manager) ClearIterationFocus(agent, iteration string, parts modproto.IterationFocusParts) modproto.IterationFocusParts

// internal/modkit
func (c *Client) SetIterationFocus(ctx context.Context, req modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error)
```

- [ ] **Step 1: Failing tests of the manager** (a real `aiproxy` token registry with a minted lease for the iteration):
  - labels empty, key empty → `leases 1`, both set; the lease carries the labels; `iterationTask` answers the key;
  - the lease already carries other labels → `leases 0`, nothing set, the key untouched (this is `SetTaskIfEmpty`'s refusal; today's `goal_failed`);
  - the lease carries the same labels → `leases 1`, `set.labels false`, and the key is set when it was empty;
  - labels empty, key already non-empty (an iteration on a letter task that could not be read) → labels set, key not;
  - no live lease, or `iteration` is not the agent's recorded iteration → `leases 0`, nothing set;
  - `ClearIterationFocus` with both parts restores empty labels and an empty key; with one part clears only that; for another iteration id clears nothing.
- [ ] **Step 2: Implement** the two manager methods. The labels are tried first; the key is set only when `leases == 1`, as today's `setGoal` records the Goal only after the lease accepted it.
- [ ] **Step 3: Failing tests of the route.** `POST iterations/focus`: a token without `iteration.focus` → `403`; an empty agent or iteration → `400 bad_request`; a set and a clear reach the manager with the request's values and the answer carries its result; the OpenAPI snapshot test fails until regenerated. An external module declaring `iteration.focus` is refused at install with `403 permission_denied` naming the permission.
- [ ] **Step 4: Implement** the route (`Config.Focus`, an interface the daemon fills with the manager), the permission rule, the SDK method; regenerate the module API snapshot with `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi` and check that the diff only adds.
- [ ] **Step 5: Documentation.** The route and the permission in `modules.mdx`; `iteration.focus` in the shipped-only list of `security-controls.mdx` (it relabels an iteration's AI spending).
- [ ] **Step 6: Verify.** `go test ./internal/moduleapi ./internal/modkit ./internal/loop ./internal/core/modulehost ./internal/daemon -count=1 -p 2`.
- [ ] **Step 7: Commit** `moduleapi, loop, modkit: POST iterations/focus sets the lease labels and the focus key of a running iteration`.

### Task 5: `/tools/goal/set` is a route of the module

The order of design item 56: check by read, then `iterations/focus`, then the Goal transaction, undo on its failure.

**Files:**
- Create: `internal/modules/tasks/goal_set.go`, `internal/modules/tasks/goal_set_test.go`, `internal/daemon/tasks_goal_set_test.go`, `internal/daemon/testdata/goalset/*.golden`
- Modify: `internal/taskgoal/store.go`, `internal/modules/tasks/module.go` (capability, route, `Config.GoalSet`), `internal/modules/tasks/tools.go`, `internal/imagecontract/contract.go`, `internal/agentapi/agentapi.go`, `internal/loop/tools_facade.go`, `internal/loop/manager.go`, `internal/daemon/phases.go`, `internal/daemon/tasks_module.go`, `internal/modules/tasks/testdata/boundary.json`
- Delete: `internal/loop/task_attribution.go`, `internal/loop/task_attribution_test.go`
- Test: `internal/taskgoal/store_test.go`, `internal/agentapi/agentapi_test.go`, `internal/gateway` tests of the capability prefix, `internal/modules/tasks/manifest_test.go`

**Interfaces:**
- Consumes: `(*modkit.Client).SetIterationFocus` (Task 4); the module's `resolveNativeTaskAttribution` and `taskAttribution` (`attribution.go`, from pull request 4a); `modkit.Identity(r)` (agent and iteration headers the gateway sets).
- Produces:

```go
// internal/taskgoal
// Check validates the selection Set would make and writes nothing.
func (s *Store) Check(agent, key string, now time.Time) (tasks.Task, error)
// Set selects an active task assigned to agent as its sticky Goal.
func (s *Store) Set(agent, key string, now time.Time) (tasks.Task, error)

// internal/modules/tasks
type GoalSetter struct {
	Tasks nativeTaskReader
	Goals interface {
		Check(agent, key string, now time.Time) (tasks.Task, error)
		Set(agent, key string, now time.Time) (tasks.Task, error)
	}
	Focus func(context.Context, modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error)
	Now   func() time.Time
	Log   *slog.Logger
}
```

Manifest: capabilities `tasks`, `goal`; agent route `POST /tools/goal/set` with capability `goal`. `imagecontract.ModuleCapabilityRoutes["goal"] = "/tools/goal/"`.

- [ ] **Step 1: Golden answers from the old handler.** `internal/daemon/tasks_goal_set_test.go` drives the route as an agent does — `POST /tools/goal/set` on the agent's tools socket of a test daemon (the real loop with a stub runner that holds the iteration open, the real AI proxy lease, the real tasks service and Goal store) — and writes for each case the status line and the JSON body to `internal/daemon/testdata/goalset/<nn>-<name>.golden` under the flag `-update-goalset-golden`; without the flag it compares. The test does not know which side serves the route: it is written and its files are recorded while the core serves it, and it must pass unchanged once the module does. If the daemon harness cannot hold an iteration open with a live lease, write the old side in `internal/loop` instead (it can reach `toolsFacade` and the `agentapi` handler), keep the files where they are, and say so in the report. Cases:
  1. no running iteration → `409 no_iteration`;
  2. an empty key, and a key of spaces → `400 missing_key`;
  3. a task that does not exist → `404 not_found`;
  4. a task the agent may only read as a former holder → `404 not_found`;
  5. the agent's Goal is disabled → `goal_failed` "goal is disabled";
  6. a task that is not active (done) → `goal_failed` "task … is not an active goal";
  7. another Goal is already set → `goal_failed` "goal is already set to …";
  8. the iteration's lease already carries another task → `goal_failed` "current iteration already has a goal or no live proxy lease", and the stored Goal is unchanged;
  9. no live lease → the same error, the stored Goal unchanged;
  10. success for a root task → `task_id`, `epic_id` equal, `updated: 1`; the stored Goal, the lease labels and the focus key are set;
  11. success for a task under a parent the agent cannot see → `epic_id` blank in the answer, the lease's `epic_id` is the real root;
  12. the same Goal chosen again in the same iteration → success, `updated: 1`;
  13. a request without the `goal` capability → `404 capability_disabled`.
  Each case also records the three effects (stored Goal, lease labels, focus key) in the golden file.
- [ ] **Step 2: Run with the flag once, then without it: PASS.** `go test ./internal/daemon -run GoalSetGolden -update-goalset-golden -count=1`. Commit the test and the files on their own (`daemon: golden answers of POST /tools/goal/set`), so the history shows they were recorded from the core's handler.
- [ ] **Step 3: Failing tests of `taskgoal.Store`.** `Check` answers every refusal `Set` answers, in the same order and with the same errors, and leaves `agents.current_goal_task_key` unchanged; `Set` without the callback stores the Goal; the existing `Set` tests are ported (the cases that exercised the callback's undo move to Step 4).
- [ ] **Step 4: Failing tests of `GoalSetter`** (`goal_set_test.go`, with the real task services and a recording `Focus`): the order of the calls (attribution, `Check`, `Focus`, `Set`), and the cases the old code could not show (Review Focus 4): `Set` fails after `Focus` set the labels and the key → `Focus` is called again with `Clear` naming exactly the parts the first call reported as set, and the lease labels, focus key and stored Goal are as before the call; `Set` fails and `Focus` reported nothing set (the same Goal chosen again) → no clear call; the clear call fails → the agent still gets `Set`'s error and one Warn names the agent, the iteration and the task; `Focus` itself fails (core unreachable) → the answer of the module's error mapper for an unreachable core and nothing stored. In `internal/gateway`: the module not running → `503 module_unavailable` for `/tools/goal/set` to an agent with the capability, `404 capability_disabled` to one without.
- [ ] **Step 5: Implement.** `GoalSetter` order: the iteration header (empty → `409 no_iteration`, the old text); the key (trimmed; empty → `400 missing_key`); `resolveNativeTaskAttribution` and its partial-walk Warn; `Goals.Check`; `Focus` (answer `leases != 1` → `goal_failed` with the old text); `Goals.Set`; on its error the clear call; the answer `{"task_id", "epic_id" (blank when the root is not visible to the agent), "updated": leases}`. Register the route and the capability; add the capability route to `imagecontract`; remove the core's route, `agentapi.Deps.SetGoal`, `toolsFacade.setGoal`, `goalRecorder.noteSelectedGoal` (the manager's `SetIterationFocus` records the key now), `ManagerConfig.SetGoal` and `ManagerConfig.Tasks` with the daemon's wiring, and `internal/loop/task_attribution.go`. Port `task_attribution_test.go`'s cases that the module does not already have (pull request 4a ported the label cases) and delete the file.
- [ ] **Step 6: The golden test of Step 1 passes unchanged** against the module's route: `go test ./internal/daemon -run GoalSetGolden -count=1`, and `git status` shows no change under `internal/daemon/testdata/goalset/`. A case that differs is a regression of the port, not a file to update.
- [ ] **Step 7: Boundary.** `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1`; if it reports `internal/loop -> internal/tasks` stale, `-update-boundary`. `rg -n '"github.com/alekzonder/tariboy/internal/(tasks|taskgoal|tasknotify|workflow[a-z]*)"' internal/loop --glob '!*_test.go'` prints nothing.
- [ ] **Step 8: Verify.** `go test ./internal/loop ./internal/agentapi ./internal/gateway ./internal/imagecontract ./internal/core/modulehost ./internal/modules/tasks ./internal/taskgoal ./internal/daemon -count=1 -p 2`; `make tariboy-tasks-e2e`; `make check` in the background.
- [ ] **Step 9: Commit** `tasks, agentapi, loop: POST /tools/goal/set is a route of the tasks module` (the second commit of this task).

### Task 6: Documentation, the boundary lists, the cost, the decisions

**Files:**
- Modify: `docs/docs/architecture/iteration-loop.mdx`, `docs/docs/architecture/modules.mdx`, `docs/docs/architecture/messaging.mdx`, `docs/docs/tasks.mdx`, `docs/docs/task-workflows.mdx`, `docs/docs/modules/built-in/goal.mdx`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx`, `docs/superpowers/specs/2026-12-08-tasks-module-design.md`, `internal/modules/tasks/prepare_bench_test.go`

- [ ] **Step 1: Product documentation.** State what happens now, then what happened before: the end of an iteration is an event the module applies (order, at-least-once, the drain before the next preparation, what happens when the drain fails, that an end survives a daemon restart); agent changes wake the Goal reconciler through `agent.changed`; `/tools/goal/set` is served by the tasks module (the order of its steps, the undo, `503 module_unavailable`); the idle-iteration count is protected against a repeated event; the new route and permission. Remove every sentence that says the loop or the daemon records the end of an iteration, signals the Goal reconciler or serves `/tools/goal/set`: `rg -n "RecordIterationEnd|IterationCompleted|GoalSignal|goal/set" docs/docs`.
- [ ] **Step 2: The cost.** Extend `BenchmarkIterationPrepare` with a `start` case — what the start of an iteration costs now: `mail.tidy` and `iteration.prepare` through the hooks, each with an empty drain over the real module API — and add `BenchmarkIterationEnd`: `direct` = `RecordIterationEnd` + reconcile called as functions, `event` = the same through `IterationEvents.Drain` over the real module API with one pending event. `-benchtime=2s -count=5`, medians in the report, the design and `development.mdx`.
- [ ] **Step 3: The design.** Add the list «Решения, принятые при реализации PR 4b» after item 63: one item for each decision taken while building, each left-as-is point of the task reviews, and the boundary counts.
- [ ] **Step 4: Verify.** `cd docs && npm run doctor && npm run build`; the boundary tests (expected: family 23, core 17, SQL 39); `make check` in the background; `git diff --check`.
- [ ] **Step 5: Commit** `docs: the end of an iteration and the Goal selection belong to the tasks module`.
