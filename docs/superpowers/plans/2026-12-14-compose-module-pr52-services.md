# Compose PR 5.2 implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and review the tasks together before merge.

**Goal** — Give the Compose process the core operations required to manage a team and the first run.

**Architecture** — The daemon implements typed, private module calls. Team planning, archive work, choice of starter image and the onboarding loop move to the module at the switch. Keep today's operator handlers running until then.

**Tech stack** — Go, module API v1, modproto, modkit, existing core services.

**Spec** — [Compose](../specs/2026-12-14-compose-module-design.md). Base `f31c19c4`.

## Global Constraints

- Follow AGENTS.md. Tests use isolated base and runtime directories and disabled HTTP or isolated loopback. Fresh installation. No public API change, new binary, release or change to installed module behavior in this PR.
- Use focused TDD. Prefer existing typed calls and SDK error handling. Keep daemon imports out of the SDK. No operator socket in the module. Never grant a generic command runner, environment access, file reader or config writer. Keep exact identity checks on the host. A caller cannot set the actor, build initiator or source of the default registration.
- Keep output bounded, preserve public errors, handle cancellation and never replay a write on a lost response. Use small controlled deadlines in tests. Scope git diff and git commit --only to owned files. Use a quoted heredoc, no trailers.

Use `modproto.PermComposeCallbacks` (`compose.callbacks`).

Task 1 supplies `moduleapi.TeamCallbacks` and `daemon.moduleTeamCallbacks{cctx: cctx}`. Task 2 supplies `moduleapi.SetupCallbacks` and `&daemon.moduleSetupCallbacks{cctx: cctx}`. Set fields `TeamCallbacks` and `SetupCallbacks` of `moduleapi.Config`. Tasks 1 and 2 declare `teamRoutes` and `setupRoutes` using the existing route type in their own moduleapi files. Task 3 joins these slices into the main list. Each new route uses the dedicated permission on the private socket.

Task 3 supplies `composeRoute(path, operation, summary string, call func(context.Context, *Config, Req) (Res, error)) route` for JSON POST requests with paths starting `compose/team/` or `compose/setup/`. It verifies the relevant non-nil callback before calling. Use named request and result structs in modproto.

Task 3 also provides SDK `func (c *Client) composeCall(ctx context.Context, path string, in, out any) error` using caller deadlines. Tasks 1 and 2 add their public methods to Client, using callTimeout for quick reads, the caller's context for long work. Return normal error envelopes on failure.

## Review Focus

- Verify that only a trusted Compose process can call these services. The permission alone cannot authorize an arbitrary module.
- Reuse the same core implementation for both paths wherever practical. Cover the same data used by the current handlers and no secrets or unneeded config. Preserve exact integer fields and empty values.
- Preserve startup, manual retry, tool lookup, disabled Stores and removed registration behavior. Keep the synchronous build and registration waits separate from the quick status read.

---

### Task 1 — Supply the team operations

**Files** — New team files under `internal/{modproto,moduleapi,modkit,daemon}`, focused tests. Task 3 owns shared permission, routing and service wiring.

- [ ] Pin the exchange in tests. Use `modkit.Client` agent and group lists for the existing names, group and image checks. For export, provide a group snapshot with its lead and the exact fields consumed by `teamCompose` in `internal/commands/team.go`. Check availability of explicit image refs, including tags. Use a bounded list and split large requests client-side.
- [ ] Add typed create-group and run-agent calls. Delegate to the group provisioner and Control.Run with the same fields as `teamApplyYAML`. Keep group/image matching, reuse, partial per-agent results, cwd, harness, model, effort, interactive, modules and timeout. Preserve the authoritative checks at apply. Return typed errors for invalid input and missing resources. Pass real core errors through the existing error mapper.
- [ ] Test the SDK over an isolated socket, including missing images, an existing agent, invalid requests, canceled operations and a lost acknowledgement. Commit `Serve group and agent operations for Compose`.

### Task 2 — Supply first-run facts and actions

**Files** — New setup files under `internal/{modproto,moduleapi,modkit,daemon}`, `internal/daemon/module_setup.go`, setup-specific helpers in `internal/onboarding` as needed, focused tests. Task 3 owns shared permission, routing and service wiring.

- [ ] Test a single automatic start claim per daemon lifetime, including automatic setup off, and repeated status reads with no writes. Return the resolved source, automatic flag and catalog startup wait. An explicit retry is always available to the module.
- [ ] Return only the facts needed by the first-run UI. Include host tool and harness availability with install hints on demand, the published basic tags with build times, and the current default Store marker. Use the existing agent list for the count. Leave the cache and choice of tag in the module.
- [ ] Adapt the existing moduleSetupCatalog for a quick registration read, a setup read and default registration. Reuse the core conditional marker and removal logic. Check removal before automatic registration. A late completion cannot replace a removal. Start the basic build through callImageBuild with the actual Store name and fixed onboarding initiator. Long setup calls use caller cancellation. Never block a status read behind setup.
- [ ] Test with an isolated SDK client and stub catalog including removal, no provider and completion after the usual short timeout using controlled timers. Commit `Serve first-run facts and setup actions for Compose`.

### Task 3 — Register and verify the private boundary

**Files** — Shared files in `internal/{modproto,moduleapi,core/modulehost,modkit,daemon}`, module API snapshot, tests and `docs/docs/architecture/modules.mdx`.

- [ ] Add one private Compose permission and enforce pinned bundled identity on each service. Reject another module, untrusted names, absent grants and inactive identities. Do not activate a provider in this PR. Reuse existing request, error and response helpers.
- [ ] Define typed routes beneath the module API with the existing route table. Wire both service implementations from the daemon. Reuse current startup configuration and supervisor context. Keep the operator API and UI unchanged.
- [ ] Update the private snapshot through its generator and document the calls. Run affected Go packages and review the resulting module API diff. Commit `Register the private Compose services and their host boundary`.

## Verification

- [ ] Review the combined diff and focused test results. Confirm both CI jobs on the reviewed revision. Rebase merge, compare trees and verify pushed main.
