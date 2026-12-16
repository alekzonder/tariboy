# Tasks Module, Pull Request 2: Mail — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Native Tasks stops touching the core `mail` table and the `internal/mail` package, and the core mail stops touching task tables: every letter Tasks sends, closes, reads or receives goes through the module API and the manifest.

**Architecture:** The manifest of the embedded `tasks` module declares its mail senders, its letter kinds (with the reply rule of `task.question`) and the address scheme `queue`. Tasks sends, closes and reads letters with a `modkit` client over the daemon socket; a close that used to share a transaction with a task write becomes an intent row written in that transaction and executed by the notification worker. The core keeps the list of module addresses and a delivery cursor for each module, and delivers a letter to a module address at the module's `POST /deliver`.

**Tech Stack:** Go, SQLite (one write connection), `internal/moduleapi`, `internal/modkit`, `internal/modproto`, `internal/core/modulehost`, `internal/mail`, `internal/tasks`, `internal/tasknotify`, `internal/taskgoal`, `internal/modules/tasks`.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` — sections «Ограничения», «Что меняется в поведении» (decisions 1, 3, 4), «Почта (PR 2)», «Кому доступны новые права и хуки», «Как измеряется прогресс», «Порядок PR» (row 2).

## Global Constraints

- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` do not change by a byte.
- `internal/moduleapi/testdata/openapi.json` only grows: no route, field or permission is removed or renamed. Update it with `go test ./internal/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi`.
- No letter changes its sender, recipient, kind, subject, body, `data`, request-or-notice flag or stored idempotency key. A letter Tasks sends after this change is byte-identical in those columns to the one it sent before.
- The refusal of a reply to a `task.question` keeps status `409`, code `answer_on_task` and the message `letter <id> is a task question; answer it on the task: ttasks comment <key> "<answer>"`. The prompt line `answer: ttasks comment <key> "<answer>"` keeps its text and its place. The prompt goldens do not change.
- Close notes keep their text: `task-comment:<id>`, `task-outcome:<status>`, `task-wait-dismissed`, `task-wait-cleanup:<reason>`, `iteration-end:<iteration>`, `task-not-assigned-work`.
- Neither the core nor Tasks calls across the boundary while it holds a database transaction or the write connection.
- Halves of an operation that are no longer atomic: the first half commits, the second half is an idempotent call repeated until it succeeds. A second half survives a daemon restart and is never applied twice with a different result.
- `internal/modules/tasks/testdata/boundary.json` only shrinks. Remove a stale entry with `go test ./internal/modules/tasks -run 'TasksFamily|CoreImports|SQLAcross' -update-boundary`. Never pass `-grow-boundary`.
- New permissions `mail.send_as` and `mail.read` are for core modules only: an external module that declares one is refused at install with `403 permission_denied` naming the permission.
- Tests: `t.Parallel()` unless a comment says why not; `testutil.WaitFor` instead of sleeps; sockets under `testutil.ShortDir(t)`; every test daemon has its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR` and no shared HTTP listener; never `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`.
- TDD: a failing test before each behaviour change. Complexity gates: gocyclo 25, gocognit 65.
- Commits: message `area: what changed` with a body that says why, written to a file and passed with `git commit -F`. No `Co-Authored-By`, `Signed-off-by` or "Generated with" line. No version bump. The branch stays linear.
- Product documentation is in English. Do not edit the OpenAPI snapshots or the generated UI types by hand.

## Review Focus

1. **The answer and the close are two steps.** After a comment that answers a question commits and before the close runs, the question letter is still open. Expected: the close runs within one pass of the worker (well under a second), runs after a daemon crash between the two steps, and closes nothing twice. Tests in Task 6.
2. **A question letter in flight while its question is answered.** The worker has read an unpublished `task.question` row and is sending it when the answer commits. Expected: the letter ends closed, never open for good. Test in Task 6 (the worker sends before it closes, in one goroutine).
3. **Workers start before the daemon socket listens, and outlive it at stop.** Expected: a call that cannot reach the core does not count as an attempt, adds no backoff and is not logged as a failure at warning level; work done during a graceful stop is finished after the next start. Tests in Tasks 5 and 6.
4. **Upgrade of an installation with queues and triggers.** Expected: a letter to `queue:<prefix>` is accepted right after the upgrade, no queue letter is skipped or applied twice, and an outbox row written before the upgrade is sent with the idempotency key it would have had. Tests in Tasks 5 and 8.
5. **A full inbox.** The module API answers `409 inbox_full` where `mail.Send` returned a dead letter. Expected: the notification is marked published with that letter's id, as before, and is not retried. Test in Task 5.

## File Structure

| File | Responsibility |
| --- | --- |
| `internal/modproto/manifest.go`, `api.go`, `consts.go` | Wire types: `MailKind`, `address_schemes`, the new permissions, `Letter`, close, read and address requests |
| `internal/core/modulehost/manifest_v2.go`, `permissions.go`, `mailrules.go` (new) | Validation, core-only checks, ownership conflicts, kind rules of active modules |
| `internal/core/modulehost/addressdelivery.go` (new) | Delivery of letters to module addresses at `/deliver` |
| `internal/mail/kinds.go` (new) | Reply rule and prompt hint lookup, placeholder rendering |
| `internal/mail/match.go` (new) | `CloseMatching`, `ListMatching` |
| `internal/mail/addresses.go` (new) | Address registry, delivery cursor, undelivered letters, removal of a module |
| `internal/moduleapi/mail.go`, `mail_close.go`, `mail_read.go`, `mail_addresses.go` (new) | The routes |
| `internal/modkit/client.go`, `module.go` | Client methods, `/deliver` handler |
| `internal/tasks/mailroom.go` (new), `mail_close_outbox.go` (new) | The mail interface Tasks uses, close intents |
| `internal/tasknotify/publisher.go`, `internal/taskgoal/*.go` | Send, close and read through the interface |
| `internal/modules/tasks/module.go`, `deliver.go` (new) | Manifest mail section, `/deliver` handler |
| `internal/daemon/tasks_module.go`, `phases.go` | Late-bound core client, wiring, removal of the ingress loop |

---

### Task 1: Follow-ups of pull request 1

**Files:**
- Modify: `internal/daemon/tasks_module_stop_test.go`
- Modify: `internal/gateway/embedded_down_test.go`
- Modify: `docs/docs/architecture/modules.mdx`

- [ ] **Step 1:** In `tasks_module_stop_test.go`, every connection opened by `holdCall` and read by `finalResponse` gets `conn.SetDeadline(time.Now().Add(20 * time.Second))` after the dial. When `d.stop` does not finish, the test calls `t.Fatalf` before it reads `steps` or `held`; both are guarded by one mutex.
- [ ] **Step 2:** In `TestEmbeddedModuleMarkedDownAnswersUnavailable`, add a case: `GET` of a stream route with `Connection: Upgrade` and `Upgrade: websocket` after `MarkEmbeddedDown` answers `503 module_unavailable` and the connection is not hijacked.
- [ ] **Step 3:** In `modules.mdx`, the paragraph on a leftover operator module says its record goes through preparation "at start, unless modules are off".
- [ ] **Step 4:** Run `go test ./internal/daemon -run TestGracefulStopKeepsAgentTaskCallsAnswered -count=20` and `go test ./internal/gateway -run TestEmbeddedModuleMarkedDown -count=1`. Expected: PASS. Run `cd docs && npm run doctor && npm run build`.
- [ ] **Step 5:** Commit: `daemon, gateway, docs: deadlines in the stop test, a stream route after the module is down`.

---

### Task 2: Manifest fields and permissions for mail

**Files:**
- Modify: `internal/modproto/manifest.go`, `internal/modproto/consts.go`
- Modify: `internal/core/modulehost/manifest.go`, `manifest_v2.go`, `permissions.go`, `tokens.go`, `host.go` (`moduleIdentity`)
- Create: `internal/core/modulehost/mailrules.go`
- Test: `internal/core/modulehost/manifest_v2_test.go`, `permissions_test.go`, `mailrules_test.go`

**Interfaces:**
- Produces:

```go
// internal/modproto/manifest.go
type MailV2 struct {
	Senders           []string   `json:"senders"`
	LegacyKeyPrefixes []string   `json:"legacy_key_prefixes,omitempty"`
	Kinds             []MailKind `json:"kinds,omitempty"`
	AddressSchemes    []string   `json:"address_schemes,omitempty"`
}
type MailKind struct {
	Kind       string         `json:"kind"`
	Reply      *MailReplyRule `json:"reply,omitempty"`
	PromptHint string         `json:"prompt_hint,omitempty"`
}
type MailReplyRule struct {
	Refuse *MailRefusal `json:"refuse,omitempty"`
}
type MailRefusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// internal/modproto/consts.go
const (
	PermMailSendAs    = "mail.send_as"
	PermMailClose     = "mail.close"
	PermMailRead      = "mail.read"
	PermMailAddresses = "mail.addresses"
)

// internal/core/modulehost/tokens.go: Identity gains
//   Kinds          []string // kinds of mail.kinds
//   AddressSchemes []string

// internal/core/modulehost/permissions.go
var CoreMailKinds = []string{"budget.warn", "schedule.fire"}
var CoreAddressSchemes = []string{"agent", "group", "module", "queue", "system", "user"}

// internal/core/modulehost/mailrules.go
// MailKindRule returns the rule a running or enabled module declares for kind.
func (h *Host) MailKindRule(kind string) (modproto.MailKind, bool)
```

- [ ] **Step 1: Write the failing validation tests** (table test `TestValidateV2MailKindsAndSchemes`). Cases and expected results:
  - kind `task.question` with a refusal `{code: "answer_on_task", message: "letter {letter.id} … {data.task_key}"}`: valid.
  - kind `message` (no dot), `Task.q`, an empty kind, a kind listed twice, a kind in `CoreMailKinds`: error naming the kind.
  - refusal code not matching `^[a-z][a-z0-9_]*$`, an empty message, a message or hint over 500 bytes, a hint with a line break, a placeholder other than `{letter.id}` or `{data.<name>}` with `<name>` matching `^[a-z][a-z0-9_]*$`: error.
  - `reply` present with `refuse` nil: error.
  - scheme `queue2`, `tickets`: valid with `mail.addresses`; without the permission: error. Scheme `Queue`, an empty scheme, a scheme in `CoreAddressSchemes`, a scheme listed twice: error.
  - permission `mail.close` or `mail.read` without `mail.kinds`: error.
  - a legacy key prefix ending in `-` (`tn-`): valid; a prefix ending in neither `:` nor `-`: error.
  - a protocol 1 manifest with `mail.kinds`: refused (add both fields to `hasV2Sections`).
- [ ] **Step 2:** Run `go test ./internal/core/modulehost -run TestValidateV2MailKindsAndSchemes -count=1`. Expected: FAIL (unknown fields, unknown permissions).
- [ ] **Step 3:** Implement the types, add the four permissions to `knownPermissions`, extend `validateV2Mail` with the rules of Step 1, mirror the fields in `modulehost.MailCaps` and in `Identity` (`moduleIdentity` fills them).
- [ ] **Step 4: Write the failing permission tests.** `CheckPermissions(m, false)` returns `403 permission_denied` naming `mail.send_as` and naming `mail.read`; `CheckPermissions(m, true)` accepts both; `mail.close`, `mail.addresses`, `mail.kinds` and `mail.address_schemes` are accepted for an external module.
- [ ] **Step 5:** Implement in `CheckPermissions`.
- [ ] **Step 6: Write the failing ownership tests** (`mailrules_test.go`): two modules that declare the same kind, or the same address scheme, cannot both be active — the second is refused by the same check and with the same error shape as a capability another installed module already declares (`checkCapabilities`); an embedded module takes part in the check. `MailKindRule("task.question")` returns the rule of an enabled module and `false` after `Disable`.
- [ ] **Step 7:** Implement the ownership check and `MailKindRule`. The rule set is read from the manifests of enabled modules and of embedded modules; no table stores it.
- [ ] **Step 8:** Run `go test ./internal/core/modulehost ./internal/modproto -count=1`. Expected: PASS.
- [ ] **Step 9:** Commit: `modulehost, modproto: mail kinds, address schemes and four mail permissions in the manifest`.

---

### Task 3: The core applies a kind's reply rule and prompt hint

**Files:**
- Create: `internal/mail/kinds.go`
- Modify: `internal/mail/mail.go`, `reply.go`; `internal/loop/runner.go` (`formatLetter`, runner config); `internal/daemon/phases.go`
- Modify: `internal/modules/tasks/module.go` (manifest `mail.kinds`)
- Test: `internal/mail/kinds_test.go`, `internal/mail/reply_test.go`, `internal/loop` prompt tests, `internal/modules/tasks/manifest_mail_test.go` (new)

**Interfaces:**
- Consumes: `(*modulehost.Host).MailKindRule` from Task 2.
- Produces:

```go
// internal/mail/kinds.go
// KindRules answers for the letter kinds that modules own.
type KindRules interface {
	MailKindRule(kind string) (modproto.MailKind, bool)
}
func (m *Mail) SetKindRules(r KindRules)
// RefusalFor returns the error a reply to l is refused with, or nil.
func (m *Mail) RefusalFor(l Letter) error
// PromptHint returns the hint line of l, or "" when its kind has none or a
// {data.*} placeholder of the hint is empty in l.
func (m *Mail) PromptHint(l Letter) string
```

The manifest of `internal/modules/tasks` declares these kinds, in this order: `task.question` with

```go
modproto.MailKind{
	Kind: "task.question",
	Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
		Code:    "answer_on_task",
		Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
	}},
	PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
}
```

then `task.answered`, `task.assigned`, `task.triage`, `task.goal`, `task.budget_exhausted` without a rule.

- [ ] **Step 1: Write the failing tests.**
  - `TestRefusalRendersPlaceholders`: with a rule set that holds the `task.question` rule above, `RefusalFor` of a letter `m-1` with `data.task_key = "DEV-1"` is an error with status 409, code `answer_on_task` and message `letter m-1 is a task question; answer it on the task: ttasks comment DEV-1 "<answer>"`; with no `task_key` the message ends `ttasks comment  "<answer>"` (an empty value, as today).
  - `TestPromptHintOmittedWithoutData`: `PromptHint` is `answer: ttasks comment DEV-1 "<answer>"` with the key and `""` without it, and `""` for a kind with no rule and when no rule set is installed.
  - Keep `TestReplyToTaskQuestionRefused`; make it install the rule set.
  - `TestTasksManifestMailKinds` in `internal/modules/tasks`: the manifest's kinds equal the list above, field by field.
- [ ] **Step 2:** Run `go test ./internal/mail ./internal/modules/tasks -run 'Refusal|PromptHint|TasksManifestMailKinds|ReplyToTaskQuestion' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement `kinds.go`. `Reply` calls `RefusalFor(orig)` where it compared the kind; the refusal keeps its place after the empty-text check and the recipient check. The refusal status is always `409`.
- [ ] **Step 4:** `formatLetter` in `internal/loop/runner.go` writes `"\n  " + hint` when `PromptHint` is not empty; the runner gets the function through its config. The daemon calls `c.mail.SetKindRules(pl.host)` and passes the hint function to the loop. Delete `mail.KindTaskQuestion` once nothing in the core reads it; the Tasks packages use their own literal.
- [ ] **Step 5:** Run `go test ./internal/mail ./internal/loop ./internal/commands ./internal/api ./internal/agentapi ./internal/modules/tasks -count=1 -p 2`. Expected: PASS, with the prompt goldens and `mail_golden_test.go` unchanged.
- [ ] **Step 6:** Commit: `mail, loop, modules/tasks: the reply rule and the prompt hint of task.question come from the manifest`.

---

### Task 4: Module API: send as a principal, close, read

**Files:**
- Modify: `internal/modproto/api.go`
- Create: `internal/mail/match.go`
- Modify: `internal/moduleapi/api.go`, `mail.go`; Create: `internal/moduleapi/mail_close.go`, `mail_read.go`
- Modify: `internal/modkit/client.go`; `internal/modules/scripts` (callers of `SendMail`)
- Test: `internal/mail/match_test.go`, `internal/moduleapi/mail_test.go`, `internal/modkit/client_test.go`

**Interfaces:**
- Produces:

```go
// internal/modproto/api.go
// Letter is the part of a letter a module reads. Its JSON names are those of
// mail.Letter.
type Letter struct {
	ID         string         `json:"id"`
	Seq        int64          `json:"seq"`
	From       string         `json:"from"`
	To         string         `json:"to"`
	Subject    string         `json:"subject"`
	Body       string         `json:"body"`
	Kind       string         `json:"kind"`
	Data       map[string]any `json:"data"`
	NeedsReply bool           `json:"needs_reply"`
	CreatedAt  string         `json:"created_at"`
	AnsweredAt string         `json:"answered_at"`
	CloseNote  string         `json:"close_note"`
	DeadAt     string         `json:"dead_at"`
	DeadReason string         `json:"dead_reason"`
}
type MailSendResponse struct {
	Letters []Letter `json:"letters"`
}
type MailCloseRequest struct {
	IDs           []string          `json:"ids,omitempty"`
	Kinds         []string          `json:"kinds,omitempty"`
	To            string            `json:"to,omitempty"`
	Data          map[string]string `json:"data,omitempty"`
	Author        []string          `json:"author,omitempty"`
	CreatedBefore string            `json:"created_before,omitempty"`
	Note          string            `json:"note"`
}
type MailCloseResponse struct {
	Closed int `json:"closed"`
}
type MailLettersQuery struct {
	To             string
	Kinds          []string
	State          string // "open" (default) or "any"
	IdempotencyKey string
	Newest         bool
	Limit          int
}
type MailLettersResponse struct {
	Letters []Letter `json:"letters"`
}

// internal/mail/match.go
type Match struct {
	IDs, Kinds, Author []string
	To                 string
	Data               map[string]string
	CreatedBefore      time.Time // zero: no bound
	OpenOnly           bool
	IdempotencyKey     string
	Newest             bool
	Limit              int
}
func (m *Mail) CloseMatching(match Match, note string) (int, error)
func (m *Mail) ListMatching(match Match) ([]Letter, error)

// internal/modkit/client.go: Core
SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) // was: error
CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error)
Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error)
// InboxFullLetter returns the dead letter a 409 inbox_full answer carries.
func InboxFullLetter(err error) (modproto.Letter, bool)
```

Routes (add to the `routes` table):

| Method and path | Permission | Request | Answer |
| --- | --- | --- | --- |
| `POST mail/close` | `mail.close` | `MailCloseRequest` | `MailCloseResponse` |
| `GET mail/letters` | `mail.read` | query `to`, `kinds` (comma list), `state`, `idempotency_key`, `order` (`oldest` default, `newest`), `limit` (1–500, default 100) | `MailLettersResponse` |

Rules:
- `mail/send`: `from` may also be any `agent:<name>` or `user:<login>` when the module holds `mail.send_as`. Without it the answer stays `403 forbidden`, `module X may not send as F`. The core's own sender check still answers `400 unknown_sender`.
- `mail/close`: at least one of `ids` and `kinds`, else `400 invalid_argument`. Every kind in `kinds` must be in the module's `mail.kinds`, else `403 forbidden` naming the kind. The statement always carries `kind IN (<the module's kinds>)`, so `ids` cannot close a letter of another kind. `note` is required and at most 200 bytes. A `data` key must match `^[a-z][a-z0-9_]*$`. `created_before` is RFC 3339. The call closes open letters only and is idempotent.
- `mail/letters`: `to` and `kinds` are required; every kind must be in the module's `mail.kinds`. `idempotency_key` goes through the same mapping as on send (`idempotencyKey(id, key)`), so a key with a legacy prefix matches unchanged.
- `Match.Author` matches the principal a letter speaks for: `data.from` when it is a non-empty string, else the sender. `CloseMatching` with `Kinds = ["task.question"]`, `To`, `Data = {"task_key": k}` and `Author` selects exactly the rows `CloseTaskQuestionsTx` selected; with `Kinds`, `To`, `Data = {"task_key": k}` and `CreatedBefore` exactly the rows of `CloseTaskNoticesTx`. Both set `answered_at` and `close_note` and nothing else.

- [ ] **Step 1: Write the failing mail tests** (`match_test.go`).
  - `TestCloseMatchingEqualsCloseTaskQuestions`: a fixture with question letters to two recipients, about two task keys, from two askers, one with `data.from` empty, one sent as `system:tasks` with `data.from` set, one already closed, one dead, one with invalid JSON in `data`. `CloseMatching` and `CloseTaskQuestionsTx` (run on a copy of the fixture) leave identical tables.
  - `TestCloseMatchingEqualsCloseTaskNotices`: the same comparison for the notice form, with a `created_at` bound that splits the fixture.
  - `TestCloseMatchingByIDsStaysInsideKinds`, `TestListMatchingOrderStateAndKey` (oldest and newest, open and any, by idempotency key).
- [ ] **Step 2:** Run `go test ./internal/mail -run 'CloseMatching|ListMatching' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement `match.go`. Each function runs one statement in its own transaction.
- [ ] **Step 4: Write the failing route tests** (`internal/moduleapi/mail_test.go`): `send` as `agent:dev` with and without `mail.send_as`; `send` as a missing agent answers `400 unknown_sender`; `close` without the permission, with a foreign kind, with neither `ids` nor `kinds`, with a bad `data` key; `close` twice returns the count and then `0`; `letters` without `to`, with a foreign kind, by a legacy-prefixed key; every route in `TestEveryRouteHasPermission`.
- [ ] **Step 5:** Implement the handlers. Extend `Sender` in `moduleapi.Config` to the interface the handlers need (`Send`, `CloseMatching`, `ListMatching`); the daemon passes `c.mail`.
- [ ] **Step 6: modkit.** Write `TestClientSendMailReturnsLetters`, `TestInboxFullLetter`, `TestClientCloseAndLetters` against the test server `client_test.go` already has; implement the three methods and `InboxFullLetter`; a test marshals a `mail.Letter` and unmarshals it into `modproto.Letter` and compares every field (put it in `internal/moduleapi`, which may import both). Update the scripts module for the new `SendMail` result.
- [ ] **Step 7:** Update the module API snapshot. Run `go test ./internal/mail ./internal/moduleapi ./internal/modkit ./internal/modules/... -count=1 -p 2`. Expected: PASS.
- [ ] **Step 8:** Commit: `moduleapi, mail, modkit: send as a principal, close and read letters of a module's kinds`.

---

### Task 5: Tasks sends and reads letters through the module API

**Files:**
- Create: `internal/tasks/mailroom.go`
- Modify: `internal/tasknotify/publisher.go`, `internal/taskgoal/reconciler.go`, `redelivery.go`, `store.go`
- Modify: `internal/modules/tasks/module.go` (manifest), `internal/core/modulehost/permissions.go` (`CoreMailSenders`)
- Modify: `internal/daemon/tasks_module.go`, `phases.go`
- Test: `internal/tasknotify/publisher_test.go`, `internal/taskgoal/*_test.go`, `internal/daemon/tasks_mail_test.go` (new), `internal/modules/tasks/manifest_mail_test.go`

**Interfaces:**
- Consumes: `modkit.Core` methods of Task 4.
- Produces:

```go
// internal/tasks/mailroom.go
// Mailroom is the mail service of the core as Tasks uses it. modkit.Core
// satisfies it.
type Mailroom interface {
	SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error)
	CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error)
	Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error)
}

// internal/modkit/client.go
// ErrCoreNotReady is returned by a Core that has no connection yet.
// IsUnreachable reports true for it.
var ErrCoreNotReady = errors.New("core is not ready")

// internal/daemon/tasks_module.go
// lateCore is the module's core client for workers that are built before the
// module has its token. bind sets it once.
type lateCore struct{ /* mutex, modkit.Core */ }
func (c *lateCore) bind(core modkit.Core)
```

Manifest of `internal/modules/tasks`:

```go
Permissions: []string{
	modproto.PermMailSend, modproto.PermMailSendAs, modproto.PermMailClose, modproto.PermMailRead,
},
Mail: modproto.MailV2{
	Senders:           []string{"system:budget", "system:goal", "system:tasks", "system:workflow"},
	LegacyKeyPrefixes: []string{"task-goal:", "tn-"},
	Kinds:             /* Task 3 */,
},
```

`modulehost.CoreMailSenders` becomes `system:proxy`, `system:schedule`, `system:tariboyd`.

Rules:
- `tasknotify.New` and `taskgoal.NewReconciler` take a `tasks.Mailroom` in place of the `Sender`. The daemon passes one `lateCore`; `startTasksModule` binds it to `modkit.NewClient(env.DaemonSocket, env.Token)` right after `AddEmbedded`.
- The publisher builds the same letter as `notificationLetter` builds today, as a `MailSendRequest`: `IdempotencyKey` is the outbox row id, `Notice` is `row.typ != "task.question"`. On `400 unknown_sender` it sends once more as `system:tasks`. On `400 unknown_recipient` it marks the row failed, as today. On `409 inbox_full` it marks the row published with the id of the letter in the answer (`modkit.InboxFullLetter`). On success it stores the id of the first letter.
- A call for which `modkit.IsUnreachable` is true is not an attempt: `attempts`, `next_attempt_at` and `last_error` do not change, the pass ends, and the next tick repeats it. It is logged at debug level.
- `goalLetter` builds a `MailSendRequest` with the same fields and key as today.
- `GoalDeliveryAllowed` keeps its `agents` query and takes the two mail facts from `Letters`: "an open `task.goal` letter exists" is `Letters({To, Kinds: ["task.goal"], State: "open", Limit: 1})`; the fallback for an empty `last_goal_delivery_at` is `created_at` of `Letters({To, Kinds: ["task.goal"], State: "any", Newest: true, Limit: 1})`. `letterSent` is `Letters({To, Kinds: ["task.goal"], State: "any", IdempotencyKey: key, Limit: 1})`.
- Neither package imports `internal/mail` after this task.

- [ ] **Step 1: Test harness.** Tests of `internal/tasks`, `internal/tasknotify` and `internal/taskgoal` need a real `tasks.Mailroom`: add `internal/moduleapi/moduleapitest` with `func NewCore(t *testing.T, st *store.Store, m *mail.Mail, id modulehost.Identity) modkit.Core`, which serves `moduleapi.New` on a unix socket under `testutil.ShortDir(t)` with a token for `id`, and `func TasksIdentity() modulehost.Identity`, the identity of the manifest above. `TestTasksIdentityMatchesManifest` in `internal/modules/tasks` compares `TasksIdentity()` with the identity the host derives from the module's manifest.
- [ ] **Step 2: Write the failing publisher tests.** Port the five tests of `publisher_test.go` to the harness without changing what they assert about the stored letters, and add:
  - `TestPublisherKeepsTheStoredKey`: the stored `idempotency_key` of a sent notification equals the outbox row id (`tn-…`), not `module:tasks:tn-…`.
  - `TestPublisherInboxFullMarksPublished`: with the recipient's inbox at its cap, the row is published with the id of the dead letter and one more `Flush` sends nothing.
  - `TestPublisherUnreachableCoreIsNotAnAttempt`: with an unbound `lateCore`-like stub returning `modkit.ErrCoreNotReady`, the row keeps `attempts = 0` and its `next_attempt_at`; after the core answers, the next `Flush` sends it.
- [ ] **Step 3:** Run `go test ./internal/tasknotify -count=1`. Expected: FAIL to compile, then FAIL.
- [ ] **Step 4:** Implement `mailroom.go`, the publisher, the manifest, `CoreMailSenders`, `lateCore` and the wiring. `TestCoreMailSendersCoverTheCoreCode` must not count the Tasks family directories as core code.
- [ ] **Step 5: Goal tests.** Port `reconciler_test.go` and `redelivery_test.go` to the harness; the assertion on the key `task-goal:worker:T-1:1:iter-7` stays. Add `TestGoalDeliveryAllowedReadsLettersThroughTheCore` (an open letter suppresses, a dead one does not, the cooldown falls back to the newest letter). Implement.
- [ ] **Step 6: Daemon test** `TestTaskNotificationSentThroughTheModuleAPI` in `internal/daemon/tasks_mail_test.go`: an isolated daemon; an operator assigns a task to an agent; the `mail` table gets one `task.assigned` letter whose sender is the customer principal and whose key is the outbox id; the first notification after start arrives within `testutil.WaitFor`'s default although the workers start before the listeners.
- [ ] **Step 7:** Run the boundary tests with `-update-boundary`: the imports `internal/taskgoal -> internal/mail` and `internal/tasknotify -> internal/mail` and the entries `internal/taskgoal/redelivery.go : mail` and `internal/taskgoal/store.go : mail` go away. Run `go test ./internal/tasknotify ./internal/taskgoal ./internal/tasks ./internal/core/modulehost ./internal/daemon ./internal/modules/... ./internal/loop -count=1 -p 2`. Expected: PASS.
- [ ] **Step 8:** Commit: `tasks: send notifications and Goal letters through the module API`.

---

### Task 6: Closes become intents

**Files:**
- Create: `internal/store/migrations/0082_task_mail_close_outbox.sql`, `internal/tasks/mail_close_outbox.go`
- Modify: `internal/tasks/events.go`, `comments.go`, `workflow_engine.go`, `dismiss_waits.go`, `orphan_waits.go`, `workflow_stall.go`, `service.go` (setters)
- Modify: `internal/tasknotify/publisher.go`; `internal/mail/reply.go` (delete `CloseTaskQuestionsTx`, `CloseTaskNoticesTx`); `internal/daemon/phases.go`
- Test: `internal/tasks/mail_close_outbox_test.go`, `comments_test.go`, `dismiss_waits_test.go`, `orphan_waits_test.go`, `stale_letters_test.go`, `workflow_engine_test.go`, `internal/tasknotify/publisher_test.go`

**Interfaces:**
- Consumes: `tasks.Mailroom`, `Mailroom.CloseMail`, `Mailroom.Letters`.
- Produces:

```sql
-- 0082_task_mail_close_outbox.sql
CREATE TABLE task_mail_close_outbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    request TEXT NOT NULL,            -- JSON of modproto.MailCloseRequest
    created_at TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT NOT NULL,
    last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_task_mail_close_outbox_due ON task_mail_close_outbox(next_attempt_at, id);
```

```go
// internal/tasks/mail_close_outbox.go
// enqueueMailCloseTx records a close to run after tx commits.
func enqueueMailCloseTx(ctx context.Context, tx *sql.Tx, req modproto.MailCloseRequest, now string) error
// FlushMailCloses runs the due closes in id order and returns how many ran.
// A row is deleted when its call succeeds.
func (s *TaskService) FlushMailCloses(ctx context.Context) (int, error)
func (s *TaskService) SetMailroom(room Mailroom)
// SetOutboxSignal sets the function Tasks calls after a commit that wrote a
// notification or a close.
func (s *TaskService) SetOutboxSignal(signal func())

// internal/tasknotify/publisher.go
func (p *Publisher) Signal() // wakes Run without waiting for the tick
```

Rules:
- `closeQuestionLettersTx` keeps its outbox `UPDATE` and replaces the mail call with `enqueueMailCloseTx(MailCloseRequest{Kinds: ["task.question"], To: recipient, Data: {"task_key": task.Key}, Author: askers, Note: note})`. Its four callers do not change.
- One pass of the publisher, in one goroutine and in this order: send the due notifications, then `FlushMailCloses`. The order is what keeps a question letter that was in flight from staying open: do not run the two in parallel and do not swap them.
- A failed close: `attempts + 1`, `next_attempt_at = now + 2^min(attempts, 8)` seconds, `last_error`; an unreachable core is not an attempt (as in Task 5).
- `closeIterationNoticesTx` calls `CloseMail` directly, before its transaction and not inside it: `{Kinds: kinds, To: recipient, Data: {"task_key": key}, CreatedBefore: end.FinishedAt, Note: "iteration-end:" + id}`. When the call fails it writes the same request as an intent in the transaction that updates the outbox, and `RecordIterationEnd` returns the error as it does today. The Goal reconciler must see the letter closed when the call succeeded, so this close is not made an intent first.
- `CloseStaleTaskLetters(ctx, agent)` reads `Letters({To: "agent:" + agent, Kinds: ["task.goal", "task.assigned", "task.answered"], State: "open", Limit: 500})`, decides for each letter from the task tables with the condition of today's statement (the task of `data.task_key` or of its alias is done or cancelled, is assigned to another principal, or is a workflow task that no pool owns or that is paused; a `task.answered` only when the recipient is the assignee), and closes the chosen letters with one `CloseMail({IDs: ids, Note: "task-not-assigned-work"})`. No letters: no close call. It returns the number closed.
- `internal/tasks` does not import `internal/mail` after this task and has no statement on `mail` in `workflow_stall.go`.

- [ ] **Step 1: Write the failing intent tests** (`mail_close_outbox_test.go`, with the harness of Task 5).
  - `TestAnswerClosesTheQuestionAfterFlush`: after `AddComment` the question letter is open and one intent exists; after `FlushMailCloses` the letter is closed with `task-comment:<id>` and the table is empty.
  - `TestCloseIntentSurvivesAFailedCall`: a `Mailroom` whose `CloseMail` fails once: the row stays with `attempts = 1`; the next due flush closes the letter; a third flush calls nothing.
  - `TestCloseIntentRunsOnceAcrossRestart`: a new `TaskService` on the same database flushes the intent left by the first.
  - `TestUnreachableCoreKeepsTheIntentUntouched`.
- [ ] **Step 2:** Run `go test ./internal/tasks -run 'Intent|AnswerClosesTheQuestion|UnreachableCore' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement the migration, `mail_close_outbox.go`, the setters and the change in `closeQuestionLettersTx`. A test that lists the tables of the store will name the new table: add it where the task tables are listed.
- [ ] **Step 4: Publisher.** `TestPassSendsBeforeItCloses`: an unpublished `task.question` row and a close intent for the same question exist together (the state after an answer that raced a send whose row the worker had already read — build it by inserting the intent while the outbox row is unpublished); one pass leaves the letter stored and closed. `TestSignalRunsAPassAtOnce`: after `Signal`, `Run` makes a pass without waiting a second (fake clock or a tick the test controls). Implement the pass order and `Signal`; the daemon wires `SetOutboxSignal(publisher.Signal)` and passes the service to the publisher for `FlushMailCloses`.
- [ ] **Step 5: Port the existing tests.** In `comments_test.go`, `dismiss_waits_test.go`, `orphan_waits_test.go`, `workflow_engine_test.go`, `workflow_pause_test.go` and the other files of `internal/tasks` that assert a closed question letter, run a flush before the assertion through one helper; the asserted notes and counts do not change.
- [ ] **Step 6: Stale and iteration-end closes.** Port `stale_letters_test.go` unchanged in what it asserts. Add `TestCloseStaleTaskLettersFollowsAnAlias`, `TestCloseStaleTaskLettersKeepsAnAnswerForAnotherAssignee`, `TestIterationEndCloseFallsBackToAnIntent` (the direct call fails, the error is returned, the next flush closes the letters). Implement; delete the two `CloseTask*Tx` functions and their tests in `internal/mail` (the comparison tests of Task 4 used them: replace each with fixed expected rows captured from the last run that had both).
- [ ] **Step 7: Daemon test** in `tasks_mail_test.go`: `TestAnswerOnTheTaskClosesTheLetterWithinAPass`: an agent asks the customer, the customer answers with the operator command, and `testutil.WaitFor` sees the question letter closed with `task-comment:<id>`.
- [ ] **Step 8:** Run the boundary tests with `-update-boundary` (the import `internal/tasks -> internal/mail` and `internal/tasks/workflow_stall.go : mail` go away). Run `go test ./internal/tasks ./internal/tasknotify ./internal/taskgoal ./internal/mail ./internal/loop ./internal/daemon ./internal/modules/... -count=1 -p 2` and `make tariboy-tasks-e2e`. Expected: PASS. If the e2e script reads a letter's state right after a comment, make it wait for the state instead of reading once.
- [ ] **Step 9:** Commit: `tasks: close letters by intent rows the notification worker runs`.

---

### Task 7: Module addresses and delivery in the core

**Files:**
- Create: `internal/store/migrations/0083_mail_addresses.sql`, `internal/mail/addresses.go`, `internal/moduleapi/mail_addresses.go`, `internal/core/modulehost/addressdelivery.go`
- Modify: `internal/mail/send.go` (`expand`, `closeOnArrival`), `internal/maintenance/maintenance.go` (`purgeMail`), `internal/modproto/api.go`, `internal/modkit/client.go`, `module.go`, `internal/core/modulehost/host.go` (`Remove`, start and stop of a module), `embedded.go`, `internal/daemon/phases.go`, `modules.go`
- Test: `internal/mail/addresses_test.go`, `internal/moduleapi/mail_addresses_test.go`, `internal/core/modulehost/addressdelivery_test.go`, `internal/modkit/deliver_test.go`, `internal/maintenance` tests

**Interfaces:**
- Produces:

```sql
-- 0083_mail_addresses.sql
CREATE TABLE mail_addresses (
    address TEXT PRIMARY KEY,
    module TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_mail_addresses_module ON mail_addresses(module);
CREATE TABLE mail_address_cursors (
    module TEXT PRIMARY KEY,
    delivered_seq INTEGER NOT NULL
);
```

```go
// internal/mail/addresses.go
func (m *Mail) SetAddresses(module string, addresses []string) error // replaces the module's set
func (m *Mail) AddAddress(module, address string) error             // idempotent for the owner
func (m *Mail) RemoveAddress(module, address string) error
func (m *Mail) Position() (int64, error)                            // the highest seq, 0 when empty
func (m *Mail) Undelivered(module string, limit int) ([]Letter, error)
func (m *Mail) MarkDelivered(module string, seq int64) error        // never moves back
// RemoveModule deletes the module's addresses and cursor and marks its
// undelivered letters dead with reason DeadModuleRemoved.
func (m *Mail) RemoveModule(module string) (dead int, err error)
const DeadModuleRemoved = "module_removed"
// UndeliveredSQL is true for a mail row a module has not received yet.
const UndeliveredSQL = `(mail.seq > COALESCE((SELECT c.delivered_seq FROM mail_address_cursors c
	JOIN mail_addresses a ON a.module = c.module WHERE a.address = mail.recipient), 0)
	AND EXISTS (SELECT 1 FROM mail_addresses a WHERE a.address = mail.recipient))`

// internal/modproto/api.go
type MailAddressesRequest struct { Addresses []string `json:"addresses"` }
type MailAddressRequest struct { Address string `json:"address"` }
type MailAddressesResponse struct { Addresses int `json:"addresses"` }
type MailPositionResponse struct { Seq int64 `json:"seq"` }
type DeliverRequest struct { Letter Letter `json:"letter"` }

// internal/modkit
// Module gains:
//   Deliver func(ctx context.Context, l modproto.Letter) error // POST /deliver
// Core gains:
SetMailAddresses(ctx context.Context, addresses []string) error
AddMailAddress(ctx context.Context, address string) error
RemoveMailAddress(ctx context.Context, address string) error
MailPosition(ctx context.Context) (int64, error)

// internal/core/modulehost
type AddressMail interface {
	Undelivered(module string, limit int) ([]mail.Letter, error)
	MarkDelivered(module string, seq int64) error
}
// HostConfig gains AddressMail AddressMail and OnModuleRemoved func(name string).
func (h *Host) WakeAddressDelivery()
```

Routes:

| Method and path | Permission | Request | Answer |
| --- | --- | --- | --- |
| `PUT mail/addresses` | `mail.addresses` | `MailAddressesRequest` | `MailAddressesResponse` |
| `POST mail/addresses` | `mail.addresses` | `MailAddressRequest` | `MailAddressesResponse` |
| `DELETE mail/addresses/{address}` | `mail.addresses` | — | `MailAddressesResponse` |
| `GET mail/position` | `mail.addresses` | — | `MailPositionResponse` |

Rules:
- An address is `<scheme>:<name>` with `<scheme>` in the module's `mail.address_schemes` and `<name>` matching `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`; otherwise `400 invalid_argument`. An address another module owns: `409 address_taken`. `PUT` is limited to 10 000 addresses.
- The first address a module registers creates its cursor at `Position()`: no earlier letter can be for it. A cursor that exists is kept.
- `expand` in `internal/mail/send.go`: a recipient whose scheme is none of `agent`, `user`, `module`, `system`, `group` and `queue` is accepted when `mail_addresses` holds it and refused with `unknown_recipient` otherwise. The scheme `queue` keeps today's check in this task. A letter to a module address is stored closed on arrival, as a letter to a queue is today.
- Delivery: for each module that is running and declares an address scheme, one goroutine reads `Undelivered(module, 50)` in `seq` order, sends each letter to the module's `POST /deliver` as `{"letter": …}` with a 10-second limit, and calls `MarkDelivered` after a `2xx`. On any other answer or an error it stops the batch, logs a warning, and tries again after a wake or 5 seconds. A letter is never marked dead for failed deliveries and its `attempts` do not change. The goroutine starts when the module starts running (process or embedded) and stops with it.
- The daemon's mail event hook calls `WakeAddressDelivery` for a letter whose recipient scheme is not one of the core's.
- `purgeMail` uses `NOT ` + `mail.UndeliveredSQL` beside today's condition (which stays until Task 8).
- `Host.Remove` calls `OnModuleRemoved(name)` after the record is deleted; the daemon wires it to `mail.RemoveModule`. `Disable` changes nothing: the addresses stay, letters are accepted and wait.

- [ ] **Step 1: Write the failing mail tests** (`addresses_test.go`): set, add, remove; `address_taken`; the first address starts the cursor at the current position; a letter to a registered address is stored closed and returned by `Undelivered` in `seq` order; `MarkDelivered` never moves back; a letter to an unregistered address of a foreign scheme is `unknown_recipient`; `RemoveModule` marks the undelivered letters dead with `module_removed`, leaves the delivered ones, and a later send to the address is `unknown_recipient`; `TestPurgeKeepsUndeliveredLetters` (an old closed letter to a module address past the cursor survives `purgeMail`, one before the cursor does not).
- [ ] **Step 2:** Run `go test ./internal/mail ./internal/maintenance -run 'Address|Undelivered|RemoveModule|PurgeKeeps' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement the migration, `addresses.go`, the `expand` and `closeOnArrival` changes and the purge condition.
- [ ] **Step 4: Routes.** Failing tests: each route without the permission; an address of a scheme the module does not declare; `PUT` replaces; `POST` twice is one address; `DELETE` of a missing address answers `0`; `position` equals the highest `seq`. Implement, update the module API snapshot.
- [ ] **Step 5: modkit.** `TestModuleServesDeliver`: a `Module` with `Deliver` answers `POST /deliver` with `200` on nil and `500` on an error; without `Deliver` the route answers `404`. Client tests for the four methods. Implement.
- [ ] **Step 6: Delivery.** Failing tests in `addressdelivery_test.go` with a `modkit` module served on a real socket: letters arrive in `seq` order; a `500` on the second letter stops the batch, the cursor stays at the first, the retry delivers the second and the third; a module that is not running receives nothing and its letters wait; `WakeAddressDelivery` delivers without the 5-second wait (the test controls the fallback timer through the existing `SinkAfter`-style seam); `Remove` calls `OnModuleRemoved`; concurrent wakes never move the cursor back. Implement.
- [ ] **Step 7:** Run `go test ./internal/mail ./internal/moduleapi ./internal/modkit ./internal/core/modulehost ./internal/maintenance ./internal/daemon -count=1 -p 2`. Expected: PASS.
- [ ] **Step 8:** Commit: `mail, modulehost, moduleapi: addresses a module registers and delivery of their letters`.

---

### Task 8: Queues become addresses of the tasks module

**Files:**
- Create: `internal/store/migrations/0084_task_queue_addresses.sql`, `internal/modules/tasks/deliver.go`
- Modify: `internal/tasks/mailroom.go`, `admin.go` (`CreateQueue`, `EnsureDefaultQueue`), `workflow_triggers.go`, `internal/modules/tasks/module.go`
- Modify: `internal/mail/mail.go` (`Directory`), `send.go`, `storedir/storedir.go`, `internal/core/modulehost/permissions.go` (`CoreAddressSchemes`), `internal/maintenance/maintenance.go`, `internal/daemon/daemon.go`, `phases.go`, `tasks_module.go`
- Test: `internal/tasks/workflow_triggers_test.go`, `internal/tasks/queue_addresses_test.go` (new), `internal/modules/tasks/deliver_test.go` (new), `internal/store` migration test, `internal/daemon/tasks_mail_test.go`

**Interfaces:**
- Consumes: Task 7.
- Produces:

```sql
-- 0084_task_queue_addresses.sql
INSERT OR IGNORE INTO mail_addresses(address, module, created_at)
    SELECT 'queue:' || prefix, 'tasks', created_at FROM task_queues;
INSERT OR IGNORE INTO mail_address_cursors(module, delivered_seq)
    SELECT 'tasks', last_message_sequence FROM task_workflow_ingress_state WHERE singleton = 1;
```

```go
// internal/tasks/mailroom.go: Mailroom gains
SetMailAddresses(ctx context.Context, addresses []string) error
AddMailAddress(ctx context.Context, address string) error
MailPosition(ctx context.Context) (int64, error)

// internal/tasks
// SyncQueueAddresses registers queue:<prefix> for every queue.
func (s *TaskService) SyncQueueAddresses(ctx context.Context) error
// DeliverQueueLetter applies the triggers of the letter's queue to it.
func (s *WorkflowEngine) DeliverQueueLetter(ctx context.Context, l modproto.Letter) error
```

Manifest: `Permissions` gains `modproto.PermMailAddresses`; `Mail.AddressSchemes: []string{"queue"}`; the module sets `Module.Deliver`. `modulehost.CoreAddressSchemes` loses `queue`.

Rules:
- `CreateQueue` and `EnsureDefaultQueue` call `AddMailAddress("queue:" + prefix)` after their transaction commits. A failed call sets a flag that makes the notification worker's next pass call `SyncQueueAddresses` until it succeeds; the queue command itself succeeds. The worker also calls `SyncQueueAddresses` once at start, waiting for the core with `modkit.WaitForCore`.
- `DeliverQueueLetter` builds the `ApplyWorkflowObservationInput` that `ReconcileWorkflowObservations` builds today from a `mail` row (`Sequence` = `l.Seq`, `EventID` = `l.ID`, `Queue` = the address without `queue:`, `EventAt` = `l.CreatedAt`, the rest alike) and applies it. A letter to a queue without triggers is accepted and does nothing. Applying is idempotent by the letter id through the existing key `workflow-trigger:<trigger id>:<letter id>`.
- `CreateQueueWorkflowTrigger` takes `created_after_sequence` from `MailPosition`, read before its transaction opens. A letter committed before the command was called never fires the new trigger.
- Delete: `ReconcileWorkflowObservations`, `advanceWorkflowIngressIfNoTargets`, `runWorkflowObservationReconciler` and its worker, `WorkflowIngressEnabled` and the `tk.ingress` signal, `WorkflowLetterRetainedSQL` and its use in `purgeMail`, `Directory.QueueExists` and its SQL, the `queue` case of `expand`. Tasks no longer writes `task_workflow_ingress_state.last_message_sequence`; the column stays until the tables move.
- `internal/tasks/workflow_triggers.go` has no statement on `mail`; `internal/mail/storedir/storedir.go` has none on `task_queues`.

- [ ] **Step 1: Write the failing migration test** in `internal/store`: a database at migration 0083 with two queues and `last_message_sequence = 7` has, after 0084, the addresses `queue:<A>` and `queue:<B>` owned by `tasks` and a `tasks` cursor at 7; a database without queues has no address.
- [ ] **Step 2: Write the failing Tasks tests.**
  - `TestCreateQueueRegistersItsAddress`, `TestFailedAddressCallIsRepairedByTheNextPass` (`queue_addresses_test.go`).
  - Port `workflow_triggers_test.go`: each test that inserted a letter and called `ReconcileWorkflowObservations` now sends the letter and calls `DeliverQueueLetter` with it (one helper). Keep every assertion on which trigger fires and on the created task. `TestTriggerActivationSequenceExcludesEarlierCommittedLetter`, `TestReconcileWorkflowObservationsUsesCommitSequenceNotTimestampOrID` and `TestQueueWorkflowTriggerCreatesFlexibleTaskIdempotently` stay with their meaning (the last delivers the same letter twice). The three cursor tests (`…RecoversCommittedLetter`, `…NeverRegressCursor`, `TestZeroTargetCursorAdvanceSerializesAgainstTargetCreation`) are covered by Task 7's delivery tests: delete them and say so in the commit message.
  - `TestDeliverRouteAppliesATrigger` in `internal/modules/tasks`: `POST /deliver` on the module's handler creates the task; a second identical post creates nothing.
- [ ] **Step 3:** Run `go test ./internal/store ./internal/tasks ./internal/modules/tasks -run 'Migration|Queue|Trigger|Deliver' -count=1`. Expected: FAIL.
- [ ] **Step 4:** Implement the migration, the manifest change, `deliver.go`, the Tasks functions, the deletions and the wiring.
- [ ] **Step 5: Daemon test** `TestQueueLetterCreatesATaskThroughDelivery` in `tasks_mail_test.go`: an isolated daemon with a queue and a trigger; a letter sent to `queue:<prefix>` with the operator mail command is stored closed and a task appears; after a daemon restart a second letter creates a second task and the first is not applied again. `TestNewQueueIsAddressableAtOnce`: a letter to a queue created a moment earlier is accepted.
- [ ] **Step 6:** Run the boundary tests with `-update-boundary` (`internal/tasks/workflow_triggers.go : mail` and `internal/mail/storedir/storedir.go : task_queues` go away; an import of `internal/tasks` by `internal/maintenance` goes away if the purge was its only use). Run `go test ./internal/... -count=1 -p 2` in the background with output to a file, then `make tariboy-tasks-e2e`. Expected: PASS.
- [ ] **Step 7:** Commit: `tasks, mail: a queue is an address of the tasks module; its letters arrive at /deliver`.

---

### Task 9: Documentation and the numbers

**Files:**
- Modify: `docs/docs/architecture/modules.mdx`, `docs/docs/architecture/messaging.mdx`, `docs/docs/reference/mail.md`, `docs/docs/security-controls.mdx`, `docs/docs/development.mdx`, `docs/docs/modules/index.mdx` (if it lists manifest fields or permissions)
- Modify: `docs/superpowers/specs/2026-12-08-tasks-module-design.md` («Решения автора»)

- [ ] **Step 1: `modules.mdx`.** Manifest fields `mail.kinds` and `mail.address_schemes` with their rules and the placeholders; the four permissions in the permissions table with who may hold them; the routes `mail/close`, `mail/letters`, `mail/addresses` (three) and `mail/position` in the routes table with their requests, answers and errors; a section "Letters to a module address" (registration, the cursor, order, retry, what `module disable` and `module rm` do); `mail.send_as` in the `mail/send` paragraph; the install checks table; the tasks module section says which mail parts it now owns. Correct the sentence that `system:budget`, `system:goal`, `system:tasks` and `system:workflow` are senders of the core.
- [ ] **Step 2: `messaging.mdx` and `reference/mail.md`.** The `queue:<prefix>` row of the principals table (a registered address of the tasks module), the `answer_on_task` sentence (the rule comes from the module that owns the kind), "When a letter closes" (the question closes within a pass of the tasks worker, not in the transaction of the answer), the retention sentence, the queue triggers section (delivery at `/deliver` in place of the ingress reading `mail.seq`), the producers table, the errors table (`address_taken`).
- [ ] **Step 3: `security-controls.mdx`.** `mail.send_as` and `mail.read` are core-only and why; a module closes and reads only letters of its own kinds.
- [ ] **Step 4: `development.mdx`.** "The tasks module": the test harness `moduleapitest`, the close intents and the rule on the pass order.
- [ ] **Step 5: The design.** Under «Решения автора», add the decisions of this plan (see "Decisions of this plan" below), in Russian.
- [ ] **Step 6:** Run the benchmarks of `internal/modules/tasks` as in pull request 1 and record the medians for the pull request description; add `BenchmarkNotificationSend` (one outbox row to a stored letter, direct `mail.Send` against the module API) and `BenchmarkCloseStaleTaskLetters` (an agent with an empty inbox: the cost every message peek of the loop now pays) and record them.
- [ ] **Step 7:** Run `cd docs && npm run doctor && npm run build`, then `make check` in the background. Expected: `check ok`.
- [ ] **Step 8:** Commit: `docs: mail of the tasks module — kinds, closes, addresses and delivery`.

---

## Decisions of this plan

The design leaves the form of the mechanisms to the plan. These choices refine it without changing its decisions:

1. `mail/close` takes `kinds` (a list), `ids`, `author` and `created_before` beside `to`, `data` and `note`. Today's three closes select by several kinds, by the asker (`data.from`, else the sender), by a time bound and, for stale notices, letter by letter; the fields make each of them one exact call.
2. A letter to a module address stays "stored closed", as a queue letter is today, and delivery is tracked by one cursor per module over `mail.seq`. This is today's ingress cursor moved into the core: the same order, the same head-of-line retry, and the Sent view of the sender does not change.
3. The iteration-end close and the stale-notice close are direct calls, not intents: the loop and the Goal reconciler read the result at once. Only closes that shared a transaction with a task write become intents.
4. `GET mail/position` exists so that a new trigger starts after the letters already committed, as `MAX(seq)` inside the transaction did. The position is now read just before the transaction, so a letter committed during the command may fire the new trigger.
5. A legacy key prefix may end in `-`: the outbox key is `tn-<hex>` and must be stored unchanged.
6. `mail.read` and `mail.close` are limited to the module's own kinds.
7. The reply-rule message and the prompt hint take the placeholders `{letter.id}` and `{data.<name>}`.
8. The migration that creates the `tasks` addresses and cursor reads `task_queues` and `task_workflow_ingress_state` once. It is the only place where the core reads a task table for mail after this pull request.
9. The standing prompt sentence "A task.question is answered on its task, not by mail; the letter closes itself." stays core text until the prompt slots of pull request 4.
