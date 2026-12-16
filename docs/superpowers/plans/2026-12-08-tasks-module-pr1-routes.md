# Tasks Module, PR 1 (Embedded Module and Task Routes Through the Gateway) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The 58 `tasks.*` operator commands, `GET /api/tasks/ws` and `POST /tools/tasks/{action}` are declared in a protocol 2 manifest and reached only through the module gateway, served by a module that still runs inside `tariboyd` (an "embedded module"), with every HTTP contract unchanged.

**Architecture:** A new package `internal/modules/tasks` builds a `modkit.Module` over the existing `tasks.Service`. The module host learns an embedded module: a manifest, a real unix socket and a real module token, but no executable and no record. The daemon serves the module's handler on that socket with `modkit.Serve` and activates its manifest in the gateway through the same path a module process uses. The gateway learns stream raw routes (WebSocket upgrade, query token, origin check) and a per-command body limit.

**Tech Stack:** Go 1.26, `net/http`, `httputil.ReverseProxy`, `github.com/coder/websocket` (already a dependency), SQLite through the repository's driver.

**Spec:** `docs/superpowers/specs/2026-12-08-tasks-module-design.md` (Russian; sections «Встроенный модуль», «Маршруты (PR 1)», «Как измеряется прогресс»). It continues `docs/superpowers/specs/2026-12-07-core-and-modules-design.md`. The shipped platform is described in `docs/docs/architecture/modules.mdx`. Read all three before any task.

## Global Constraints

- Follow `AGENTS.md`: read `README.md`, `docs/docs/development.mdx` and the routed documents before editing; TDD (failing test first); `rg` for search; no version bump; no attribution trailers in commits; never touch `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`; every test daemon gets its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR`.
- Go tests: databases from `internal/store/storetest`; `testutil.IsolateEnv()` in `TestMain` of packages that start a daemon, a manager or the CLI; `testutil.WaitFor` instead of sleeps; `t.Parallel()` unless a comment says why not; socket paths from `testutil.ShortDir(t)`.
- `internal/commands/testdata/openapi.json` and `ui/src/lib/api-types.generated.ts` must not change by one byte. `TestOpenAPISnapshot` is run without `-update-openapi`; a diff is a defect in the code, never a reason to regenerate.
- The module API snapshot `internal/moduleapi/testdata/openapi.json` does not change in this PR (no module API route is added).
- Component schema names are Go type names. Every result type that moves keeps its name: `TaskQueueList`, `TaskCommentList`, `TaskRelationList`, `TaskRelationDeleted`, `TaskEventList`, `TaskAgentPoolDeleted`, `TaskAgentPoolList`, `TaskTriggerList`, `TaskTriggerDeleted`, `TaskArtifactList`, `TaskArtifactHistory`, `TaskScriptRunList`, `TaskRunLog`, `TaskQueueWorkflowCleared`, `TaskQueueSecretSet`, `TaskQueueSecretList`, `TaskQueueValueRemoved`, `TaskQueueEnvSet`, `TaskQueueEnvList`, `TaskQueueSourceList`, `TaskActivityRow`, `TaskActivityTotals`, `TaskActivityAgent`, `TaskActivityReport`.
- Error envelopes stay byte-identical: status, `code`, `message`, `details`. An unexpected error of a task command is `500`, code `internal`, message `internal error, see daemon log`, and is logged to the daemon logger with the command path as `scope`.
- Fixed strings: module name `tasks`; capability `tasks`; agent route prefix `/tools/tasks/`; stream route `GET /api/tasks/ws`; manifest fields `stream` (raw route) and `max_body_bytes` (command HTTP route); refusal code `module_embedded` (409) with message `module <name> is part of the daemon in this version`; existing codes `module_unavailable` (503), `capability_disabled` (404), `forbidden_origin` (403), `too_large` (413), `bad_json` (400).
- Never call across the module boundary while holding a database transaction or the write connection: the daemon has one write connection and such a call blocks itself.
- Protocol 1 modules and the `scripts` module keep working unchanged.
- Complexity gates apply (`gocyclo` 25, `gocognit` 65): split functions, never raise a limit.
- Commit after every task with a message in the repository's style (`area: what changed`), written to a file and passed with `git commit -F`.
- Run git commands one at a time as plain commands. Do not push.

## Review Focus

1. A WebSocket client of `/api/tasks/ws` while the module handler ends or never answers: the client gets `503 module_unavailable` within the header limit or a closed socket, never a hung connection and never a `500`. (Tasks 1, 5)
2. A task error with `details` (`tasks.Error.WithData`) from an operator command and from `/tools/tasks/{action}`: the envelope is byte-identical to today's, `details` included. (Tasks 2, 4, 5)
3. Parameters after the JSON hop: an integer sent as a query string, a list sent as a comma-separated string or as a JSON array, an omitted optional value and a `revision` of `0` give the same result as before the move. (Tasks 2, 4)
4. A browser page of a foreign origin opens the stream route without a token: `403 forbidden_origin` before the module is called; `?token=` on a module raw route that is not a stream route is not accepted as a credential. (Task 1)
5. The daemon starts over a leftover `<modules>/tasks/` directory, a stale socket in the old layout, or an operator-installed module record named `tasks`: the embedded module still serves, and the leftover record does not start. (Tasks 3, 6)
6. A body of 600 KiB to `tasks.queue.secret.set` is refused with `413 too_large` by the gateway. (Tasks 1, 6)

---

### Task 1: Gateway stream raw routes and per-command body limit

**Files:**
- Modify: `internal/modproto/api.go` (wire types)
- Modify: `internal/core/modulehost/manifest_v2.go` (validation)
- Modify: `internal/gateway/backend.go`, `internal/gateway/commands.go`, `internal/gateway/operator.go`
- Modify: `internal/api/gateway.go`, `internal/api/listen.go`, `internal/api/server.go`
- Test: `internal/gateway/stream_test.go` (new), `internal/gateway/commands_test.go`, `internal/core/modulehost/manifest_v2_test.go`, `internal/api/authquery_test.go`, `internal/api/gateway_test.go`
- Docs: `docs/docs/architecture/modules.mdx` (manifest fields, "Raw routes and agent routes"), `docs/docs/security-controls.mdx` (query token and origin check apply to module stream routes)

**Interfaces:**
- Produces:
  - `modproto.RawRoute.Stream bool` with tag `json:"stream,omitempty"`.
  - `modproto.HTTPRoute.MaxBodyBytes int64` with tag `json:"max_body_bytes,omitempty"`.
  - `func (g *gateway.Gateway) StreamRoute(r *http.Request) bool`: true when `r` matches a raw route of an active module declared with `stream: true`.
  - `api.Gateway` interface gains `StreamRoute(r *http.Request) bool`.
  - `api.AuthMiddleware(token string, queryToken func(*http.Request) bool, next http.Handler) http.Handler`: `queryToken` (may be nil) adds routes that accept `?token=`.

- [ ] **Step 1: Write the failing tests**

`internal/gateway/stream_test.go`, a module served by a real `http.Server` on a unix socket (`gateway.NewSocketBackend`), with a `coder/websocket` echo handler on `GET /api/demo/ws`:

```go
func TestStreamRouteUpgradesThroughTheGateway(t *testing.T)
// dial ws through an httptest server whose handler is the gateway;
// write "ping", read "ping"; the module saw X-Tariboy-Caller=operator,
// X-Tariboy-Principal=user:customer and no "token" query parameter.

func TestStreamRouteAnswers503WhenTheModuleIsGone(t *testing.T)
// socket file removed: the handshake request gets 503 module_unavailable.

func TestStreamRouteReportsOnlyDeclaredStreamRoutes(t *testing.T)
// StreamRoute is true for GET /api/demo/ws, false for a raw route without
// stream, false for a command route, false after Deactivate.
```

`internal/gateway/commands_test.go`: `TestCommandBodyLimitComesFromTheManifest`: a manifest command with `http.max_body_bytes: 16` and a 64-byte JSON body gives `413 too_large` and the module is not called; without the field a 64-byte body passes.

`internal/core/modulehost/manifest_v2_test.go`: a negative `max_body_bytes` is rejected; `stream: true` on a method other than `GET` is rejected; both fields round-trip through `ParseManifest`.

`internal/api/authquery_test.go`: with a gateway whose `StreamRoute` is true for `/api/demo/ws`, `?token=<token>` authenticates that path and does not authenticate `/api/demo/other`. The `/events`, `/terminal` and `/api/tasks/ws` cases stay as they are in this task (the core still serves the task stream until Task 6).

`internal/api/gateway_test.go`: an unauthenticated request with `Origin: https://evil.example` to a stream route is `403 forbidden_origin` and the gateway's `ServeGateway` is not called; the same request to a non-stream gateway route is passed on.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/gateway ./internal/core/modulehost ./internal/api -run 'Stream|BodyLimit|QueryToken|ManifestV2' -count=1`
Expected: compile errors for the new fields and methods.

- [ ] **Step 3: Implement**

- `backendTransport.RoundTrip`: when the backend's response body is an `io.ReadWriteCloser`, return a wrapper that also forwards `Write`, so `httputil.ReverseProxy` can switch protocols; the header timer is stopped as today.
- `registryCommand`: copy `MaxBodyBytes` into `registry.HTTPRoute.MaxBodyBytes`.
- `Gateway.rebuild`: keep the set of stream route patterns of the active modules; `StreamRoute` matches against it without locking `g.mu` on the request path (use the same atomic table style as `routes`).
- `api.Server`: in the catch-all that calls the gateway, when `StreamRoute(r)` is true run `rejectUntrustedOrigin` first. Pass a method value that asks the current gateway to `AuthMiddleware`. The literal `/api/tasks/ws` in `AuthMiddleware` stays in this task; Task 6 removes it.
- Manifest validation as the tests state.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/gateway ./internal/core/modulehost ./internal/api ./internal/modproto -count=1`
Expected: PASS.

- [ ] **Step 5: Document and commit**

Update the manifest field table and the raw route section of `modules.mdx` (`stream`, `max_body_bytes`, what the core does for a stream route) and the modules section of `security-controls.mdx`.

```bash
git add internal/modproto internal/core/modulehost internal/gateway internal/api docs/docs
git commit -F <message file>   # gateway: stream raw routes and a body limit per module command
```

---

### Task 2: modkit error details, parameter readers and an explicit-configuration entry point

**Files:**
- Modify: `internal/modkit/envelope.go`, `internal/modkit/module.go`
- Create: `internal/modkit/params.go`
- Test: `internal/modkit/envelope_test.go`, `internal/modkit/params_test.go`, `internal/modkit/module_test.go`

**Interfaces:**
- Produces:
  - `modkit.Error` gains `Data map[string]any`; `WriteError` writes it as `error.details` when it is not empty, exactly as `api.WriteErrData` does.
  - `type Params map[string]any` with `String(key string) string`, `Trimmed(key string) string`, `OptString(key string) *string`, `Int64(key string) int64`, `Strings(key string) []string`, `Has(key string) bool`, `Decode(key string, out any) error`. Behaviour is that of `registry.Params` (`internal/registry/params.go`), value for value.
  - `type ServeConfig struct { Name, Socket, Workdir, DaemonSocket, Token string; Handshake io.Writer; OnListening func() }`.
  - `func Serve(ctx context.Context, m *Module, start func(context.Context, Env) error, cfg ServeConfig) error`: what the unexported `run` does today. A nil `Handshake` prints no handshake line. `OnListening`, when set, is called once the socket listens and before `start` runs. `Run` reads the environment into a `ServeConfig` with `Handshake: os.Stdout`.

- [ ] **Step 1: Write the failing tests**

```go
func TestWriteErrorCarriesDetails(t *testing.T)
// Error{Status: 409, Code: "conflict", Msg: "m", Data: map[string]any{"missing": []string{"a"}}}
// body == `{"error":{"code":"conflict","details":{"missing":["a"]},"message":"m"},"ok":false}` + "\n"
// and the same bytes api.WriteErrData writes for the same values (compare with an httptest recorder).

func TestWriteErrorOmitsEmptyDetails(t *testing.T) // no "details" key for nil and for an empty map

func TestParamsMatchRegistryParams(t *testing.T)
// table over float64(3), 3, int64(3), "3", " 3 ", 3.5, true, "a, b,,c", []any{"a"," b "},
// []string{"x"}, nil, map[string]any{}: every method of modkit.Params returns what the same
// method of registry.Params returns for the same key and value.

func TestServeWithoutHandshakeCallsOnListening(t *testing.T)
// Serve with Handshake nil: OnListening fires, GET /health over the socket answers 200,
// cancelling ctx returns nil and removes nothing but the lock.
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/modkit -run 'Details|ParamsMatch|ServeWithout' -count=1`
Expected: compile errors.

- [ ] **Step 3: Implement** the three additions. `params.go` is a copy of the registry's semantics, not an import of `internal/registry` (the import guard forbids it in non-test files; the test may import it).

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/modkit ./internal/modules/... -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/modkit
git commit -F <message file>   # modkit: error details, parameter readers and Serve with explicit configuration
```

---

### Task 3: Embedded modules in the module host

**Files:**
- Create: `internal/core/modulehost/embedded.go`
- Modify: `internal/core/modulehost/host.go`, `internal/core/modulehost/modules.go`, `internal/core/modulehost/lifecycle.go`
- Test: `internal/core/modulehost/embedded_test.go`

**Interfaces:**
- Consumes: `HostConfig.OnModuleState`, `HostConfig.Tokens`, `CheckPermissions(m, true)`, `Manifest.Validate`.
- Produces:
  ```go
  // EmbeddedEnv is what the daemon serves an embedded module with.
  type EmbeddedEnv struct{ Name, Socket, Workdir, DaemonSocket, Token string }

  // AddEmbedded registers a module the daemon serves in its own process. It
  // validates m as a core module's manifest, creates <modules>/<name>/ and its
  // workdir with mode 0700, and mints the module token. The module is not
  // running yet.
  func (h *Host) AddEmbedded(m Manifest) (EmbeddedEnv, error)

  // ServeEmbedded marks the module running and activates it
  // (OnModuleState(m, true)). An activation error is returned and the module
  // stays not running.
  func (h *Host) ServeEmbedded(name string) error

  // StopEmbedded withdraws the module (OnModuleState(m, false)), revokes its
  // token and marks it stopped. An unknown name is a no-op.
  func (h *Host) StopEmbedded(name string)

  // ErrEmbedded answers a lifecycle command on an embedded module.
  func ErrEmbedded(name string) error // api.UserError{Code: "module_embedded", Status: 409, Msg: "module <name> is part of the daemon in this version"}
  ```
- Behaviour of existing entry points for an embedded name:
  - `RunningSocket`, `Hook`: work while it is running (branch in `socketIfRunning`).
  - `Modules()`: lists it with `Enabled: true`, `Bundled: true`, `Running` from its state, manifest from memory.
  - `List()`: entry `name`, `version` (manifest version), `types: []`, `enabled: true`, `state: "running"` or `"stopped"`, `health: {}`; a store record of the same name is not listed.
  - `Inspect()`: `protocol_version: 2`, `exec: ""`, `source_path: ""`, `installed_at: ""`, `socket`, `bundled: true`, `permissions`, `capabilities` from the manifest.
  - `Disable`, `Enable`, `Remove`, `Restart`, `Stop`, `Logs`, and `Install` of a package with that name: `ErrEmbedded(name)`; nothing changes.
  - `checkNameFree`: the name is reserved (`409 name_reserved`, existing text). `checkCapabilities`: the embedded module's capabilities count as provided by it.
  - `Start` and `StartAll`: a store record whose name is embedded is not started; `StartAll` logs one warning naming it.
  - The embedded module is not affected by `ModulesOff`.
  - `AgentPrograms()`: an embedded module links none.

- [ ] **Step 1: Write the failing tests** in `embedded_test.go` (host built as the other host tests build it; a temp modules dir from `testutil.ShortDir`):

```go
func TestEmbeddedModuleServesThroughTheHost(t *testing.T)
// AddEmbedded returns Socket == <runtime>/module-sockets/demo.sock, a Workdir that exists with mode 0700,
// a token that Tokens.Resolve maps to Identity{Name:"demo", Protocol:2, Bundled:true, Permissions: manifest's};
// before ServeEmbedded RunningSocket is false; after it OnModuleState got (manifest, true) and
// RunningSocket returns the socket; Hook reaches a handler listening there;
// after StopEmbedded OnModuleState got (manifest, false), the token no longer resolves.

func TestEmbeddedModuleActivationErrorIsReturned(t *testing.T) // OnModuleState error -> ServeEmbedded error, not running

func TestEmbeddedModuleIsListedAndInspected(t *testing.T)      // List, Inspect, Modules as stated above

func TestEmbeddedModuleRefusesLifecycleCommands(t *testing.T)
// Disable/Enable/Remove/Restart/Logs/Install -> error with code module_embedded, status 409,
// message "module demo is part of the daemon in this version"

func TestEmbeddedModuleShadowsARecordOfTheSameName(t *testing.T)
// a stored, enabled protocol 1 record "demo": StartAll does not start it, List shows one "demo" (the embedded one)

func TestEmbeddedModuleReservesItsNameAndCapabilities(t *testing.T)
// operator install named "demo" -> 409 name_reserved; another module declaring its capability -> 409 capability_conflict

func TestEmbeddedModuleRunsWithModulesOff(t *testing.T) // HostConfig.ModulesOff: AddEmbedded and ServeEmbedded still work

func TestAddEmbeddedRejectsAnInvalidManifest(t *testing.T) // protocol 1 manifest, bad name, duplicate AddEmbedded
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/core/modulehost -run Embedded -count=1`
Expected: compile errors.

- [ ] **Step 3: Implement.** Keep the embedded table in the host under its own mutex or `h.mu`; build the token identity with the same fields `lifeManifest` fills for a protocol 2 record. Manifest validation for an embedded module skips only the executable checks (`exec` may be empty).

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/core/modulehost ./internal/daemon ./internal/commands -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/core/modulehost
git commit -F <message file>   # modulehost: a module the daemon serves in its own process
```

---

### Task 4: The tasks module package: manifest, operator commands, error mapping

**Files:**
- Create: `internal/modules/tasks/module.go`, `commands.go`, `activity.go`, `types.go`, `errors.go`
- Modify: `internal/modkit/importguard_test.go` (exception list), `cmd/tariboyd/links_test.go` (exception)
- Test: `internal/modules/tasks/commands_test.go`, `internal/modules/tasks/parity_test.go`, `internal/modules/tasks/errors_test.go`

The existing definitions in `internal/commands/tasks.go`, `task_activity.go` and `tasks_types.go` stay in place in this task; Task 6 deletes them. Until then both copies exist and `parity_test.go` holds them equal.

**Interfaces:**
- Consumes: `modkit.Command`, `modkit.WithResult`, `modkit.Params`, `modkit.Error` (Task 2); `tasks.Actor`, `tasks.CustomerActor`, `tasks.AgentActor`, `tasks.Decode`, `tasks.Fields`, `tasks.SpecForRoute` and the `tasks.Service` method set that `registry.TaskControl` lists.
- Produces:
  ```go
  package tasksmodule // directory internal/modules/tasks

  const Name = "tasks"

  // Control is the task service the module serves: the method set of
  // registry.TaskControl, declared here so that the module does not import
  // internal/registry.
  type Control interface{ /* same methods as registry.TaskControl */ }

  // Usage is one row of AI usage per task and agent, read by tasks.activity.
  // The daemon supplies it until the AI seam (PR 3).
  type Usage struct{ /* the fields task_activity.go reads from aiproxy.TaskUsage rows */ }

  type Config struct {
      Version string
      Control Control
      Events  tasks.EventSource                                              // Task 5
      Usage   func(agent string, since, until time.Time) ([]Usage, error)   // nil: no usage rows
      Log     *slog.Logger
  }

  type Module struct{ *modkit.Module /* ... */ }

  func New(cfg Config) *Module
  func Manifest(version string) modproto.Manifest // New(Config{Version: version}).FullManifest()
  func Commands(version string) []modproto.Command // the manifest's commands, for ttasks
  ```
- The manifest: `name: "tasks"`, `protocol_version: 2`, `exec: ""`, a one-line description, `requires.core` empty, no permissions, `capabilities: ["tasks"]`, `api.groups` = the `tasks*` groups with the summaries `internal/commands/daemon.go` registers today, `api.commands` = the 58 commands. Raw and agent routes come in Task 5.
- Each command keeps path, summary, help, args (name, flag, short, type, default, required, repeatable, rest, help, schema), HTTP method and path, `cli_hidden: true` and result type. `tasks.queue.secret.set` and `tasks.queue.env.set` carry `http.max_body_bytes: 524288`.
- The handler's actor: `Principal` `user:<login>` → `tasks.CustomerActor(login)`; `agent:<name>` → `tasks.AgentActor(name)`; anything else → `Error{Status: 403, Code: "forbidden", Msg: "unknown principal"}`.
- Error mapping (`errors.go`, applied to every command and route result): `*tasks.Error` → `modkit.Error{Status, Code, Msg, Data}`; a `modkit.Error` passes; any other error is logged with `cfg.Log.Error("request failed", "scope", <command path>, "err", err)` and becomes `modkit.Error{Status: 500, Code: "internal", Msg: "internal error, see daemon log"}`. The `api.UserError` values the old handlers returned (`invalid_request` for a bad import bundle, `bad_time` in `tasks.activity`) become `modkit.Error` values with the same status, code and message.
- Import guard: `internal/modules/tasks` may additionally import `internal/tasks`. Start with that single exception; any further entry needs a reason in the task report. `TestDaemonDoesNotLinkModules` allows `internal/modules/tasks` and nothing else under `internal/modules/`. `github.com/coder/websocket` is added to the third-party imports modules may use.

- [ ] **Step 1: Write the failing tests**

`parity_test.go` (deleted in Task 6):

```go
func TestManifestCommandsEqualTheCoreDefinitions(t *testing.T)
// For every command of commands.TaskOperatorCommands(): gateway.RegistryCommands(manifest) has a
// command with the same Path whose Summary, Help, Args, HTTP.Method, HTTP.Path, HTTP.MaxBodyBytes,
// CLIHidden, ResultSchema and Schemas are reflect.DeepEqual; and no extra command exists.
// The manifest is parsed the way an installation reads it (json.Marshal -> modulehost.ParseManifest -> Validate).

func TestManifestGroupsEqualTheCoreGroups(t *testing.T)
// every "tasks" group of commands.BuildRegistry() with its summary is in api.groups, and no other.
```

`commands_test.go`, calling through `New(cfg).Handler()` with `POST /commands/<path>` and the identity headers, over a `tasks.NewService` on a `storetest` database:

```go
func TestCommandsRunAsTheCustomerOfThePrincipalHeader(t *testing.T) // create queue + task as user:customer; tasks.get returns it
func TestCommandsRefuseAnUnknownPrincipal(t *testing.T)             // 403 forbidden
func TestCommandsReadNumbersAfterTheJSONHop(t *testing.T)
// revision as float64, as "3", limit as float64, owners as "a,b" and as ["a","b"]: same results
func TestActivityMergesUsageRows(t *testing.T)                       // Usage func rows appear in the report; nil Usage gives none
```

`errors_test.go`:

```go
func TestTaskErrorKeepsStatusCodeMessageAndDetails(t *testing.T)
// a *tasks.Error built with WithData -> response bytes equal what api.WriteError writes for the same error
func TestUnexpectedErrorIsInternalAndLogged(t *testing.T)
// errors.New("boom") -> 500 {"code":"internal","message":"internal error, see daemon log"}; the logger got scope=<path>
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/modules/tasks -count=1`
Expected: the package does not exist.

- [ ] **Step 3: Implement.** Port the handlers of `internal/commands/tasks.go` and `task_activity.go` one for one: `registry.Params` → `modkit.Params(req.Params)`, `control` → `cfg.Control`, `actor` from the principal. Port `taskWireArgs`, `taskHTTPArgs`, `poolMutationArgs` and the result type table to `modproto.Arg` and `modkit.WithResult`. Move nothing out of `internal/commands` yet; copy the result types into `types.go` under the same names.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/modules/... ./internal/modkit ./cmd/tariboyd -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/modules/tasks internal/modkit/importguard_test.go cmd/tariboyd/links_test.go
git commit -F <message file>   # modules/tasks: the task operator commands as a protocol 2 module
```

---

### Task 5: The event stream and the agent tool route in the module

**Files:**
- Create: `internal/modules/tasks/stream.go`, `internal/modules/tasks/tools.go`
- Modify: `internal/modules/tasks/module.go` (routes in the manifest and on the mux)
- Test: `internal/modules/tasks/stream_test.go`, `internal/modules/tasks/tools_test.go`

**Interfaces:**
- Consumes: `Config.Events tasks.EventSource`, `Config.Control`, `modkit.Identity(r)`, `modproto.RawRoute.Stream` (Task 1).
- Produces: the manifest declares `api.raw_routes: [{"method":"GET","path":"/api/tasks/ws","stream":true}]` and `api.agent_routes: [{"method":"POST","path":"/tools/tasks/{action}","capability":"tasks"}]`; `Module.Routes` serves both.
- `GET /api/tasks/ws` is the handler of `(*api.Server).serveTasks` (`internal/api/server.go`) moved as it is: `websocket.Accept` with `InsecureSkipVerify: true` (the core has already checked the origin), `after`, replay in pages of 200, `{"type":"reset","sequence":<after>}`, ping every 25 s. The actor is the customer of `X-Tariboy-Principal`. With `Events == nil` it answers `503 module_unavailable`.
- `POST /tools/tasks/{action}` is `nativeTaskAction` (`internal/agentapi/agentapi.go`) moved: body limit 1 MiB with the same `413 too_large` and `400 bad_json` envelopes that `api.DecodeJSONBody` writes; delete the keys `author`, `actor`, `customer`, `principal_identity`, `iteration`, `iteration_id`, and `principal` unless the action is `ask`; set `iteration_id` from `X-Tariboy-Iteration`; call `Control.AgentAction(ctx, tasks.AgentActor(agent), action, body)`; map the error as in Task 4 with scope `agent <agent> POST /tools/tasks/<action>`. A request without `X-Tariboy-Agent` is `403 forbidden`.

- [ ] **Step 1: Write the failing tests**

```go
// stream_test.go — the module handler on a real unix socket, dialled directly with the identity header
func TestStreamReplaysFromAfterAndFollows(t *testing.T) // events after N arrive; a new task event arrives after subscribe
func TestStreamSendsResetWhenTheCursorIsAhead(t *testing.T)
func TestStreamIsUnavailableWithoutAnEventSource(t *testing.T) // 503 module_unavailable

// tools_test.go
func TestToolActionRunsAsTheAgentOfTheHeader(t *testing.T) // "create" then "mine" as agent:alice
func TestToolActionDropsIdentityFieldsFromTheBody(t *testing.T) // author/actor/customer/principal in the body do not change the actor; principal survives for "ask"
func TestToolActionErrorsMatchTheCoreEnvelope(t *testing.T)
// unknown action -> 400 invalid_action; a body over 1 MiB -> 413 too_large; broken JSON -> 400 bad_json;
// each body compared byte for byte with what agentapi's handler writes today for the same request
// (drive the old handler through agentapi's test server in the same test).
func TestToolActionRequiresTheAgentHeader(t *testing.T) // 403 forbidden
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/modules/tasks -run 'Stream|ToolAction' -count=1`
Expected: FAIL, routes are not served.

- [ ] **Step 3: Implement** by moving the two handlers' logic. Do not import `internal/api` or `internal/agentapi` in non-test files; write the envelopes with `modkit`.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/modules/tasks ./internal/modkit -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/modules/tasks
git commit -F <message file>   # modules/tasks: the task event stream and the agent tool route
```

---

### Task 6: The switch: the daemon serves the embedded module and the core loses the task routes

**Files:**
- Create: `internal/daemon/tasks_module.go`
- Modify: `internal/daemon/phases.go`, `internal/daemon/daemon.go`, `internal/daemon/shutdown.go`
- Modify: `internal/commands/daemon.go` (drop the `tasks*` groups and `taskCommands()`), delete `internal/commands/tasks.go`, `task_activity.go`, `tasks_types.go`
- Modify: `internal/api/server.go` (drop `serveTasks`, `SetTasks`, the raw route), `internal/api/listen.go` (drop the literal path)
- Modify: `internal/agentapi/agentapi.go` (drop the route, `nativeTaskAction`, `Deps.TaskAction`), `internal/loop/tools_facade.go`
- Modify: `internal/imagecontract/contract.go` (`ModuleCapabilityRoutes["tasks"] = "/tools/tasks/"`)
- Modify: `internal/gateway/commands.go` (helper below), `internal/taskcli/routes.go`
- Modify tests: `internal/commands/*tasks*_test.go`, `task_activity*_test.go`, `scripts_module_test.go`, `openapi_validate_test.go`, `internal/api/tasks_test.go`, `authquery_test.go`, `gateway_test.go`, `cors_test.go`, `internal/agentapi/*_test.go`, `internal/daemon/*_test.go`, `internal/taskcli/*_test.go`
- Delete: `internal/modules/tasks/parity_test.go`

**Interfaces:**
- Consumes: Tasks 1–5.
- Produces:
  - `func gateway.CommandsOf(module string, cmds []modproto.Command) ([]registry.Command, error)`: `RegistryCommands` for a bare command list; `ttasks` builds its operator registry from `tasksmodule.Commands(version.Version)` with it.
  - `internal/daemon/tasks_module.go`: `func startTasksModule(ctx context.Context, proc *process, c *coreParts, tk *taskParts, pl *moduleHostParts) (stop func(), err error)`. It builds `tasksmodule.New`, calls `pl.host.AddEmbedded`, runs `modkit.Serve` in a goroutine with `Handshake: nil` and `OnListening`, waits for listening, then `pl.host.ServeEmbedded`. An error is a daemon start error. `stop` calls `StopEmbedded`, ends `Serve` and waits for it.
  - Order in the daemon: after `api.NewServer` and `serverRoutes.set(srv)` (the gateway asks the server which routes are taken), before the listeners bind. On shutdown: after the listeners close, before the task workers and the store stop.
  - The gateway's operator principal comes from the core's customer login (`c.customerLogin`), not from the task service.
  - Test helper in `internal/commands`: `func tasksServer(t *testing.T, control tasksmodule.Control, opts ...) *api.Server`: `BuildRegistry()` + a gateway over `gateway.NewHandlerBackend` serving `tasksmodule.New(...).Handler()` + `Activate(tasksManifest(t))` + `server.SetGateway(gw)`. `defaultRegistry` adds the tasks manifest next to the scripts one. `typedCallSets["tasks"]` becomes `typedModuleCallSets["tasks"]`.

- [ ] **Step 1: Write the failing tests**

`internal/daemon/tasks_module_test.go`, an isolated daemon as the other daemon tests start it:

```go
func TestDaemonServesTasksThroughTheEmbeddedModule(t *testing.T)
// GET /api/task-queues answers 200 over the operator socket; module.ls lists "tasks" running;
// <runtime>/module-sockets/tasks.sock exists with mode 0600; GET /health on that socket answers 200.

func TestEmbeddedTasksModuleTokenIsAModuleIdentity(t *testing.T)
// calling GET /api/module/v1/agents with the module's token answers 403 forbidden (no agents.read), not 401.

func TestDaemonServesTasksWithModulesOff(t *testing.T) // Options{Modules: "off"}: GET /api/task-queues still 200

func TestTasksStreamWorksThroughTheOperatorAPI(t *testing.T)
// websocket dial of /api/tasks/ws on the daemon; create a task; a hint with its key arrives.

func TestAgentTaskToolGoesThroughTheGateway(t *testing.T)
// agent with capabilities [tasks]: POST /tools/tasks/mine on its tools socket -> 200;
// agent without it -> 404 capability_disabled "command not available: capability 'tasks' not enabled for this agent".

func TestModuleCommandsRefuseTheEmbeddedModule(t *testing.T) // module.disable tasks -> 409 module_embedded

func TestDaemonStartsOverLeftoverTasksModuleState(t *testing.T)
// a stale socket left in <modules>/tasks/ and a stored module record named "tasks": the daemon starts,
// tasks routes answer, the record's process is not started.
```

`internal/commands`: `TestQueueSecretSetRouteBoundsTheBody` keeps passing through `tasksServer` (600 KiB → `413 too_large`). `internal/api/authquery_test.go`: `/api/tasks/ws` with a query token and no gateway is `401`.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/daemon -run 'Tasks|Embedded' -count=1`
Expected: FAIL (`module.ls` has no `tasks`, no socket).

- [ ] **Step 3: Implement the switch.** Wire the module, delete the core copies, move the tests onto `tasksServer` (a test that called a task command in process through `registry.Call` calls it over HTTP through `tasksServer`, or moves to `internal/modules/tasks` and calls the module handler; do not delete coverage). The other users of `registry.Ctx.Tasks` (`usage.go`, `promptapi.go`, `FollowQueueWorkflows`) and `loop.ManagerConfig.Tasks` stay.

- [ ] **Step 4: Run the contract and package tests**

Run: `go test ./internal/commands -run 'TestOpenAPISnapshot|TestTypedResponsesMatchOpenAPI|TestHTTPCommandsDeclareResultSchema|TestCommandsDeclareConsistentComponents' -count=1`
Expected: PASS with `git status --short internal/commands/testdata` empty.

Run: `go test ./internal/... ./cmd/... -count=1` (in the background if it exceeds the tool timeout)
Expected: PASS.

Run: `cd ui && npm run api-types` then `git status --short ui/src/lib/api-types.generated.ts`
Expected: no change.

- [ ] **Step 5: Commit**

```bash
git add -A internal cmd
git commit -F <message file>   # daemon: serve the task routes from the embedded tasks module
```

---

### Task 7: The three progress tests

**Files:**
- Create: `internal/modules/tasks/boundary_test.go`, `internal/modules/tasks/testdata/boundary.json`

**Interfaces:**
- Produces three tests over one data file. The data file holds the exception lists; a test fails on an import or SQL reference that is not listed, and on a listed entry that no longer exists, so a list can only shrink.
  - `TestTasksFamilyImports`: for each family package (`internal/tasks`, `internal/taskgoal`, `internal/tasknotify`, `internal/workflowrun`, `internal/workflowfile`, `internal/workflowimage`, `internal/taskcli`, `internal/modules/tasks`), its non-test imports from this repository are packages modules may import (the allow-list of `internal/modkit/importguard_test.go`), other family packages, or entries of `family_imports[<package>]`.
  - `TestCoreImportsOfTasksFamily`: for each non-family package that `go list -deps ./cmd/tariboyd` reports from this repository, its direct non-test imports of family packages are entries of `core_imports[<package>]`.
  - `TestSQLAcrossTheTasksBoundary`: non-test `.go` files of the family packages do not name a core table (`mail`, `agents`, `groups`, `iterations`, `ai_requests`, `daemon_config`) after `FROM`, `JOIN`, `INTO` or `UPDATE` inside a string literal, and non-test `.go` files of the other packages under `internal/` (migrations excluded) do not name a task table (the tables the task migrations under `internal/store/migrations` create), except the pairs in `sql[<file>]`.

- [ ] **Step 1: Write the tests with empty lists and run them**

Run: `go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -count=1`
Expected: FAIL, listing every current crossing.

- [ ] **Step 2: Record the current state** in `testdata/boundary.json` from the failure output (an `-update-boundary` test flag that rewrites the file is acceptable), then add a case to each test proving that an unlisted crossing and a stale entry both fail (run the checker on a small fixture).

- [ ] **Step 3: Run the tests**

Run: `go test ./internal/modules/tasks -count=1`
Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add internal/modules/tasks
git commit -F <message file>   # modules/tasks: tests that hold the task boundary and only let it shrink
```

---

### Task 8: Gateway latency, documentation, full checks

**Files:**
- Create: `internal/modules/tasks/bench_test.go`
- Modify: `docs/docs/architecture/modules.mdx`, `docs/docs/architecture/index.mdx`, `docs/docs/architecture/web-ui.mdx` (if it names the task socket route's owner), `docs/docs/development.mdx`, `docs/docs/modules/index.mdx` (if it lists module names), `docs/docs/security-controls.mdx`

- [ ] **Step 1: Benchmarks.** `BenchmarkTaskGetDirect` (the service method), `BenchmarkTaskGetThroughGateway` (operator HTTP → gateway → module handler on a real unix socket) and `BenchmarkTaskToolThroughGateway` (`POST /tools/tasks/show`). Run: `go test ./internal/modules/tasks -run xxx -bench TaskGet -benchtime 2000x -count 3`. Record the three numbers in the task report; they go into the pull request description.

- [ ] **Step 2: Documentation.**
  - `modules.mdx`: a section "Embedded modules" (what is real, what differs from a process, `409 module_embedded`, works with `--modules=off`, removed when the module becomes a process); the core/module table and "Current limitations" say that the task operator routes, the task stream and the task tool route are served by the embedded module `tasks`, and that Goal, workflow images and the loop's use of Tasks are still core code.
  - `development.mdx`: the module section names `internal/modules/tasks`, the two guard exceptions and the three progress tests with the rule that their lists only shrink.
  - `architecture/index.mdx` and other pages that say the core serves `/api/tasks/ws` or the task commands: correct the owner.

- [ ] **Step 3: Checks.**

Run: `make check` in the background, wait for the summary table.
Expected: every step passes. A failing step is fixed, not skipped.

Run: `make tariboy-tasks-e2e` if `make check` did not run it.
Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add internal/modules/tasks docs/docs
git commit -F <message file>   # docs: the embedded tasks module
```
