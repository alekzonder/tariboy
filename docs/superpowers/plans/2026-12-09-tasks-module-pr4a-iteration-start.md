# Tasks Module, Pull Request 4a: Iteration Start and Prompt — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The iteration loop stops reading the Goal, choosing the iteration's task, walking the task tree for the lease labels and building the Goal and workflow blocks of the prompt: before an iteration starts the core calls one hook of the tasks module, `iteration.prepare`, and uses its answer.

**Architecture:** The core gets the notion of an *iteration focus*: an opaque key, a mode name and a flag "letters by focus". The hook `iteration.prepare` (core → module, over the module's socket) receives the agent, the iteration, the moment of preparation and the agent's open letters, and answers the focus, the lease labels and the texts of two prompt slots (`mode`, `goal`) that the core places inside its own "Task Processing Order" block. A second hook, `mail.tidy`, lets the module close letters that must not start an iteration before the core counts an agent's open letters. The prompt preview calls the same hook with `dry_run`. The end of an iteration, the Goal wake-ups and `/tools/goal/set` keep their direct calls until pull request 4b.

**Tech Stack:** Go, SQLite (one write connection), `internal/loop`, `internal/mail`, `internal/modproto`, `internal/modkit`, `internal/core/modulehost`, `internal/modules/tasks`, `internal/taskgoal`, `internal/tasks`, `internal/commands`, `internal/daemon`.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` — sections «Ограничения», «Что меняется в поведении» (decisions 3 and 4), «Встроенный модуль», «Итерация и промпт (PR 4a и 4b)», «Кому доступны новые права и хуки», «Решения плана PR 4» (items 19–30). Code maps the plan was written from: the loop side and the Tasks side, summarised in the task texts below.

## Global Constraints

- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` do not change by a byte. No file under `ui/` or `desktop/` changes.
- `internal/moduleapi/testdata/openapi.json` does not change: hooks are calls from the core to a module and are not in that snapshot; this pull request adds no module API route.
- The prompt of an iteration is byte for byte what it is today for every case of the golden matrix of Task 2. The golden files are written from the old code in Task 2 and never change afterwards; a later task that needs to change one has found a regression.
- The lease labels (`task_id`, `epic_id`), the letters rendered into the iteration, the letters left open, and the key recorded for the iteration's end are what they are today for the same data.
- Failure semantics do not move: an error of the hook fails the iteration's preparation exactly where an error of the Goal read fails it today (the row becomes `harness_error`, the message wake retries with its backoff, no lease is minted, no prompt is written); a failed stale-letter close is logged and the iteration goes on; a workflow block that cannot be read degrades to the fallback text.
- Agents on a `bare` image: the hook is not called, as the Goal is not read today.
- Neither side calls across the boundary while it holds a database transaction or the write connection. The module commits its reconcile before it calls the core.
- `iteration.prepare` and `mail.tidy` are for modules shipped with tariboy: an external module that declares one is refused at install with `403 permission_denied` naming the hook. At most one module provides each; a second is refused activation with `409 conflict` naming the hook and the module that has it.
- `internal/modules/tasks/testdata/boundary.json` only shrinks (`-update-boundary`; never `-grow-boundary`). Expected after this pull request: core imports 21 → 19 (`internal/loop -> internal/workflowimage` and `internal/commands -> internal/taskgoal` go); family imports 23; SQL 39. `internal/loop -> internal/tasks` stays until pull request 4b (`tasks.IterationEnd`, the reader `/tools/goal/set` uses).
- Out of scope, do not touch: `RecordIterationEnd`, `IterationCompleted`, `GoalSignal`, `SetGoal`, `Manager.goals`, the instant-mail filter, `wakeForOtherTasks`, the route `/tools/goal/set`, the SQL of `internal/taskgoal` on `agents` and `iterations`.
- Tests: `t.Parallel()` unless a comment says why not; `testutil.WaitFor` instead of sleeps; sockets under `testutil.ShortDir(t)`; every test daemon has its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and no shared listener. Never run anything against the live `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`.
- TDD: a failing test before each behaviour change. Complexity gates: gocyclo 25, gocognit 65.
- Commits: message `area: what changed` with a body that says why, written to a file and passed with `git commit -F`. No `Co-Authored-By`, `Signed-off-by` or "Generated with" line. No version bump. The branch stays linear.
- Product documentation is in English; the design is in Russian. Do not edit the OpenAPI snapshots or the generated UI types by hand.

## Review Focus

1. **Task text that looks like prompt syntax.** A task title, description or workflow instruction contains `[runtime: goal]`, `# Task Processing Order`, a line `## Goal`, or a code fence. Expected: the text appears in the prompt literally, exactly as today; the core never renders a slot's text as a template. Test in Task 3 (schema v1 and v2).
2. **A letter that arrives between the hook's request and the render.** Expected: a letter about the focus key is rendered into this iteration (the core selects by key, not by the list it sent); a letter about another task stays open and wakes a later iteration. Test in Task 3.
3. **The module does not answer.** The hook hangs or the module's server is down. Expected: the preparation fails after the hook's time limit with an error that names the hook and the module, the iteration row ends as `harness_error`, no lease exists, no `prompt.md` is written, and the next attempt succeeds once the module answers. An iteration never starts silently without its Goal. Test in Task 3 with a shortened limit.
4. **The preview must not write.** `prompt.get` for an agent whose stored Goal is no longer valid. Expected: the preview shows the Goal the next iteration would get; `agents.current_goal_task_key`, the mail and the task tables are unchanged by the call. Test in Task 4.
5. **The first iterations after a daemon start.** Loops start before the daemon's socket serves the module API, so the module's call that closes stale letters cannot reach the core. Expected: the hook still answers, the unclosed letters stay in the choice as they do today when the close fails, the failure is logged at Debug, and the iteration starts. Test in Task 2.

## File Structure

| File | Responsibility |
| --- | --- |
| `internal/modproto/iteration.go` (new) | Wire types of the two hooks; slot and mode names |
| `internal/modproto/consts.go` | Hook names and time limits |
| `internal/core/modulehost/hooks.go` (new) | Who provides a hook; `PrepareIteration`, `TidyMail` |
| `internal/core/modulehost/manifest_v2.go`, `permissions.go`, `lifecycle.go` | The hooks are known, shipped-only, one provider each |
| `internal/modkit/hooks.go` (new) | Typed wrappers that turn a handler into a `HookFunc` |
| `internal/modules/tasks/prepare.go` (new) | `Preparer`: the answer to `iteration.prepare` and `mail.tidy` |
| `internal/modules/tasks/goal_prompt.go`, `goal_prompt_workflow.go` (new) | The Goal, workflow, letter-task and "no goal" texts; the mode texts |
| `internal/modules/tasks/attribution.go` (new) | The lease labels of a task: the walk to its root |
| `internal/modules/tasks/testdata/prepare/*.golden` (new) | The golden prompt blocks |
| `internal/taskgoal/store.go` | `Preview`: the reconcile without a commit |
| `internal/tasks/workflow_stall.go` | `CloseStaleAmong`: the stale rule over letters the caller already has |
| `internal/mail/render.go` | `OpenLetters`: what the hook's request carries |
| `internal/loop/runner.go`, `iteration_task.go`, `prompt_v2.go`, `iteration_mode.go`, `manager.go` | The loop asks the hook; slots; the peek asks `mail.tidy` |
| `internal/loop/workflow_goal.go` and its tests | Deleted (moved to the module) |
| `internal/loop/text_bounds.go` (new) | The loop's own `cutRunes` and `fenceFor` for instant letters |
| `internal/commands/promptapi.go` | The preview calls the hook with `dry_run` |
| `internal/daemon/phases.go`, `tasks_module.go` | Wiring |

---

### Task 1: The hooks `iteration.prepare` and `mail.tidy` in the platform

The module platform has four hooks today (`agent.export`, `agent.import`, `data.snapshot`, `module.stop`): names in `internal/modproto/consts.go:58-68`, the manifest whitelist `knownHooks` in `internal/core/modulehost/manifest_v2.go:36`, the module side `modkit.Module.Hooks map[string]HookFunc` served at `POST /hooks/<name>` (`internal/modkit/module.go:31,48,109,159`), the core side `modulehost.(*Host).Hook(module, name, in, out, timeout)` (`internal/core/modulehost/modules.go:93`) over `modulehost.(*Client).Hook` (`client.go:133`), which turns a non-2xx answer into an error string. This task adds two hooks and the calls the loop will use. Nothing calls them yet.

**Files:**
- Create: `internal/modproto/iteration.go`, `internal/core/modulehost/hooks.go`, `internal/modkit/hooks.go`
- Modify: `internal/modproto/consts.go`, `internal/core/modulehost/manifest_v2.go`, `internal/core/modulehost/permissions.go`, `internal/core/modulehost/lifecycle.go`, `docs/docs/architecture/modules.mdx`, `docs/docs/security-controls.mdx`
- Test: `internal/core/modulehost/hooks_test.go`, `internal/core/modulehost/manifest_v2_test.go`, `internal/modkit/hooks_test.go`

**Interfaces:**
- Produces, in `internal/modproto`:

```go
const (
	HookIterationPrepare = "iteration.prepare"
	HookMailTidy         = "mail.tidy"

	IterationPrepareTimeout = 30 * time.Second
	MailTidyTimeout         = 10 * time.Second

	SlotMode = "mode" // the text after the mode name in the mode line
	SlotGoal = "goal" // the text of the Goal section

	ModeRequest = "request" // the mode of an iteration without a focus
)

// IterationPrepareRequest is the body of iteration.prepare.
type IterationPrepareRequest struct {
	Agent     string            `json:"agent"`
	Iteration string            `json:"iteration,omitempty"` // empty in a dry run
	At        time.Time         `json:"at"`                  // the moment of preparation
	DryRun    bool              `json:"dry_run,omitempty"`
	// Letters are the agent's open letters in render order. LettersKnown is
	// false when the core could not read them and in a dry run.
	Letters      []IterationLetter `json:"letters,omitempty"`
	LettersKnown bool              `json:"letters_known"`
}

type IterationLetter struct {
	ID   string         `json:"id"`
	Kind string         `json:"kind,omitempty"`
	From string         `json:"from"`
	Data map[string]any `json:"data,omitempty"`
}

type IterationFocus struct {
	Key  string `json:"key"`
	Mode string `json:"mode"`
}

type IterationLabels struct {
	TaskID string `json:"task_id,omitempty"`
	EpicID string `json:"epic_id,omitempty"`
}

// IterationPrepareResponse is the answer of iteration.prepare.
type IterationPrepareResponse struct {
	Focus IterationFocus `json:"focus"`
	// LettersByFocus: render only the letters whose data.task_key equals
	// Focus.Key ("" selects the letters about no task). False: render all.
	LettersByFocus bool              `json:"letters_by_focus"`
	Labels         IterationLabels   `json:"labels"`
	Slots          map[string]string `json:"slots,omitempty"`
}

type MailTidyRequest struct {
	Agent string `json:"agent"`
}

type MailTidyResponse struct {
	Closed int `json:"closed"`
}
```

- Produces, in `internal/core/modulehost`:

```go
// HookProvider is the module that provides hook name: an embedded module, or
// an installed and enabled one, whose manifest declares it.
func (h *Host) HookProvider(name string) (module string, ok bool)

// PrepareIteration calls iteration.prepare. handled is false when no module
// provides the hook. The call is bounded by ctx and IterationPrepareTimeout.
func (h *Host) PrepareIteration(ctx context.Context, req modproto.IterationPrepareRequest) (resp modproto.IterationPrepareResponse, handled bool, err error)

// TidyMail calls mail.tidy, bounded by ctx and MailTidyTimeout.
func (h *Host) TidyMail(ctx context.Context, agent string) (handled bool, err error)
```

  An error of either call wraps the hook name and the module name (`module tasks hook iteration.prepare: …`). A provider that is not running gives `modulehost.ErrNotRunning` with `handled == true`.

- Produces, in `internal/modkit`:

```go
func IterationPrepareHook(f func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error)) HookFunc
func MailTidyHook(f func(context.Context, modproto.MailTidyRequest) (modproto.MailTidyResponse, error)) HookFunc
```

  A body that does not decode is `400 bad_request`.

- [ ] **Step 1: Failing tests for the manifest rules.** In `internal/core/modulehost/manifest_v2_test.go`: a bundled manifest with `hooks: ["iteration.prepare", "mail.tidy"]` validates; an external module's install with either hook is refused with `403 permission_denied` whose message names the hook (same shape as the test of the shipped-only permissions `ai.limits`).
- [ ] **Step 2: Failing tests for the provider.** In `internal/core/modulehost/hooks_test.go`: `HookProvider` answers the embedded module that declares the hook; answers nothing for a module that is installed but disabled, and nothing after `module rm`; it answers the embedded module with modules off too (`--modules=off` does not stop an embedded module); a second module declaring `iteration.prepare` is refused activation with `409 conflict` and a message naming the hook and the first module (follow how `checkCapabilities` in `lifecycle.go:229` refuses, and how `MailKindOwner` in `mailrules.go:53` keeps its snapshot).
- [ ] **Step 3: Failing tests for the calls.** With a real embedded test module served by `modkit.Serve` on a socket under `testutil.ShortDir(t)`: `PrepareIteration` round-trips every field of the request and the response (a table with non-zero values in each field, so a missing JSON tag fails); `handled == false` and no error when nothing provides the hook; a handler that returns `modkit.Error{Status: 409, Code: "x", Msg: "boom"}` gives an error containing the hook name, the module name and `boom`; a handler that blocks gives an error after the limit (inject a short limit through an unexported field of `Host`'s config, as `HookTimeout` is injected at `host.go:126`); a cancelled `ctx` returns promptly; a stopped embedded module gives `ErrNotRunning`. The same for `TidyMail`.
- [ ] **Step 4: Run them.** `go test ./internal/core/modulehost ./internal/modkit -run 'Hook|Manifest' -count=1` — expected: FAIL (undefined names).
- [ ] **Step 5: Implement** the constants and types, the whitelist entries, the shipped-only rule next to the one for `ai.limits` in `permissions.go`, the one-provider rule, `HookProvider`, the two calls (give `Host.Hook` a context-taking variant; do not change the four existing callers' behaviour), and the two `modkit` wrappers.
- [ ] **Step 6: Run** `go test ./internal/core/modulehost ./internal/modkit ./internal/modproto -count=1` — expected: PASS.
- [ ] **Step 7: Document.** `modules.mdx`: add both hooks to the hooks table with request, response, time limit, who may declare them and the one-provider rule; say that a hook is not part of the module API snapshot. `security-controls.mdx`: the two hooks in the list of what only shipped modules may declare, with the reason (`iteration.prepare` decides what an agent works on and can keep iterations from starting).
- [ ] **Step 8: Commit** `modules, modkit: the hooks iteration.prepare and mail.tidy`.

---

### Task 2: The tasks module answers the hooks; the golden net

Everything the loop asks Tasks before an iteration starts moves into one type of the module, `Preparer`, with the same decisions in the same order. The loop's code is **copied**, not moved: the loop keeps working unchanged until Task 3, and the golden files written here from the loop's functions are the proof that Task 3 changes no text.

What the loop does today, in order (`internal/loop/runner.go:952-986`, `iteration_task.go:44-96`, `runner.go:1064-1078`, `runner.go:1161-1211`):

1. `CurrentGoal(agent, at)` = `taskgoal.Store.Current` (`internal/taskgoal/store.go:129`): reconciles in a committed transaction and returns the Goal task. An error fails the preparation.
2. `chooseTask`: closes stale task notices (`tasks.Service.CloseStaleTaskLetters`; a failure is logged at Debug when `tasks.MailUnreachable(err)`, else Warn, and ignored), reads the task key of every open letter in render order, and applies `chooseIterationTask`: the Goal when there are no open letters or the Goal has an open letter, otherwise the task of the first open letter (`""` = letters about no task). When the choice differs from the Goal and names a task, `GoalCandidate(agent, key, at)` (`store.go:149`, read-only) decides whether that task is shown as the Goal; if not, or on its error (Warn), the iteration is a request iteration about that task (`letterTaskOnly`). When the letters could not be read, the Goal is kept and every letter is rendered.
3. The Goal text: with a Goal, `RuntimeGoal` (`workflow_goal.go:58`): the flexible block, the workflow block, or the fallback when the workflow cannot be read; for a letter-only task, `letterTaskGoal(key)`; otherwise empty, and `FormatTaskProcessingOrder` writes "No goal selected for this iteration." followed by `FormatRuntimeGoalGuidance()`. The core strips the leading `# Agent Goal\n\n` of a Goal text before placing it under `## Goal`.
4. The mode: `IterationModeFor` (`iteration_mode.go:28`) — `request` without a Goal, `workflow` when the task has a workflow digest, `flexible` otherwise — and the mode's text.
5. The lease labels: with a Goal, `task_id = epic_id = key`, and when the task has a parent, `resolveNativeTaskAttribution` (`task_attribution.go:52`; an error fails the preparation, a partial walk is logged at Warn); for a letter-only task, `resolveLetterTaskAttribution` (`errLetterTaskUnreadable` → Warn and no labels; another error fails the preparation); otherwise no labels.

**Files:**
- Create: `internal/modules/tasks/prepare.go`, `goal_prompt.go`, `goal_prompt_workflow.go`, `attribution.go`, `prepare_test.go`, `prepare_golden_test.go`, `testdata/prepare/*.golden`
- Modify: `internal/taskgoal/store.go`, `internal/tasks/workflow_stall.go`, `internal/modules/tasks/module.go`, `internal/daemon/tasks_module.go`
- Test: also `internal/taskgoal/store_test.go`, `internal/tasks/stale_letters_test.go`, `internal/modules/tasks/manifest_test.go`

**Interfaces:**
- Consumes: Task 1's types and `modkit` wrappers.
- Produces:

```go
// internal/taskgoal
// Preview is Current without the commit: the Goal the next reconcile would
// leave, with nothing written.
func (s *Store) Preview(agent string, now time.Time) (tasks.Task, bool, error)

// internal/tasks
type StaleCandidate struct{ ID, Kind, TaskKey string }

// CloseStaleAmong applies the stale-notice rule of CloseStaleTaskLetters to
// letters the caller already has and closes the stale ones with one call to
// the core. It returns the ids it closed; when the close fails it returns no
// ids and the error.
func (s *Service) CloseStaleAmong(ctx context.Context, agent string, letters []StaleCandidate) ([]string, error)

// internal/modules/tasks
type Preparer struct {
	Goals    GoalSource     // Current, Candidate, Preview — *taskgoal.Store
	Tasks    PrepareTasks   // GetTask, GetWorkflow, CustomerLogin, CloseStaleAmong, CloseStaleTaskLetters — *tasks.Service
	Workflow InstructionFiles // FilePath(name, digest, path) — *workflowimage.Store; may be nil
	Log      *slog.Logger
}

func (p *Preparer) Prepare(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error)
func (p *Preparer) Tidy(ctx context.Context, req modproto.MailTidyRequest) (modproto.MailTidyResponse, error)
```

  `Config` of the module gains `Prepare *Preparer`; when set, the manifest declares both hooks and the module serves them.

- The answer, exactly:
  - `Focus.Key`: the Goal's key, the letter task's key, or `""`.
  - `Focus.Mode`: `request`, `workflow` or `flexible`, as `IterationModeFor` decides today (a letter-only task is `request`).
  - `LettersByFocus`: `true` when `req.LettersKnown`, else `false`.
  - `Labels`: as item 5 above.
  - `Slots["mode"]`: the mode's text today, without the leading `` Iteration mode: `<mode>`. `` part.
  - `Slots["goal"]`: what stands under `## Goal` today: the Goal text without its `# Agent Goal\n\n` heading, the letter-task text handled the same way, or "No goal selected for this iteration.\n\n" followed by the guidance.
  - Dry run: `Goals.Preview`, no letters, no close, no labels, `LettersByFocus` false; the slots as for the same Goal.
  - A letter the stale close closed is not counted in the choice; when the close fails every letter stays in the choice.
  - Errors keep today's wording as the hook's error message: `read current agent goal: …`, `resolve current agent goal attribution: …`.

- [ ] **Step 1: `Preview` — failing test, then code.** `internal/taskgoal/store_test.go`: for an agent whose stored key names a task that is now done and who has another assigned open task, `Preview` returns the other task and `agents.current_goal_task_key` still holds the old key; `Current` after it returns the same task and writes it. For an agent with a valid Goal, `Preview` equals `Current`. Implement by running `reconcileAgent` in a transaction that is always rolled back.
- [ ] **Step 2: `CloseStaleAmong` — failing test, then code.** `internal/tasks/stale_letters_test.go`: port the table of the existing `TestCloseStaleTaskLetters*` tests to the new entry (same tasks, the letters passed in instead of read through the core): the same ids are closed with the same note `task-not-assigned-work`; a letter of a kind outside `staleNoticeKinds` is never closed; a failing close returns no ids and an error for which `tasks.MailUnreachable` answers as it does today; no write transaction is open during the call to the core (use the fake that fails the test when called while the write connection is held, as the ledger tests of `internal/tasks/budget_test.go` do). Share the SQL and the kinds with `CloseStaleTaskLetters`; do not duplicate the rule.
- [ ] **Step 3: Copy the builders and the attribution** from `internal/loop/workflow_goal.go`, `prompt_v2.go` (`FormatRuntimeGoal`, `FormatRuntimeGoalGuidance`), `iteration_mode.go` (the mode decision and texts), `iteration_task.go` (`chooseIterationTask`, `letterTaskGoal`) and `task_attribution.go` (`resolveNativeTaskAttribution`, `resolveLetterTaskAttribution`, `walkTaskRoot`) into the module's new files, unexported, with their unit tests (`workflow_goal_test.go`, `workflow_goal_adapter_test.go`, the attribution tests of `task_attribution_test.go` that do not concern `setGoal`). The loop's originals stay untouched in this task.
- [ ] **Step 4: The golden net — write the test first.** `prepare_golden_test.go`, flag `-update-prepare-golden`. For each case below, on a real store with a real `tasks.Service`, `taskgoal.Store` and `workflowimage.Store`:
  - *old side:* compute the Goal text and mode with the loop's exported functions (`loop.RuntimeGoal` over `loop.TaskWorkflowGoals`, `loop.IterationModeFor`) for the task the case expects, and render `loop.FormatTaskProcessingOrder` with fixed sample values for one-shot, messages and awaiting replies. With the flag, write the block to `testdata/prepare/<case>.golden`; without it, compare.
  - *new side:* call `Preparer.Prepare` with the case's letters, and assert `"Iteration mode: `"+Focus.Mode+"`. "+Slots["mode"]` is the block's mode line and `Slots["goal"]` is the block's text after `## Goal\n\n` to its end.
  - Cases: (1) no Goal, no letters; (2) no Goal, a letter about no task; (3) a flexible Goal, no letters; (4) a flexible Goal with its own letter and a letter of another task; (5) a Goal without letters and a letter of another task the agent may work as a Goal; (6) a Goal without letters and a letter of a task that cannot be the agent's Goal (letter-only); (7) a workflow Goal that is workable, with outcomes, required and missing artifacts, checks with descriptions, an artifact, a rejected last request and status instructions; (8) a workflow Goal that is paused; (9) a workflow Goal owned by a script; (10) a workflow Goal waiting for the customer, with who asked; (11) a workflow Goal whose workflow cannot be read (fallback); (12) a workflow Goal whose instructions file is longer than 64 KiB (cut); (13) a task whose title and description contain `[runtime: goal]`, a line `## Goal`, a code fence and a 5000-rune description (cut marker).
  - The choice and the labels have no old function to call from outside the loop, so assert them from hand-written expectations ported from the loop's tests: the table of `TestChooseIterationTask` (`iteration_task_test.go:20`) as `Focus.Key` and `LettersByFocus`; `TestRunAttributesTokenToCurrentGoal`, `TestRunAttributesGoalBehindHiddenParentToItsRealRoot`, `TestRunStartsWhenAnAncestorIsUnreadable`, `TestRunAttributesALetterTaskThatIsNoGoal` (`runner_test.go`) as `Labels`, including the partial walk and the unreadable letter task (no labels, no error) and a parent cycle (error).
- [ ] **Step 5: Run it** — expected: FAIL (`Preparer` undefined). Write the golden files once with the flag from the old side; inspect each file by eye; commit them with the test.
- [ ] **Step 6: Implement `Preparer.Prepare` and `Tidy`.** `Tidy` is `CloseStaleTaskLetters` with its count. Keep `Prepare` under the complexity gates by one function per item of the list at the top of this task.
- [ ] **Step 7: More failing tests, then make them pass** (`prepare_test.go`): Review Focus 5 — a core that cannot be reached for the close: the hook answers, the letters stay in the choice, one Debug line, no Warn; a `Goals.Current` error is the hook's error with today's wording; a `Candidate` error is logged at Warn and the iteration is letter-only; a dry run calls neither `Current` nor any close and writes nothing (compare the `agents` row and the mail before and after); `LettersKnown == false` keeps the Goal and answers `LettersByFocus == false`; the module never calls the core while it holds the write connection.
- [ ] **Step 8: Wire.** `module.go`: the hooks in `Module.Hooks` through the `modkit` wrappers when `Config.Prepare` is set; `manifest_test.go` expects them. `daemon/tasks_module.go`: build the `Preparer` from `tk.goalStore`, `tk.service`, `tk.workflowImages.Store`. Nothing calls the hooks yet.
- [ ] **Step 9: Run** `go test ./internal/modules/tasks ./internal/taskgoal ./internal/tasks ./internal/daemon ./internal/core/modulehost -count=1 -p 2` — expected: PASS. Run the boundary tests: the lists must not grow (the module package is in the family; its test files may import `internal/loop`).
- [ ] **Step 10: Commit** `tasks: the module answers iteration.prepare and mail.tidy; golden prompt blocks from the loop's code`.

---

### Task 3: The loop asks the hook

**Files:**
- Modify: `internal/mail/render.go`, `internal/loop/runner.go`, `iteration_task.go`, `prompt_v2.go`, `iteration_mode.go`, `manager.go`, `instant_mail.go`, `task_attribution.go`, `internal/daemon/phases.go`, `internal/modules/tasks/prepare_golden_test.go`, `scripts/tariboy-tasks-e2e.sh`
- Create: `internal/loop/text_bounds.go`, `internal/loop/prepare_hook_test.go`
- Delete: `internal/loop/workflow_goal.go`, `workflow_goal_test.go`, `workflow_goal_adapter_test.go`; the tests of the deleted functions

**Interfaces:**
- Consumes: `modulehost.(*Host).PrepareIteration`, `TidyMail` (Task 1); the module's hooks (Task 2).
- Produces:

```go
// internal/mail
type OpenLetter struct {
	ID, Kind, From string
	Data           map[string]any
}

// OpenLetters is the open letters to agent in render order. It changes nothing.
func (m *Mail) OpenLetters(agent string) ([]OpenLetter, error)

// internal/loop — ManagerConfig and RunnerConfig
PrepareIteration func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error)
// ManagerConfig only
TidyMail func(ctx context.Context, agent string) (bool, error)

// internal/loop — RuntimePromptValues
Mode     string // the mode's name
ModeText string // slot "mode"
Goal     string // slot "goal"; "" means the core's default
```

- Removed from `ManagerConfig` and `RunnerConfig`: `CurrentGoal`, `GoalCandidate`, `WorkflowGoals`, `CloseStaleTaskLetters`; the runner's `Tasks` reader. `ManagerConfig.Tasks`, `SetGoal`, `GoalRead`, `RecordIterationEnd`, `IterationCompleted`, `GoalSignal` stay.

- [ ] **Step 1: `OpenLetters` — failing test, then code.** Same rows and order as `OpenTaskKeys` (`render.go:42`): the keys `OpenLetters` yields through `data.task_key` equal `OpenTaskKeys` for a mailbox with requests, plain letters, letters without data and with invalid JSON in `data` (that letter has nil `Data`).
- [ ] **Step 2: Failing loop tests with a fake hook** (`prepare_hook_test.go`, and the existing runner tests ported from fake `CurrentGoal` functions to a fake `PrepareIteration`):
  - the request carries the agent, the iteration id, the runner's clock as `At`, the open letters in order and `LettersKnown == true`; when `Mail.OpenLetters` fails: one Warn, `LettersKnown == false`, and every letter is rendered whatever the answer says;
  - a `bare` image: the hook is not called;
  - the answer drives the run: `LettersByFocus` with key `K` renders only the letters about `K` (`RenderIterationTask`) and leaves the others open; `false` renders all; the labels reach `Proxy.UpdateTask` exactly once and only when `task_id` is not empty; `GoalRead` gets `Focus.Key` and `At`;
  - the prompt: the mode line is `` Iteration mode: `<Mode>`. <ModeText> `` and the Goal section is the slot, in schema v1 and v2; an answer with an empty mode fails the preparation with `ErrIterationModeNotSet`;
  - no provider (`handled == false`) or a nil `PrepareIteration`: mode `request` with the core's own request text, the Goal section "No goal selected for this iteration.", every letter rendered, no labels;
  - Review Focus 1: slot texts containing `[runtime: goal]`, `# Task Processing Order`, `## Goal` and a code fence appear literally, v1 and v2;
  - Review Focus 2: a letter about the focus that is added after the hook answered and before the render is in the prompt; one about another task stays open;
  - Review Focus 3: a hook error fails the preparation with an error that wraps it; the row ends `harness_error`; no lease was minted; no `prompt.md` exists; the next run with a working hook starts. A hook that blocks until its context ends does the same.
  - the peek: `TidyMail` is called before `Mail.OpenCount` (port `TestStaleTaskLettersStartNoIteration`, `manager_test.go:2182`); its error is logged at Warn and the count goes on; `handled == false` is silent.
- [ ] **Step 3: Run** `go test ./internal/loop ./internal/mail -count=1` — expected: FAIL.
- [ ] **Step 4: Implement.** `readPrepareInputs` builds the request and stores the answer in `prepareInputs` (`focus`, `lettersByFocus`, `labels`, `slots`); `chooseTask`, `chooseIterationTask`, `letterTaskGoal`, `logStaleClose` go; `pendingMessages` selects by `focus.Key` when `lettersByFocus`; `assemblePrompt` passes the slots; `FormatTaskProcessingOrder` writes the mode line from `Mode` and `ModeText` and the Goal section from `Goal` (default as above; it no longer strips a heading and no longer knows the guidance text); `mintProxyToken` uses the labels; the message peek in `manager.go:988` calls `TidyMail`. `wakeForOtherTasks` and `preparedRun.taskKey`/`lettersByTask` keep working from the focus. `IterationMode` becomes a plain string with only `request` known to the core.
- [ ] **Step 5: Delete and tidy.** Remove `workflow_goal.go`, `FormatRuntimeGoal`, `FormatRuntimeGoalGuidance`, `IterationModeFor` and the mint-time attribution from the loop; `task_attribution.go` keeps only what `setGoal` uses. The loop's own `cutRunes` and `fenceFor` (with tests copied from `internal/tasks/text_bounds_test.go`) replace `tasks.CutRunes` and `tasks.FenceFor` in `instant_mail.go`. Tests of deleted functions go with them only when Task 2 ported the same cases into the module; list in the report which test moved where.
- [ ] **Step 6: Wire the daemon.** `phases.go:686-731`: `PrepareIteration: pl.host.PrepareIteration`, `TidyMail: pl.host.TidyMail`; drop the removed fields.
- [ ] **Step 7: Switch the golden test.** In `prepare_golden_test.go` the old side is gone: render `loop.FormatTaskProcessingOrder` with `Mode`, `ModeText` and `Goal` from `Preparer.Prepare` and compare with the committed files. `git status` must show no change under `testdata/prepare/`. Remove the `-update-prepare-golden` flag's write from the old side and keep the flag for future intended changes, with a comment that a change of a golden file changes agents' prompts.
- [ ] **Step 8: The real path.** Add a daemon test (`internal/daemon`) with a started test daemon, the embedded tasks module and an agent on a stub harness: assign a task, run one iteration, and assert that its `prompt.md` contains the Goal section with the task's key and title and the mode line `flexible`, and that the iteration's lease carries `task_id` = the key. If a real iteration cannot be run inside a daemon test without the tmux tag, assert the same in `scripts/tariboy-tasks-e2e.sh` after its `agent exec worker` step (the prompt file of the running iteration) and say so in the report.
- [ ] **Step 9: Run** `go test ./internal/loop ./internal/mail ./internal/modules/tasks ./internal/daemon ./internal/commands -count=1 -p 2`, then `make tariboy-tasks-e2e` in the background with its output in a file — expected: PASS.
- [ ] **Step 10: Commit** `loop: the iteration's focus, labels and Goal text come from iteration.prepare`.

---

### Task 4: The prompt preview calls the hook with `dry_run`

`prompt.get` (`internal/commands/promptapi.go:89-162`) calls `taskgoal.NewStore(c.Store).Current` — which commits a reconcile — and the loop's Goal builders. It must call the hook instead and write nothing.

**Files:**
- Modify: `internal/commands/promptapi.go`, the registry context that carries the daemon's parts to commands (where `c.Tasks` and `c.WorkflowImages` are set, `internal/daemon/phases.go:776-780`), `internal/commands/promptapi_test.go`, `promptapi_workflow_test.go`
- Test: also `internal/daemon` when a command test needs the real module

**Interfaces:**
- Consumes: `PrepareIteration` of the same function type as in the loop; the request has `DryRun: true`, no iteration, no letters, `LettersKnown: false`.
- Produces: the preview's text is what it is today for the same Goal; `internal/commands` no longer imports `internal/taskgoal`.

- [ ] **Step 1: Failing tests.** Port `TestPromptPreviewV2RendersAuthoritativeGoal`, `TestPromptPreviewStatesIterationMode` (three modes) and `TestPromptPreviewShowsTheWorkflowGoalBlock` to a preview that gets its Goal from the real `Preparer` of the module; if `internal/commands` tests cannot import the module package without an import cycle, move these three to `internal/daemon` and keep in `internal/commands` tests with a fake hook. Add Review Focus 4: an agent whose stored Goal key names a done task and who has another open task — the preview shows the other task; `agents.current_goal_task_key`, the `mail` table and `task_events` are unchanged by the call. Add: a hook error is the command's error; no provider renders mode `request` and the default Goal section; a `bare` agent does not call the hook.
- [ ] **Step 2: Run** `go test ./internal/commands -run PromptPreview -count=1` — expected: FAIL.
- [ ] **Step 3: Implement.** The preview keeps its placeholders (`[runtime: messages]`, `[runtime: one-shot]`) and its identity without an iteration id.
- [ ] **Step 4: Run** `go test ./internal/commands ./internal/daemon -count=1 -p 2`, then `make workflow-e2e` in the background with its output in a file (its lines 462-489 assert the workflow Goal block and "a paused task is not a Goal" through the preview) — expected: PASS.
- [ ] **Step 5: Commit** `commands: the prompt preview asks iteration.prepare with dry_run and writes nothing`.

---

### Task 5: Documentation, the boundary lists, the cost of the hop

**Files:**
- Modify: `docs/docs/architecture/iteration-loop.mdx`, `docs/docs/architecture/modules.mdx`, `docs/docs/tasks.mdx`, `docs/docs/modules/built-in/goal.mdx`, `docs/docs/development.mdx`, `docs/docs/security-controls.mdx`, `internal/modules/tasks/testdata/boundary.json`, `docs/superpowers/specs/2026-12-08-tasks-module-design.md`
- Create: `internal/modules/tasks/prepare_bench_test.go`

- [ ] **Step 1: The boundary lists.** `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary`; expected: core imports 19 (the two entries named in Global Constraints gone), nothing added. If another entry disappeared or one would be added, stop and report.
- [ ] **Step 2: The benchmark.** `BenchmarkIterationPrepare` with sub-benchmarks `direct/flexible`, `direct/workflow`, `hook/flexible`, `hook/workflow`: `direct` calls `Preparer.Prepare`; `hook` calls `modulehost.Host.PrepareIteration` against the module served on a real socket. Ten open letters in the request. Report medians of `-benchtime=2s -count=5`.
- [ ] **Step 3: Product documentation.**
  - `iteration-loop.mdx`: the iteration focus; the hook in the preparation sequence and what its answer drives (letters, lease labels, the two slots); what happens when the module fails, is down, or does not exist; `mail.tidy` in the message peek; the time limits.
  - `modules.mdx`: the tasks module declares the two hooks; where the Goal and workflow texts are built now.
  - `tasks.mdx`: the prompt preview no longer stores the result of the Goal reconcile; the log lines an operator sees when the hook fails.
  - `modules/built-in/goal.mdx`: only if it describes who builds the Goal section.
  - `development.mdx`: the `Preparer`, the golden files and their update flag, the rule that a golden change changes agents' prompts, the boundary numbers.
- [ ] **Step 4: The design.** Add a list «Решения, принятые при реализации PR 4a» after item 30 with every decision taken while building that the plan did not make (in Russian, same style).
- [ ] **Step 5: Verify.** `cd docs && npm run doctor && npm run build`; `git diff --check`; then `make check` in the background with its output in a file — expected: `check ok`.
- [ ] **Step 6: Commit** `docs: the iteration's focus and prompt slots come from the tasks module`.
