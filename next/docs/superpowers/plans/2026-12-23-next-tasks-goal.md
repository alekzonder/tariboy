# Tasks and Goal Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver an optional Tasks server and ttasks to operators and agents, with durable mail-driven goals.

**Architecture:** Generic module packaging and authenticated calls belong to the runtime. An independent Go module owns SQLite state, policy and reliable delivery. Build and verify the host and domain independently before integrating them through the public module protocol.

**Tech Stack:** Go 1.26.3+, commandkit, moduleproto, rpckit, SQLite via modernc, goqu v9, goose v3.

**Spec:** [Approved design](../specs/2026-12-23-next-tasks-goal-design.md)

## Global Constraints

- Work in next/ on a worktree branch. No imports from the old distribution or product-specific names in core. Keep the four-program release, Echo compatibility and independent GOWORK=off builds.
- Isolated HOME, TARIBOY_BASE_DIR, TARIBOY_RUNTIME_DIR and listeners for every test. Run gofmt, git diff --check and inspect each diff before committing by path.
- No workflows, implicit status changes, old DB import or live PostgreSQL in this version. All writes authorize at the module boundary.

## Review Focus

- Interrupted multi-file installation must preserve private data and reject unknown files.
- Reusing an agent name cannot transfer an assignment, permission or pending letter.
- Moving a subtree must neither expose siblings nor silently lose the last-child notice.
- A partial tools environment must never call operator RPC.
- A replay after a committed send must not generate a second wake.

---

### Task 1: Provider packaging and program distribution

**Files:** Move examples/modules/echo to modules/echo and scripts/testdata/echo-host/examples/modules/relay to scripts/testdata/echo-host/modules/relay. Edit Makefile, go.work, scripts/{build-module.py,core-boundaries.py,test-core-boundaries.py,echo-test.sh}, libs/moduleproto/manifest.go, core/internal/module/{package,host}.go, core/prepare.go, internal/api/operations.go, internal/cli/{catalog.go,local/local.go,remote/params.go}. Add local/programs.go and tests in those packages. Update docs/docs/modules/index.mdx.

**Interfaces:** Manifest.Programs []Program with name and tools (local binding names). Build additional commands from cmd/NAME. Local module link PATH NAME and module unlink NAME operate on owned copies.

- [ ] Add host and manifest tests for extra files, changed approved client bytes, interrupted install and name collisions. Exercise `modules/echo`, relay and invalid make goals in echo-test.
- [ ] Run `bash scripts/echo-test.sh` and focused module tests. Expect missing new package layout or programs support.
- [ ] Move Echo and fix its module path and relative replaces. Discover modules/* safely for checks, retain import isolation. Extend preview, digest, install, recovery, verification and CLI approval to cover all declared executables. Keep old package digests compatible.
- [ ] Provide the active checked client in iteration bin for matching grants. Handle conflicts and local link/unlink per spec. Test occupied links, retained foreign files and grant withdrawal.
- [ ] Run `go test ./libs/moduleproto ./core/internal/module ./internal/cli/... && bash scripts/echo-test.sh`. Expect passing tests. Commit package and CLI support.

### Task 2: Authenticated provider calls, agent snapshots and conditional mail

**Files:** libs/moduleproto/{protocol,manifest}.go, core/{services,tools,modules,mail}.go, core/internal/agent/store.go, libs/mailkit/mail.go and matching tests. Update libs/moduleproto/README.md.

**Interfaces:** Optional manifest caller_context. Handlers receive moduleproto.Invocation{Caller Caller, Params json.RawMessage}, Caller{Kind,Name,Instance,Iteration string} with kind operator, agent or module. ServeWithClient(ctx context.Context,name,version string,reg *rpckit.Registry,run func(context.Context,Client)) error. New permitted core.agent.snapshot takes name and returns name, instance, running, latest_id, latest_status and capabilities (live names only). Conditional core.mail.send accepts optional if_instance for one agent.

- [ ] Test forged callers, stale recipient, name reuse, stopped agent and Echo compatibility. Run `go test ./core ./libs/moduleproto` to see missing contracts.
- [ ] Wrap only opted-in provider calls after host authentication. Propagate iteration from its tools socket. Scope background client to provider lifetime. Add core.iteration.finished to permitted subscriptions.
- [ ] Persist a unique agent instance across restarts. Return a consistent snapshot without private configuration. Compare the expected instance inside Mail's write transaction. Test deletion and recreation.
- [ ] Run `go test ./core/... ./libs/moduleproto/... ./libs/mailkit/...`. Expect pass. Commit runtime contracts.

### Task 3: Task store, access, tree, comments and migrations

**Files:** modules/tasks/{go.mod,go.sum,internal/store/} with migrations/sqlite/00001_initial.sql, store.go, access.go, tasks.go, comments.go, tree.go and matching tests.

**Interfaces:** store.Open(path string) (*Store,error), Store.DB *sql.DB, Store.Do(ctx context.Context, actor Actor, action string, in Input) (any,error). Actor{Name,Instance string,Operator bool}. Resolve live agents before writes. Store exposes ordered Goal candidates, pending deliveries, access checks and removal of stale instances to Task 4. Document concrete fields alongside the types.

- [ ] Write migration tests on temporary databases. Expect `GOWORK=off go test ./internal/store` from modules/tasks to fail before implementation. Apply embedded goose steps, reject incompatible histories and verify rollback + retained rows.
- [ ] Test missing task visibility, inherited access, removal, cycle, concurrent comments, explicit status transitions and cross-queue ordering. Reproduce failures before adding each operation.
- [ ] Implement the spec with parameterized goqu queries. Include P0–P3, P2 and 0 defaults, stable ties, model categories, revision checks, bounded pages and persisted idempotency.
- [ ] Test and implement recursive mentions, self and unknown names, both spellings and customer. Enqueue notices and public events with local changes. Assert one notice for simultaneous final closes, branch moves, reopens and reassignment without automatic transitions.
- [ ] Run `GOWORK=off go test -race ./internal/store`. Expect pass. Commit store and tests.

### Task 4: Goal, delivery, RPC and ttasks

**Files:** modules/tasks/{main.go,module.json,goal.go,delivery.go,commands.go,cmd/ttasks/main.go,internal/cli/}, matching tests, go.work and dependency pins.

**Interfaces:** Consume Tasks 1–3. One manifest supplies commandkit declarations to both clients. Operator delegates to tariboy tasks, agent uses core.tool.call. Persist one selection per iteration and at most one unread Goal notice per agent.

- [ ] Test cli mode selection with a recording operator command. Assert no invocation on incomplete environment. Test manual vs automatic selection, importance during an iteration, pause and retry with a real isolated store.
- [ ] Run `go test ./modules/tasks/...` and verify failures. Bind service handlers, validated caller, role checks and ttasks using only public contracts. Keep secrets out of diagnostics.
- [ ] Implement durable outbox retry with stable keys, sent letter acknowledgment lookup, grant and recipient checks. Reconcile on changes, restarts, finished events and reset. Test replay of accepted mail after lost reply.
- [ ] Run `go test -race ./modules/tasks/... && make build-module tasks`. Expect pass and both executables. Commit module integration.

### Task 5: Integration, release and deployment

**Files:** scripts/tasks-test.sh, Makefile, README.md, docs/docs/{development.mdx,architecture/modules.mdx,modules/}, modules/tasks/README.md. Release files via scripts/set-version.sh only.

- [ ] Start with a failing isolated CLI scenario, then verify both modes, ACL, mention wake and two Goal iterations, module restart and disable using stub harnesses. Document setup, static mail instructions, migrations and module-only installation.
- [ ] Regenerate RPC catalog with `go generate ./internal/cli/remote`. Verify independent builds, `make check` and `make full-check` including release smoke. Review and commit tested changes.
- [ ] Push feature branch, create PR, wait for required checks, rebase merge only when green. From merged main cut the next minor, check and merge release PR, tag next-vVERSION and verify five published assets. Check active work and host version before managed update. Install the trusted module and CLI separately, verify daemon and commands without creating live test data.
