# Local AI proxy Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Route every daemon model run through the local proxy with the harness's existing login.

**Architecture:** Extend the existing per-run lease and SQLite accounting. HarnessKit resolves destinations before starting the CLI. Core hands the prepared settings to the shim privately and the daemon keeps the gateway and audit.

**Tech Stack:** Go 1.26, net/http, Unix sockets, SQLite, prepared goqu, embedded goose.

**Spec:** [Local AI proxy](../specs/2026-12-25-local-ai-proxy-design.md)

## Global Constraints

- Work in next only. No imports from the previous distribution.
- Use temporary HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and private test listeners.
- No direct model fallback, session or stdout metering, provider key files or secret arguments.
- Support Linux and macOS. Leave tbox, embedded hosts and the release version alone.

## Review Focus

- A URL supplied solely by a project cannot receive an operator credential.
- A resumed process cannot reuse another run's routes.
- Cumulative streaming counters cannot double bill cached input.
- A live client must keep its port during daemon downtime.
- Configuration upgrades must preserve an explicit refusal to store bodies.

---

### Task 1: Harness routing

**Files:** libs/harnesskit/{catalog,launch,codex,acp,claude,routes,routes_test}.go

**Interfaces:** Add Config.ProxyRoutes(ctx context.Context) (map[string]Route,error), Route{Provider,BaseURL string}. Proxy.Routes carries verified destinations. Proxy.BaseURL ends in /v1. OpenCode uses /TOKEN/r/ID/v1 for each validated provider ID. Other clients use /TOKEN with the native API prefix.

- [ ] Add TestNativeProxyRoutes covering three modes, login inheritance, project-only overrides, auxiliary models, resume and fork. Assert no placeholder key or secret command argument.
- [ ] Run go test ./libs/harnesskit/... and observe missing routes.
- [ ] Resolve effective settings, validate supported protocols and configure the CLI for the selected mode. Keep test stub and existing embedded host behavior.
- [ ] Repeat tests and expect PASS. Commit the adapter change.

### Task 2: Bound upstreams

**Files:** libs/aiproxy/{proxy,forward,transcript,routes,routes_test}.go and migrations/sqlite/00002_routes.sql

**Interfaces:** Add Proxy.PrepareRoutes(ctx context.Context, o Owner, run string, routes map[string]Route) (string,error), Route{Provider,BaseURL string}. Empty route name identifies a single Codex, Claude or Cursor endpoint. Return a local URL ending /v1.

- [ ] Add TestBoundRoutes with two owners, wrong path, redirects, expired tokens, raw and escaped secret echoes, ChatGPT headers and Connect trailers. Expect one upstream call per valid request.
- [ ] Run go test ./libs/aiproxy/... and confirm missing API.
- [ ] Persist routes atomically with the lease, pin auth to the destination and preserve streaming. Restrict HTTP paths, redact audit and test upgrade with old data.
- [ ] Repeat tests and expect PASS. Commit the route change.

### Task 3: Pricing

**Files:** libs/aiproxy/{pricing,pricing_test,forward,proxy}.go and migrations/sqlite/00003_usage.sql

**Interfaces:** Extend Usage and counts for cache tokens. Config gains automatic pricing for daemon use. Keep the existing record and totalUsage methods.

- [ ] Add TestCachePrices with repeated stream counters, explicit rates, unpriced models, stale or invalid catalog and old data. Check cached tokens are priced once.
- [ ] Run go test ./libs/aiproxy/... and confirm missing counters.
- [ ] Use model prices from the bounded LiteLLM cache and fallbacks. Persist the original price result and immutable aggregate.
- [ ] Repeat tests and expect PASS. Commit pricing.

### Task 4: Lifetime and daemon defaults

**Files:** core/{options,prepare,thread_runtime}.go, core/internal/execution/{session,launch}.go, core/shim/session.go, internal/{config/config,daemon/daemon,cli/local/local,api/transcript}.go and adjacent tests.

**Interfaces:** A host preparation hook receives owner, run and harnesskit.Config before shim launch. Supply the route and a duplicated listener privately to the shim. Keep the lease until Finished. Restore a verified socket descriptor over local IPC.

- [ ] Test an isolated daemon without config, a prior disabled setting, explicit transcript_bodies false, retired key files and restart while the port is held.
- [ ] Run go test ./internal/config ./internal/daemon ./internal/cli/local ./core/... and confirm disabled usage or missing routing.
- [ ] Wire Tasks 1–3 into agent and standalone launches, preserve active binding on restart and guard legacy upgrades. Update CLI diagnostics and operator docs.
- [ ] Repeat tests, verify startup and recovery on loopback and commit the integration.

### Task 5: Integration

**Files:** scripts/agent-image-mcp.py, scripts/ and affected test fixtures, docs/docs/architecture/ai-proxy.mdx, docs/docs/security-controls.mdx, README.md, generated API and CLI catalogs.

- [ ] Exercise each mode with an isolated upstream, resume, second message, late finish, reindex twice and CLI usage. Assert new charges equal the captured traffic.
- [ ] Run failing contracts before adapting fixtures. Regenerate RPC metadata with go generate ./internal/cli/remote and make generate-clients when changed.
- [ ] Run make check and make full-check, review the complete diff and git diff --check. Record unavailable real CLI checks explicitly.
- [ ] Commit by path, open a PR, verify required CI and use rebase merge.
