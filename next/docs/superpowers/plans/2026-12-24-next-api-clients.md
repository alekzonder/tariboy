# Next API clients Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Generate independent Go and TypeScript clients for the operator API and module services.

**Architecture:** Typed Go declarations supply OpenRPC and OpenAPI. A checked-in offline snapshot and the live endpoints share exporters. Each language owns one transport per target and generated packages call it.

**Tech Stack:** Go 1.26.3+, rpckit, moduleproto, commandkit, TypeScript, browser fetch and WebSocket.

**Spec:** [Design](../specs/2026-12-24-next-api-clients-design.md)

## Global Constraints

- Work in next/ on feat/next-api-clients. No old distribution imports. Each Go module builds with GOWORK=off.
- JSON-RPC 2.0, OpenRPC 1.4.x with Draft 7, OpenAPI 3.1.1. Start independent API versions at 1.0.0.
- Retain 1 MiB frames, 32 pending calls, 16 watches, 30 second timeout, 64 KiB terminal input and dimensions 1…65535.
- Isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners. Never use live state or port 9990 in tests.
- No deployment until both the feature and release changes have passed checks and landed by rebase.

## Review Focus

- Provider replacement during a write must fail before invoking an incompatible service.
- WS tickets must be single-use even for simultaneous upgrades.
- Identical watch IDs on different targets cannot cross-deliver data.
- Hostile schema references and component names cannot read files or inject code.
- A prefixed proxy URL and a reconnect must preserve the target and drop failed writes.

---

### Task 1. Module contract lifecycle and version checks

**Files:** libs/moduleproto/protocol.go, core/internal/module/process.go, core/services.go, libs/rpckit/protocol.go and call paths, modules/{tasks,echo}/contract.go, associated tests.

**Interfaces:** Export `(*core.Services).Contracts() map[string]moduleproto.Contract` for current providers including untyped ones. Contract has Version string and Methods []rpckit.Method with fully qualified names, raw JSON schemas, public input only. `rpckit.WithAPIVersion(ctx context.Context, version string) context.Context` sets x-tariboy-api. Use the private channel to transfer the compact declarations behind OpenRPC. Export identical JSON via `go run . --api-contract` within each provider without state.

- [ ] Write TestModuleContracts to check typed queues, Echo ping, private method exclusion, disabled and old providers, and a wrong major rejecting a write with zero handler calls.
- [ ] Run `go test ./libs/moduleproto/... ./core/... ./modules/tasks/... ./modules/echo/...` and confirm missing contract support.
- [ ] Negotiate the new capability before readiness. Validate owner, schema references and manifest coverage. Recheck the version on the selected live session. Preserve grants and caller identity.
- [ ] Run the same tests and `go test ./libs/rpckit/...` to green, including HTTP, WS, batch and private calls.
- [ ] Commit module lifecycle changes by path.

### Task 2. Browser authorization and HTTP contracts

**Files:** internal/config, internal/daemon/transport/{auth,server,terminal,tickets,openapi}.go, libs/rpckit/websocket.go, tests.

**Interfaces:** `transport.OpenAPI(kind Listener) ([]byte,error)` uses zero for offline union. Server routes contract GETs to `s.serveContract(w,q)` after authentication. POST /ws-ticket takes {target:"rpc"|"terminal",id?:string}, returns {ticket:string,expires_in:30}. WS protocols tariboy.v1 and ticket.<base64url>.

- [ ] Write TestBrowserTicket and TestOrigins with a concurrent replay, wrong route, invalid certificate, revoked session, disallowed preflight and same-origin regression.
- [ ] Run `go test ./internal/daemon/transport ./internal/config` and observe missing routes.
- [ ] Add exact optional origin configuration, bounded single-use tickets and revalidation on both WS routes. Declare public login, self-service, tickets and transport operations in OpenAPI.
- [ ] Run the same tests plus `go test ./internal/daemon/... ./libs/rpckit/...` to green.
- [ ] Commit authorization and HTTP schema changes by path.

### Task 3. Browser connection

**Files:** sdk/typescript/runtime.ts, sdk/typescript/runtime.test.ts and browser fixtures.

**Interfaces:** Export createConnection, anonymous, bearer, session and Connection. Generic `call<R>(method:string,params:unknown,version:string,options?:CallOptions):Promise<R>`, `watch<R>(method:string,params:unknown,onData:(data:R)=>void,onError:(error:Error)=>void):Promise<() => Promise<void>>`, `http<R>(path:string,body:unknown):Promise<R>`. Use relative paths for the proxy and task 2 ticket exchange.

- [ ] Write tests for two simultaneous targets, prefixed URLs, early notifications, stale IDs, disconnect on write, credentials and ticket failures.
- [ ] Run `node --experimental-strip-types --test sdk/typescript/runtime.test.ts` on Node 24 to confirm missing runtime.
- [ ] Implement HTTP, WS, thread events, terminal, login and cancellation. Handle 64-bit JSON fields without rounding and communicate the codec interface to the generator.
- [ ] Repeat tests and exercise browser transport through a real browser with isolated targets.
- [ ] Commit browser runtime by path.

### Task 4. Core and aggregate documents

**Files:** internal/daemon/transport/contracts.go, internal/api/api.go, internal/daemon/transport/server.go, internal/contract, cmd/clientgen, associated tests.

**Interfaces:** Build an offline Core snapshot and live OpenRPC from registry methods plus watch metadata and task 1 declarations. Attach HTTP schemas from task 2. GET /openrpc.json, /api/core/openrpc.json, /api/modules/{name}/openrpc.json and /openapi.json.

- [ ] Write TestContracts for public-only methods, named parameters, notifications, local references, watchability and module aggregation.
- [ ] Run `go test ./internal/contract ./internal/daemon/transport` to confirm missing builder.
- [ ] Convert the reflector dialect, resolve definitions into unique component namespaces, share watch registration with offline export and restrict route visibility to normal operator listeners.
- [ ] Repeat tests, compare registry methods against exported methods and regenerate the existing CLI catalog.
- [ ] Commit the exporter and routes by path.

### Task 5. Client generation, Go transport and integration

**Files:** cmd/clientgen, internal/clientgen, sdk, api, modules/*/api, Makefile, scripts, docs/docs.

**Interfaces:** `go run ./cmd/clientgen -input FILE_OR_URL -lang go|ts -out DIR`. Generate type-safe method wrappers, watches and HTTP operations. Reuse rpckit.Call via a version-bearing context for peer clients. Core requires an operator connection.

- [ ] Write TestGenerate with recursive types, unknown references, unsafe names, conflicting identifiers, optional fields, 64-bit values and output protection. Write integration consumers for modules, Core and HTTP.
- [ ] Run `go test ./internal/clientgen` and confirm missing generation.
- [ ] Implement profile parsing, bounded input and deterministic generation for both languages. Add shared Go runtime and generated SDK snapshots. Integrate make generate-clients and drift checks. Update user and developer documentation.
- [ ] Check strict TypeScript and Go consumers including Relay → Echo, run isolated browser and Go interoperability tests, `make full-check` and `git diff --check`. Review the whole diff.
- [ ] Commit clients and integration checks by path.

### Task 6. Delivery

- [ ] Push the feature branch, create the PR, monitor checks, fix failures and rebase merge only when green.
- [ ] From updated main create a release branch, run `bash scripts/set-version.sh 0.919.0` if 0.918.0 is still current, write release notes and run isolated `make full-check`.
- [ ] Merge the checked release PR by rebase, tag the verified main commit, monitor publication and verify the five assets and stable Latest.
- [ ] Inspect existing installation and active work before updating this server via the managed next updater. Verify installed version and health, preserving initial daemon state and rollback path.
