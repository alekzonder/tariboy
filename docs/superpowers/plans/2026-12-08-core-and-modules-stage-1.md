# Core and Modules, Stage 1 (Module Platform and the Agent Scripts Module) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `tariboyd` runs without agent scripts in its process: a supervised module process (`tariboy-module-scripts`) owns scripts and their database, and reaches the daemon only through a documented module API, while every existing route, CLI command, letter and response shape stays the same.

**Architecture:** The external module host gains protocol 2. A protocol 2 manifest declares operator commands, raw routes, agent tool routes, permissions, hooks and events. The daemon registers the declared commands in its registry and proxies them (a gateway) to the module socket; the module calls back through `/api/module/v1/` with a per-life token that carries its permissions. A durable event log replaces shared transactions. Agent scripts move, with their tables, into the first module.

**Tech Stack:** Go 1.26, standard library `net/http` and `httputil.ReverseProxy`, SQLite through the driver the repository already uses, `github.com/invopop/jsonschema` (already a dependency).

**Spec:** `docs/superpowers/specs/2026-12-07-core-and-modules-design.md` (Russian). Read it fully before any task. Terms: «модуль ядра» = core module (ships with tariboy, bundled), «внешний модуль» = external module.

## Global Constraints

- Follow `AGENTS.md`: read `README.md`, `docs/docs/development.mdx` and the routed documents before editing; TDD (failing test first); `rg` for search; no version bump; no attribution trailers in commits; never touch `~/.tariboy`, `~/.tariboyd` or `127.0.0.1:9990`; every test daemon gets its own `TARIBOY_BASE_DIR` and `TARIBOY_RUNTIME_DIR`.
- Go tests: databases from `internal/store/storetest`; `testutil.IsolateEnv()` in `TestMain` of packages that start a daemon, a manager or the CLI; `testutil.WaitFor` instead of sleeps; `t.Parallel()` unless a comment says why not; socket paths from `testutil.ShortDir(t)`.
- No existing operation and no existing schema in `internal/commands/testdata/openapi.json` may change. Allowed additions only: optional `ModuleView` fields `permissions`, `capabilities`, `bundled`; commands `module.enable`, `module.disable`; optional `skipped_modules` in `RestoreResult`. Regenerate the snapshot with `go test ./internal/commands -run TestOpenAPISnapshot -update-openapi` and the UI types with `cd ui && npm run api-types`; never edit either by hand.
- Component schema names are Go type names. A result type that moves to the module keeps its name: `AgentScript`, `AgentScriptRun`, `AgentScriptList`, `AgentScriptStarted`, `AgentScriptRunList`, `AgentScriptRunLog`, `AgentScriptCancelResult`, `AgentScriptRemoveResult`.
- Protocol 1 modules, Telegram included, keep working unchanged. `POST /api/module/mail` stays.
- Dependency rule: nothing reachable from `cmd/tariboyd` imports `internal/modules/...`. A package under `internal/modules/` imports, from this repository, only `internal/modproto`, `internal/modkit`, `internal/scriptproto`, `internal/apischema`, `internal/migrate` and `internal/version`.
- Complexity gates apply (`gocyclo` 25, `gocognit` 65): split functions, never raise a limit.
- Fixed strings: module API prefix `/api/module/v1/`; error codes `module_unavailable` (503), `cursor_expired` (410), `capability_disabled` (404, existing text), `unauthorized` (401), `forbidden` (403); headers `X-Tariboy-Caller`, `X-Tariboy-Principal`, `X-Tariboy-Agent`, `X-Tariboy-Iteration`; permissions `mail.send`, `agents.read`, `agents.runtime`, `events.read`; hooks `agent.export`, `agent.import`, `data.snapshot`, `module.stop`; stop reasons `stop`, `handoff`, `disable`; events `agent.created`, `agent.removed`; hook timeout 5 s; daemon flag `--modules=off`, variable `TARIBOY_MODULES=off`.
- Script letter contract: sender `system:scripts`, kind `script.result`, request, idempotency key `script-result:<run id>` with no prefix.
- Commit after every task with a message in the repository's style (`area: what changed`).

## Review Focus

1. The module process is down or hung when an agent calls `/tools/script/*` or the operator calls `script.*`: the caller gets `503 module_unavailable` within the proxy timeout, never a hang and never a `500`. (Tasks 3, 4)
2. The daemon or the module restarts while a script runs: the run is adopted, ends with its true status, and exactly one `script.result` letter exists. (Tasks 13, 16)
3. The module starts with an event cursor older than the oldest kept event: it gets `410 cursor_expired` and removes scripts of agents that no longer exist instead of keeping them forever. (Tasks 6, 14)
4. A manifest declares a command path, HTTP route, agent route or capability that the core or another module already owns: installation is rejected and the core surface is untouched. (Tasks 2, 3)
5. The handover is interrupted between the module's import and its `done` call, or runs twice: rows are imported once and no run or letter is duplicated. (Tasks 7, 12)
6. A client sends its own `X-Tariboy-*` headers to an operator or agent route: the module sees only the daemon's values. (Tasks 3, 4)

## File Structure

New packages:

- `internal/apischema/` — result schema reflection, moved out of `internal/registry/result_schema.go`.
- `internal/modproto/` — the wire contract: manifest protocol 2 sections, module API request and response types, hook payloads, header, permission, event and error-code constants. Imports only the standard library.
- `internal/modevents/` — the durable event log (`module_events` table).
- `internal/moduleapi/` — handlers of `/api/module/v1/` and the module API OpenAPI snapshot.
- `internal/gateway/` — manifest-to-registry conversion, operator command and raw route proxy, agent route proxy.
- `internal/modkit/` — SDK for core modules: socket server, handshake, envelope, command declaration, core client, event loop, instance lock, database open.
- `internal/scriptproto/` — script protocol shared by the shim, workflow runs and the module: exit codes, environment names, the `__script-run` wrapper and its state file.
- `internal/modules/scripts/` — the agent scripts module. `cmd/tariboy-module-scripts/` — its executable.

Changed packages: `internal/core/modulehost` (manifest, tokens, host lifecycle, hooks, bundling), `internal/registry` (locking, unregister), `internal/api` (gateway and module API mounts), `internal/agentapi` and `internal/loop` (agent gateway, runtime, scripts removed), `internal/agent` and `internal/store` (events in transactions, legacy tables, migration), `internal/backup`, `internal/maintenance`, `internal/commands`, `internal/cli`, `internal/daemon`, `cmd/tariboyd`, `cmd/tariboy`, `cmd/tariboy-shim`, packaging lists, documentation.

Deleted at the switch-over (Task 16): `internal/script`, `internal/scriptnotify`, `internal/loop/scripts.go`, `internal/loop/scriptstate.go`, `internal/commands/scripts.go`.

---

### Task 1: Contract package and schema reflection

**Files:** Create `internal/apischema/apischema.go`, `internal/modproto/{manifest.go,api.go,hooks.go,consts.go}` with tests. Modify `internal/registry/result_schema.go`.

**Produces:**
- `apischema.ResultSchemas(t reflect.Type) (result map[string]any, schemas map[string]map[string]any)` — today's `resultSchemas` logic including the `#/components/schemas/` rewrite and `checkPointerFields`. `registry.WithResult[T]` calls it; registry behaviour is unchanged.
- `modproto` constants named in Global Constraints (`APIPrefix`, `Header*`, `Perm*`, `Hook*`, `StopReason*`, `Event*`, `CodeModuleUnavailable`, `CodeCursorExpired`, `ProtocolV2 = 2`).
- Manifest sections (JSON tags as in the spec example): `Requires{Core string; Modules map[string]string}`, `Command{Path, Summary, Help string; Args []Arg; HTTP *HTTPRoute; ResultSchema map[string]any; Schemas map[string]map[string]any; CLIHidden bool}`, `Arg{Name, Flag, Short, Type string; Default any; Required, Repeatable, Rest bool; Help string; Schema map[string]any}` (`Type` is one of `string`, `bool`, `int`, `integer_list`, `secret_file`, `json_object`), `HTTPRoute{Method, Path string}`, `Group{Path, Summary string}`, `Route{Method, Path string}`, `AgentRoute{Method, Path, Capability string}`, `API{Commands []Command; Groups []Group; RawRoutes []Route; AgentRoutes []AgentRoute}`, `AgentBin{Name, Exec string}`, `AgentData{Name, OnRemove string; Backup bool}`, `MailV2{Senders []string; LegacyKeyPrefixes []string}`.
- Module API types: `MailSendRequest{From, To, Subject, Text, Kind string; Data map[string]any; Notice, Instant bool; IdempotencyKey string}`, `AgentView{Name string; Enabled bool; Group, Image string}`, `RuntimeRequest{Argv []string; ToolsSocket bool}`, `RuntimeResponse{Cwd string; Env, Argv []string; AgentDir string}`, `Event{Seq int64; Type, Agent, TS string; Data map[string]any}`, `EventsResponse{Events []Event}`, `HandoverResponse{Rows []map[string]any; Done bool}`.
- Hook payloads: `StopRequest{Reason string}`, `ExportRequest{Agent string}`, `ExportResponse{Data json.RawMessage}`, `ImportRequest{Agent, OldName, AgentDir string; Data json.RawMessage; LegacyTables map[string][]map[string]any}`, `SnapshotRequest{Dir string}`.

- [ ] Test `TestResultSchemasMatchRegistry`: for a sample struct, `registry.WithResult` output equals the `apischema` output; existing registry tests stay green.
- [ ] Test `TestModprotoImportsOnlyStdlib` (parse imports of the package, fail on any import containing a dot).
- [ ] Implement, run `go test ./internal/apischema ./internal/modproto ./internal/registry ./internal/commands -run 'Schema|OpenAPI|Modproto'`, commit.

### Task 2: Manifest protocol 2

**Files:** Modify `internal/core/modulehost/manifest.go`, `handshake.go`; test `manifest_v2_test.go`.

**Produces:** `Manifest` gains `Requires modproto.Requires`, `Permissions []string`, `Capabilities []string`, `API modproto.API`, `AgentBins []modproto.AgentBin`, `Hooks []string`, `Events []string`, `AgentData []modproto.AgentData`, `LegacyTables []string`, `UI json.RawMessage` (all `omitempty`); `Mail` gains `Senders` and `LegacyKeyPrefixes`. `func (m Manifest) IsModule() bool` (protocol 2). `func (m Manifest) HasHook(name string) bool`, `HasPermission(name string) bool`.

Validation for protocol 2 (protocol 1 rules unchanged; `types` may be empty for protocol 2):
- unknown permission, hook or event name is rejected;
- `mail.senders` entries match `^system:[a-z][a-z0-9-]*$` and need `mail.send`;
- a command needs `path`, `summary`, an HTTP route under `/api/` and a `result_schema` with `$ref`; an agent route path starts with `/tools/` and names a capability from `capabilities`; a raw route is under `/api/`;
- `agent_bins[].exec` is a relative, non-escaping file name; `agent_data[].on_remove` is `delete`;
- `handshake.Validate` accepts the protocol the manifest declares.

- [ ] Tests: the spec's example manifest parses; one test per rejection above; a protocol 1 manifest with a protocol 2 section is rejected; the Telegram manifest still validates.
- [ ] Implement, `go test ./internal/core/modulehost`, commit.

### Task 3: Operator gateway

**Files:** Create `internal/gateway/{commands.go,operator.go,backend.go}` with tests. Modify `internal/registry/registry.go` (lock, `Unregister(path string)`, `UnregisterGroup(path string)`), `internal/api/server.go` (`SetGateway(h http.Handler)`; the catch-all asks the gateway before answering 404; export today's parameter extraction of `dispatch` as `RequestParams(cmd registry.Command, w http.ResponseWriter, r *http.Request) (map[string]any, bool)`).

**Produces:**
- `gateway.Backend interface { Do(module string, r *http.Request) (*http.Response, error) }` — production implementation over the module's unix socket comes in Task 9; tests use an in-process `http.Handler`.
- `gateway.RegistryCommands(m modulehost.Manifest) ([]registry.Command, []registry.Group, error)` — converts `modproto.Command` to `registry.Command` with the same field meaning; the handler returns a `UserError` `module_unavailable` (the HTTP path never calls it).
- `gateway.New(reg *registry.Registry, backend Backend, operator func() string, log *slog.Logger) *Gateway`; `(*Gateway).Activate(m modulehost.Manifest) error` (rejects a path, route, group, raw route or agent route already registered by the core or another module, and registers atomically: all or nothing); `Deactivate(name string)`; `ServeHTTP` serves command and raw routes of active modules and reports "not mine" so the server answers its usual 404.
- Command request flow: `api.RequestParams` → `registry.Bind` (errors written with `api.WriteError`, so `400 missing_param` and `400 invalid_param` are unchanged) → `POST /commands/<path>` on the module with body `{"params": {...}}` → status, `Content-Type` and body copied unchanged. Raw routes are reverse-proxied with the same method and path and a flushed stream. Both strip incoming `X-Tariboy-*` headers and set `X-Tariboy-Caller: operator` and `X-Tariboy-Principal`. A backend error or a timeout (30 s for commands, none for raw streams once headers arrive) answers `503 module_unavailable`.

- [ ] Tests: registry `Unregister` and concurrent `Register`/`Commands` under `-race`; `Activate` conflict cases (Review Focus 4) leave the registry unchanged; a proxied command returns the module's exact status and body; `missing_param` comes from the daemon without calling the module; spoofed headers are replaced (Review Focus 6); a dead backend gives `503 module_unavailable` (Review Focus 1); `/api/openapi.json` and `/api/help.json` list an activated command and drop it after `Deactivate`; a raw route streams a 1 MiB body.
- [ ] Implement, `go test -race ./internal/gateway ./internal/registry ./internal/api`, commit.

### Task 4: Agent gateway

**Files:** Create `internal/gateway/agent.go` with tests. Modify `internal/agentapi/agentapi.go` (fallback route), `internal/loop/tools_facade.go`, `internal/loop/manager.go` (`ManagerConfig.ModuleRoutes`), `internal/imagecontract` (capability table).

**Produces:**
- `imagecontract.ModuleCapabilityRoutes = map[string]string{"scripts": "/tools/script/"}` — which core-module capability owns a tools path prefix, used only to answer for an absent module.
- `agentapi.Deps.ModuleRoute func(w http.ResponseWriter, r *http.Request, has func(capability string) bool) bool` — called by the fallback handler before its 404; returns false when no module and no table entry owns the path.
- `(*Gateway).ServeAgent(agent, iteration string) func(w, r, has) bool` — matches `agent_routes` of active modules; without the capability answers exactly what `gated` answers today; proxies with `X-Tariboy-Caller: agent`, `X-Tariboy-Principal: agent:<name>`, `X-Tariboy-Agent`, `X-Tariboy-Iteration`; a path under a table prefix with no active module answers `503 module_unavailable` with the capability and module name in the message; timeout 30 s.

- [ ] Tests in `internal/agentapi` and `internal/gateway`: capability missing → `404 capability_disabled` byte-equal to a `gated` response; module absent → 503; module present → proxied with identity headers, client-sent `X-Tariboy-Agent` replaced; unknown path still `404 not_found`.
- [ ] Implement, `go test ./internal/gateway ./internal/agentapi ./internal/loop -run 'Gateway|Module|Tools'`, commit.

### Task 5: Module token, module API skeleton, mail and agents

**Files:** Create `internal/moduleapi/{api.go,mail.go,agents.go,openapi.go}`, `testdata/openapi.json`, tests. Modify `internal/core/modulehost/tokens.go`, `host.go` (mint with manifest data), `internal/api/server.go` (`SetModuleAPI(h http.Handler)` mounted at `/api/module/v1/`).

**Produces:**
- `modulehost.Identity` gains `Protocol int`, `Permissions, Senders, LegacyKeyPrefixes, Events, LegacyTables []string`, `Bundled bool`.
- `moduleapi.New(cfg Config) *API` with `Config{Tokens *modulehost.TokenRegistry; Mail Sender; Agents AgentReader; Runtime RuntimeFunc; Events EventReader; Handover Handover; Log *slog.Logger}`; nil dependencies answer `503 unavailable`. Later tasks fill `Runtime`, `Events`, `Handover`.
- Auth: token from `Authorization: Bearer` or `X-Module-Token`; missing or unknown → `401 unauthorized`; protocol 1 token or missing permission → `403 forbidden`. Envelope as the operator API.
- `POST mail/send`: `from` defaults to `module:<name>` and must be that or one of `Senders`; key longer than 256 bytes → `400 bad_idempotency_key`; the key is namespaced `module:<name>:<key>` unless it starts with one of `LegacyKeyPrefixes`; full inbox → `409 inbox_full`; result as `/api/module/mail`.
- `GET agents`, `GET agents/{name}` → `modproto.AgentView`; unknown agent → `404 not_found`.
- `moduleapi.OpenAPI() map[string]any` built from a route table with `apischema`; `TestModuleOpenAPISnapshot` compares with `testdata/openapi.json`, flag `-update-module-openapi`.

- [ ] Tests: the auth matrix; `from` rules; key namespacing and the legacy prefix exception; repeated key returns the same letter; agents projection; snapshot test.
- [ ] Implement, `go test ./internal/moduleapi ./internal/core/modulehost ./internal/api`, commit.

### Task 6: Event log

**Files:** Create `internal/store/migrations/0081_modules.sql`, `internal/modevents/{events.go,events_test.go}`. Modify `internal/store/timefmt.go` (`timeColumns`), `internal/agent/agent.go`, `internal/loop/manager.go` (keep mode), `internal/maintenance/maintenance.go`, `internal/moduleapi/events.go`.

**Produces:**
- Migration 0081: `module_events(seq INTEGER PRIMARY KEY AUTOINCREMENT, type TEXT NOT NULL, agent TEXT NOT NULL DEFAULT '', ts TEXT NOT NULL, data TEXT NOT NULL DEFAULT '{}')`; `module_handover(table_name TEXT PRIMARY KEY, module TEXT NOT NULL, done_at TEXT NOT NULL)`; `module_tombstones(name TEXT PRIMARY KEY, removed_at TEXT NOT NULL)`; `ALTER TABLE modules ADD COLUMN bundled INTEGER NOT NULL DEFAULT 0`. The existing `events` table is a different thing; do not reuse it.
- `modevents.AppendTx(tx *sql.Tx, typ, agent string, data map[string]any, at time.Time) error`; `modevents.New(s *store.Store) *Log`; `(*Log).Read(ctx context.Context, after int64, types []string, limit int, wait time.Duration) ([]modproto.Event, error)`; `(*Log).Notify()`; `var ErrCursorExpired`. Expired rule: with `first` = `MIN(seq)`, or last issued seq + 1 when the table is empty, the cursor is expired when `after+1 < first`.
- `agent.Store.Create` inserts the agent and `agent.created` in one transaction. `Remove` writes `agent.removed` with `mode: "remove"`, `Delete` (purge) with `"purge"`, and a new `agent.Store.DisableKept(a Agent) error` (update plus event, `mode: "keep"`) replaces the plain update of keep mode. Each caller calls `Notify()` after commit.
- `GET events?after=&types=&limit=&wait_s=` (permission `events.read`; `types` must be a subset of the token's `Events`; `limit` default 100, max 500; `wait_s` max 25) → `modproto.EventsResponse`; expired cursor → `410 cursor_expired`.
- Maintenance cleanup step `module_events` deleting rows older than the retention cutoff.

- [ ] Tests: event and state change commit or roll back together (force the insert to fail); the three removal modes; long poll returns when an event is appended and returns empty at the deadline; the expired rule including an emptied table (Review Focus 3); a type outside the manifest → 403; `TestTimeColumnsCoverSchema` green.
- [ ] Implement, `go test ./internal/modevents ./internal/agent ./internal/store ./internal/moduleapi ./internal/maintenance ./internal/loop -run 'Event|Remove|Create|Time|Cleanup'`, commit.

### Task 7: Runtime and handover routes

**Files:** Create `internal/moduleapi/{runtime.go,handover.go}`, `internal/store/handover.go` with tests. Modify `internal/loop/scripts.go` (add `Manager.ModuleRuntime`), `internal/store/agent_tables.go`.

**Produces:**
- `(*loop.Manager).ModuleRuntime(agentName string, argv []string, toolsSocket bool) (modproto.RuntimeResponse, error)` — `Env` = `agentScriptEnv(BaseEnv, ag, layout, secrets, sockOrEmpty)` (no protocol variables; the module appends its own), `Argv` = `agentShellCommand(bash, baseDir, layout, argv)`, `Cwd` = `cwdOf`, `AgentDir` = `layout.Root`. Exactly what `startScript` builds today.
- `POST agents/{name}/runtime` — permission `agents.runtime`; unknown agent → `404 not_found`; other failures → `500` with the cause in the daemon log.
- Installing a non-bundled manifest that asks for `agents.runtime` fails with `UserError{Code: "permission_denied", Status: 403}` (wired in Task 8's install path; add the check function here: `modulehost.CheckPermissions(m Manifest, bundled bool) error`).
- `store.LegacyModuleTables = map[string][]string{"scripts": {"scripts", "script_runs", "script_result_outbox"}}`; `store.HandoverRows(db *sql.DB, table string) ([]map[string]any, error)`; `HandoverDone(db, table) (bool, error)`; `MarkHandoverDone(db, table, module string, at time.Time) error`.
- `GET handover/{table}` and `POST handover/{table}/done`: the table must be in the token's `LegacyTables` and in `LegacyModuleTables[<module name>]`, else `403 forbidden`; `GET` after `done` returns `{"rows": [], "done": true}`.
- `store.AgentTable` gains `Legacy bool`. (The three script tables are marked in Task 16.)

- [ ] Tests: runtime response equals the environment and argv the current `startScript` computes for the same agent (compare through a helper extracted from `startScript`); tools socket flag strips `DaemonAccessEnv`; handover returns every row once, `done` is idempotent, a foreign table → 403 (Review Focus 5 core side).
- [ ] Implement, `go test ./internal/moduleapi ./internal/store ./internal/loop -run 'Runtime|Handover'`, commit.

### Task 8: Lifecycle: enable, disable, tombstone, bundled discovery, modules off

**Files:** Modify `internal/core/modulehost/{host.go,store.go,bundled.go}`, `internal/commands/{module.go,module_types.go,daemon.go}`, `internal/registry/registry.go` (`ModuleControl` gains `Enable(name string) (map[string]any, error)`, `Disable(name string) (map[string]any, error)`), `internal/daemon/{daemon.go,phases.go}`, `cmd/tariboyd/main.go`; tests beside each.

**Produces:**
- `Host.Disable(name)`: stop the process (reason `disable`), `SetEnabled(false)`, write marker file `<ModulesDir>/<name>/disabled` (reserved name, so the CLI can see the state without the database). `Host.Enable(name)`: clear marker, `SetEnabled(true)`, start; for a tombstoned bundled name, reinstall from the registered sibling and clear the tombstone. `Host.StartAll` skips disabled records.
- `Host.Remove` of a bundled module writes `module_tombstones`. `Host.RegisterBundled(executable string, manifest Manifest)` remembers the source; `EnsureBundled` skips a tombstoned name, keeps a disabled record disabled (installs files, does not start), and copies `agent_bins[].exec` siblings into the version directory beside `exec`.
- Discovery: at start the daemon lists `tariboy-module-*` executables beside itself, runs `<exe> manifest` (2 s timeout, stdout is the manifest JSON), validates with `bundled=true` and calls `EnsureBundled`. Telegram keeps its in-code manifest.
- Install checks `requires`: `requires.core` is a `>=X.Y.Z` floor compared with `version.Version`, and every name in `requires.modules` must be installed; a failed check is `UserError{Code: "requires_unmet", Status: 409}`. `CheckPermissions` from Task 7 runs in the same place.
- `daemon.Options.Modules string`; `--modules=off` or `TARIBOY_MODULES=off` (flag wins) skips `StartAll`, discovery and `EnsureBundled`; records and markers are untouched.
- Commands `module.enable` (`POST /api/modules/{name}/enable`) and `module.disable` (`POST /api/modules/{name}/disable`) returning `ModuleView`; `ModuleView` gains `Permissions []string`, `Capabilities []string`, `Bundled bool` (all `omitempty`). Add typed calls to `typedCallSets`; update the OpenAPI snapshot, `docs/docs/reference/commands.md` (`go test ./cmd/tariboy -run TestCommandsDocMatchesHelpJSON -update`) and UI types.

- [ ] Tests: disable survives a host restart; `EnsureBundled` does not re-enable a disabled module (this is the Telegram behaviour change the spec names); remove + `EnsureBundled` does not reinstall; enable after remove reinstalls; `--modules=off` starts no process and changes no record; external manifest with `agents.runtime` → 403 `permission_denied`.
- [ ] Implement, `go test ./internal/core/modulehost ./internal/commands ./internal/daemon ./cmd/...`, commit.

### Task 9: Hooks, stop reasons, activation wiring, agent programs

**Files:** Modify `internal/core/modulehost/{client.go,host.go,supervisor.go}`, `internal/daemon/{daemon.go,phases.go}`, `internal/toolcheck/toolcheck.go`; create `internal/gateway/socket_backend.go`; tests.

**Produces:**
- `(*modulehost.Client).Hook(ctx context.Context, name string, in, out any) error` (`POST /hooks/<name>`, JSON in and out); `(*Host).Hook(module, name string, in, out any, timeout time.Duration) error` (`ErrNotRunning` when the module is not running); `(*Host).Modules() []ModuleInfo` with `ModuleInfo{Name string; Manifest Manifest; Enabled, Running, Bundled bool}`.
- Stop sequence: before SIGTERM the supervisor calls `module.stop` (if declared) with the reason and waits at most 5 s. `StopAll` takes the reason from `HostConfig.StopReason func() string` (the daemon returns `handoff` while the handoff marker exists, else `stop`); `Restart`, version switch on `Install` and health restarts use `handoff`; `Disable` and `Remove` use `disable`.
- `HostConfig.OnModuleState func(m Manifest, running bool)` — the daemon wires it to `gateway.Activate`/`Deactivate` and to linking programs: `HostConfig.LinkAgentBin func(name, target string) error`, `UnlinkAgentBin func(name string) error`, implemented in `internal/daemon` with the existing runtime alias mechanism. Remove `{"tariboy-scripts", "tscripts"}` from `runtimeAliases`.
- `gateway.NewSocketBackend(socketOf func(module string) (string, bool)) Backend`.
- Daemon wiring: `moduleapi.New`, `gateway.New`, `api.SetGateway`, `api.SetModuleAPI`, `ManagerConfig.ModuleRoutes`, `Runtime: manager.ModuleRuntime`. `toolcheck` requires `tscripts` only when a module with that `agent_bins` name is active.
- A fake protocol 2 module in `internal/core/modulehost/helper_test.go` (`TARIBOY_FAKE_MODULE=module`): serves `/health`, `/commands/…`, `/tools/…`, `/hooks/…` and records hook calls.

- [ ] Tests: each stop path sends its reason before the signal; a hung `module.stop` does not delay stop beyond 5 s plus the grace; a module reaching `running` makes its command reachable through a real `api.Server` on a unix socket and its agent route through a real tools socket; a crash makes both answer 503 and the restart brings them back; the program link appears and disappears.
- [ ] Implement, `go test ./internal/core/modulehost ./internal/gateway ./internal/daemon`, commit.

### Task 10: Module SDK

**Files:** Create `internal/modkit/{module.go,command.go,envelope.go,client.go,events.go,lock.go,db.go}` with tests.

**Produces:**
- `modkit.Command{modproto.Command; Handler func(ctx context.Context, r Request) (any, error)}`; `modkit.WithResult[T any](c Command) Command` (uses `apischema`); `Request{Params map[string]any; Caller, Principal, Agent, Iteration string}` with typed accessors `String`, `Int`, `OptInt`.
- `modkit.Error{Status int; Code, Msg string}`; `WriteOK(w, v)`, `WriteError(w, err)` writing the operator envelope (`{"ok":true,"result":…}` / `{"ok":false,"error":{"code","message"}}`); unknown errors → `500 internal`.
- `modkit.Module{Name, Version string; Manifest func() modproto-shaped manifest; Commands []Command; Routes func(mux *http.ServeMux)` (agent and raw routes)`; Hooks map[string]HookFunc}`; `HookFunc func(ctx context.Context, body json.RawMessage) (any, error)`; `(*Module).Handler() http.Handler` (also used in-process by tests); `modkit.Identity(r *http.Request) (caller, principal, agent, iteration string)`.
- `modkit.Run(ctx context.Context, m *Module, start func(ctx context.Context, env Env) error) error` — reads `TARIBOY_MODULE_SOCKET`, `TARIBOY_MODULE_WORKDIR`, `TARIBOY_DAEMON_SOCKET`, `TARIBOY_MODULE_TOKEN`; takes an exclusive `flock` on `<workdir>/module.lock` and exits non-zero when it is held; listens (socket mode 0600); prints the one-line handshake with protocol 2; serves until the context ends. `Env{Workdir string; Core Core}`.
- `modkit.Core` interface, implemented by `modkit.NewClient(daemonSocket, token string) *Client` and faked in tests: `SendMail(ctx, modproto.MailSendRequest) error`, `Agents(ctx) ([]modproto.AgentView, error)`, `Agent(ctx, name string) (modproto.AgentView, error)`, `Runtime(ctx, agent string, req modproto.RuntimeRequest) (modproto.RuntimeResponse, error)`, `Events(ctx, after int64, types []string, wait time.Duration) ([]modproto.Event, error)`, `Handover(ctx, table string) (modproto.HandoverResponse, error)`, `HandoverDone(ctx, table string) error`. Errors: `*modkit.CoreError{Status int; Code, Msg string}` for an answer from the core; a plain wrapped error for transport failures, tested with `modkit.IsUnreachable(err) bool`.
- `modkit.FollowEvents(ctx, core Core, types []string, load func() (int64, error), handle func(modproto.Event) error, save func(int64) error, onExpired func() error) error` — at-least-once; on `cursor_expired` calls `onExpired` then continues from the current end.
- `modkit.OpenDB(path string, migrations fs.FS, dir string) (*sql.DB, error)` (WAL, one writer, `internal/migrate`), `modkit.FormatTime(t time.Time) string` (same format as `store.FormatTime`).

- [ ] Tests: second instance on the same workdir fails; handshake line parses with `modulehost.ReadHandshake`; command dispatch, hook dispatch and envelope shapes; the client against a real `moduleapi.API` over a unix socket; `FollowEvents` redelivers after a handler error and calls `onExpired` on 410; `IsUnreachable` for a closed socket versus a 500.
- [ ] Add `internal/modkit/importguard_test.go`: packages under `internal/modules/` and `internal/modkit` import only the allowed list (Global Constraints), modelled on `tbox/internal/importguard`.
- [ ] Implement, `go test -race ./internal/modkit`, commit.

### Task 11: Script protocol package

**Files:** Create `internal/scriptproto/{protocol.go,run.go,state.go}` by moving `internal/script/protocol.go`, `internal/shim/scriptrun.go` (`ScriptRunMode`, `ScriptState`, `RunScript`) and `internal/loop/scriptstate.go` (`CreateState`, `ProbeState`, `StatePath`, exported). Update `internal/shim`, `cmd/tariboy-shim`, `internal/workflowrun`, `internal/loop`, `internal/script` to use it; move the tests with the code.

Pure move: no behaviour change, the state file format and the `__script-run` argument stay byte-identical.

- [ ] Run `go build ./... && go test ./internal/scriptproto ./internal/shim ./internal/loop ./internal/workflowrun ./internal/script`, commit.

### Task 12: Scripts module: store and handover

**Files:** Create `internal/modules/scripts/{model.go,store.go,migrations/0001_init.sql,handover.go}` with tests (move `internal/script/store_contract_test.go` cases).

**Produces:** package `scripts` with `Definition`, `Run`, `CreateOnce`, `CreateSchedule`, `Completion`, `ResultPayload`, the error values and constants copied from `internal/script`, and `Store` with the same method set, opened by `OpenStore(path string, clock func() time.Time) (*Store, error)` through `modkit.OpenDB`. Schema: the three tables as they are after core migration 0052 (without the dead `quiet_exit` column), plus `meta(key TEXT PRIMARY KEY, value TEXT NOT NULL)` for the event cursor and handover marks.

`func (s *Store) ImportLegacy(ctx context.Context, core modkit.Core) error`: for the tables in order `scripts`, `script_runs`, `script_result_outbox`: skip when `meta` has `handover:<table>`; else read `core.Handover`, insert the rows and the mark in one transaction (`INSERT OR IGNORE`), then `core.HandoverDone`. A table already marked only calls `HandoverDone`.

- [ ] Tests: store contract tests pass on the module database; import of a three-table fixture keeps ids, statuses and unpublished outbox rows; a failure after the local commit and before `done`, followed by a second run, imports nothing twice and calls `done` (Review Focus 5); import with `done: true` and no rows is a no-op.
- [ ] Implement, `go test ./internal/modules/scripts`, commit.

### Task 13: Scripts module: supervisor and result publisher

**Files:** Create `internal/modules/scripts/{supervisor.go,logs.go,publisher.go}` with tests (move the cases of `internal/loop/scripts_handoff_test.go`, `scripts_remove_test.go`, `internal/scriptnotify/publisher_test.go`).

**Produces:**
- `NewSupervisor(cfg SupervisorConfig) *Supervisor` with `SupervisorConfig{Store *Store; Core modkit.Core; Self string` (path of the module executable, run as `<Self> __script-run -- argv…`)`; Clock func() time.Time; Log *slog.Logger; OnResult func()}`; methods `Start(ctx)`, `Stop(reason string)`, and the ten operations of today's `registry.ScriptControl` with the same signatures. Constants unchanged: poll 100 ms, cancel grace 2 s, log tail 64 KiB. No run timeout (the daemon never set one).
- Start of a run: `core.Runtime(agent, {Argv: ["sh","-c",command], ToolsSocket: true})`; env = response env + `scriptproto.ProtocolEnv()`; log at `<AgentDir>/scripts/<run id>.log`, created `O_EXCL` 0600, first line `cwd: …`. A `*modkit.CoreError` fails the run like a secrets error today; `modkit.IsUnreachable` leaves it pending for the next tick.
- Adoption at `Start`: same rule as `adoptRunningScripts` + `RecoverRunning`, through state files; works for runs started by `tariboy-shim __script-run` before the upgrade.
- `Stop("handoff")` forgets runs; `Stop("stop")` and `Stop("disable")` interrupt them (TERM, KILL after the grace, status `interrupted`, result enqueued).
- `Publisher`: `NewPublisher(store *Store, core modkit.Core, clock, log)`, `Wake()`, `Run(ctx)`; sends `modproto.MailSendRequest{From: "system:scripts", To: "agent:<name>", Kind: "script.result", IdempotencyKey: "script-result:<run id>", …}` with subject, text and data exactly as `scriptnotify`; same back-off; an unreachable core is a retry, not an attempt.

- [ ] Tests with a fake `modkit.Core`: one-shot success and failure; quiet exit 111 keeps a schedule and sends nothing; a published result stops a schedule; cancel of a run and of a definition; a run survives `Stop("handoff")` and a new supervisor adopts it and records the true exit code (Review Focus 2); `Stop("stop")` yields `interrupted` and one outbox row; runtime `CoreError` fails the run, unreachable core leaves it pending; publisher sends once across a retry.
- [ ] Implement, `go test -race ./internal/modules/scripts`, commit.

### Task 14: Scripts module: HTTP surface, manifest, hooks, executable

**Files:** Create `internal/modules/scripts/{module.go,commands.go,types.go,tools.go,download.go,hooks.go,events.go}`, `cmd/tariboy-module-scripts/main.go`, tests.

**Produces:**
- `scripts.Manifest(version string) host-compatible JSON` via `(*modkit.Module).Manifest`: name `scripts`, protocol 2, `exec: tariboy-module-scripts`, permissions `mail.send`, `agents.read`, `agents.runtime`, `events.read`; capability `scripts`; `mail.senders: ["system:scripts"]`, `mail.legacy_key_prefixes: ["script-result:"]`; the nine commands with today's paths, routes, argument lists, summaries and result types (`types.go` holds the moved result structs, names unchanged); group `script`; raw route `GET /api/agents/{name}/script-runs/{id}/download`; the eight agent routes; `agent_bins: [{name: tscripts, exec: tariboy-scripts}]`; hooks `agent.export`, `agent.import`, `data.snapshot`, `module.stop`; events `agent.removed`; `agent_data` `scripts`, `script_runs`, `script_result_outbox`; `legacy_tables` the same three.
- `scripts.New(cfg Config) *modkit.Module` and `scripts.Start(ctx, env modkit.Env) error` (open store, `ImportLegacy`, start supervisor, publisher and the event loop).
- Operator commands first call `core.Agent(name)` and answer what `getAgent` answers today for an unknown agent; script errors map as `internal/api/errors.go` maps them today (`not_found`, `script_active`, `script_mode`, `script_conflict`, `invalid_script`).
- Agent routes take the agent from `X-Tariboy-Agent` only and reproduce `scriptView`, `scriptRunView`, the description default and the deprecated `quiet_exit` handling.
- Events: `agent.removed` with mode `remove` or `purge` cancels the agent's active runs and deletes its rows created at or before the event time; mode `keep` is ignored. `onExpired`: list agents and delete rows of agents that no longer exist (Review Focus 3).
- Hooks: `agent.export` → the agent's rows of the three tables; `agent.import` → insert rows under the new agent name, rewriting ids (`scr-<old>-` → `scr-<new>-`, `srun-<old>-` → `srun-<new>-`), `log_path`, the outbox key and payload, and renaming the log and state files inside `<agent_dir>/scripts/`; accepts either `data` or `legacy_tables`; `data.snapshot` → `VACUUM INTO <dir>/scripts.db`; `module.stop` → `Supervisor.Stop(reason)`.
- `cmd/tariboy-module-scripts`: `manifest` prints the manifest; `--version`; `__script-run -- argv…` calls `scriptproto.RunScript`; otherwise `modkit.Run`.

- [ ] Tests through `(*modkit.Module).Handler()` with a fake core: each command and agent route returns the same JSON as the current implementation for the same state (port the assertions of `internal/commands/scripts_test.go` and the script cases of `internal/agentapi/agentapi_test.go` and `parity_test.go`); unknown agent; download sets `Content-Disposition` as today; export then import under a new name yields rows and files that agree; removal event deletes only older rows; expired cursor cleanup.
- [ ] Test the manifest: `modulehost.ParseManifest` accepts it; converting it with `gateway.RegistryCommands` gives, for each of the nine commands, the same OpenAPI operation and components as the current registry (compare against `internal/commands/testdata/openapi.json`).
- [ ] Implement, `go build ./cmd/tariboy-module-scripts && go test ./internal/modules/scripts`, commit.

### Task 15: Backup, restore, snapshot and removal report through modules

**Files:** Modify `internal/backup/{backup.go,restore.go}`, `internal/commands/{backup.go,daemon_types.go,agents.go}`, `internal/maintenance/maintenance.go`, `internal/store/removal.go`, `internal/daemon/phases.go`; tests.

**Produces:**
- `backup.Options.Modules ModuleExporter` with `Export(agent string) (map[string]json.RawMessage, error)`; `Meta` gains `Modules map[string]json.RawMessage` (`json:"modules,omitempty"`). The daemon's implementation calls `agent.export` on every running module that declares it; an installed module that declares the hook but is disabled or not running makes the backup fail with an error naming it; with `--modules=off` the same rule applies.
- `backup.RestoreOptions.Modules ModuleImporter` with `Import(module string, req modproto.ImportRequest) error` and `Available(module string) bool`; restore calls it after the files are unpacked and the core transaction commits, for each `Modules` entry and for legacy tables found in an old archive (grouped by `store.LegacyModuleTables`); an unavailable module is skipped and named in `Manifest`-adjacent return value `Skipped []string`. `RestoreResult` gains `SkippedModules []string` (`json:"skipped_modules,omitempty"`).
- `store.RemovalReport(mode RemoveMode, modules []ModuleData) (deleted, kept []string)` — module `agent_data` names are appended after the core names: deleted in `remove` and `purge`, kept in `keep`.
- Nightly backup: after the database copy, `data.snapshot` with `<base>/backups/db/modules/<name>-<stamp>/` for each running module that declares it; a failure is logged as a warning and old module snapshots follow the same `keep` count.

- [ ] Tests with a fake module: backup contains the section; backup fails for a stopped module with the hook; restore of a new archive and of an old archive with script tables calls import with the right payload; restore without the module succeeds and reports `skipped_modules`; removal report names; snapshot directory and warning path.
- [ ] Update the OpenAPI snapshot and UI types for `skipped_modules`. `go test ./internal/backup ./internal/commands ./internal/maintenance ./internal/store`, commit.

### Task 16: Switch-over: scripts leave the core

**Files:** Delete `internal/script`, `internal/scriptnotify`, `internal/loop/scripts.go` (keep `ModuleRuntime`, `ScriptRuntime`, `agentScriptEnv`, `GlobalShellEnv`, `agentShellEnv` in a new `internal/loop/runtime_env.go`), `internal/commands/scripts.go` and the script result types. Modify `internal/loop/{manager.go,tools_facade.go}`, `internal/agentapi/agentapi.go`, `internal/registry/registry.go` (`ScriptControl`, `Ctx.Scripts`), `internal/api/{server.go,errors.go}`, `internal/daemon/phases.go`, `internal/backup/restore.go` (script remapping removed), `internal/store/agent_tables.go` (the three tables become `Legacy: true`, `BackupOrder: 0`: deleted with the agent, absent from reports and backups), `internal/cli` and `cmd/tariboy` (module commands from disk), the affected tests, `scripts/tariboy-tasks-e2e.sh`.

**Produces:**
- `cli.LoadModuleCommands(reg *registry.Registry, modulesDir string) error` — for each `<modulesDir>/<name>` with an `active-version` marker, no `disabled` marker and a protocol 2 manifest, registers `gateway.RegistryCommands`; called for every invocation, before help; errors for one module are skipped with a warning on stderr.
- A test helper `internal/modules/scripts/scriptstest.Install(t, modulesDir)` writing the manifest the way an installation does, used by `cmd/tariboy/commandsdoc_test.go` so `docs/docs/reference/commands.md` keeps the script commands, and `scriptstest.Gateway(t, reg, core)` returning a gateway with the module served in-process, used by `internal/commands` tests (`TestOpenAPISnapshot`, `TestTypedResponsesMatchOpenAPI` and the script typed calls).
- `internal/daemon` test `TestDaemonRunsScriptThroughModule`: builds `tariboy-module-scripts` and `tariboy-shim` into a temp directory beside a test daemon (`testutil.RealHome()` for the nested build), creates an agent with the `scripts` capability, runs a one-shot script through the operator route and waits for the `script.result` letter.
- `TestUpgradeHandsScriptsOver`: a database seeded with legacy script rows, one of them a running run with a live `__script-run` process; after start the rows are served by the module, the run is adopted, exactly one letter arrives, and the core tables are no longer read (Review Focus 2 and 5).
- `TestCoreOnlyDaemon`: with `Modules: "off"` an agent is created, an iteration runs, a letter is sent, a request deadline fires and a scheduled letter arrives; `/tools/script/ls` answers `503 module_unavailable`; `script.ls` answers `404`.
- `TestModuleRestartKeepsRun`: `module restart scripts` during a run; the run finishes with its real exit code.

- [ ] Write the four daemon tests first and watch them fail.
- [ ] Remove the core code, move or delete the tests that covered it (the module tests of Tasks 12 to 14 replace them), fix compilation.
- [ ] Verify the contract: `go test ./internal/commands -run 'OpenAPI|Typed|RawMaps'` passes with the snapshot unchanged for every `script.*` operation and schema (`git diff internal/commands/testdata/openapi.json` shows only the additions of Tasks 8 and 15).
- [ ] `go build ./... && go vet ./... && go test ./...` (use `make test` ordering for `internal/cli` and `internal/core/modulehost`), commit.

### Task 17: Packaging and the core-only build

**Files:** `Makefile` (`BINARIES`, `build`, `DESKTOP_BINARIES`, new target `build-core`), `internal/selfupdate/selfupdate.go`, `scripts/{check-alpha-artifacts.sh,server-install-contract-test.sh,remote-provision-smoke.sh,product-alpha-e2e.sh,tariboy-tasks-e2e.sh}`, `desktop/src-tauri/src/{bundle.rs,remote-install.sh,cli_install.rs}`, and every count of binaries in the docs listed in Task 18.

- `make build-core` builds `tariboyd`, `tariboy`, `tariboy-shim` and `tariboy-mail` only. `make build` builds everything, now with `tariboy-module-scripts`.
- Add `tariboy-module-scripts` wherever `tariboy-module-telegram` is listed as a payload binary (the map from the research: `Makefile:5,55,349`, `selfupdate.go` `payloadBinaries`, `check-alpha-artifacts.sh:24`, `server-install-contract-test.sh`, `remote-provision-smoke.sh:80`, `product-alpha-e2e.sh:195`, `tariboy-tasks-e2e.sh:23`, `bundle.rs` `BINARIES` with its array length, `remote-install.sh:38`, `cli_install.rs` tests). It gets no managed link.
- Test `TestDaemonDoesNotLinkModules` in `cmd/tariboyd`: `go list -deps ./cmd/tariboyd` contains no `internal/modules/` package.

- [ ] Implement; run `make build build-core`, `./bin/tariboy version`, `scripts/server-install-contract-test.sh` if it runs offline, `. "$HOME/.cargo/env" && cargo check` under `desktop/src-tauri`; commit.

### Task 18: Documentation

**Files:** Create `docs/docs/architecture/modules.mdx` (model, core modules and external modules, manifest protocol 2, permissions, module API, gateway, hooks, event log, handover, lifecycle, `--modules=off`). Update `docs/docs/modules/index.mdx`, `docs/docs/modules/built-in/scripts.mdx`, `docs/docs/architecture/{index,iteration-loop,state-model}.mdx`, `docs/docs/binaries/index.mdx`, `docs/docs/development.mdx` (build-core, module tests, the module API snapshot), `docs/docs/security-controls.mdx` (`agents.runtime`), `docs/docs/support.mdx`, `docs/docs/remote-hosts.mdx`, `docs/internal-alpha-release-runbook.md` (binary counts), `README.md` (one paragraph), the routing table in `AGENTS.md` (row "Modules and the module API"), the docs navigation `meta.ts` beside the new page.

- [ ] Write in the style of the neighbouring pages (English). Run `cd docs && npm run doctor && npm run build`, commit.

### Task 19: Final verification

- [ ] `make check` in the background (it waits for the host check slot); fix every failure at its cause.
- [ ] `make full-check` once (the diff reaches e2e, packaging and desktop lists); report any step that cannot run on this host with its output.
- [ ] `git diff --check`, read the whole diff against `origin/main`, then open the pull request.
