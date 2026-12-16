# Telegram module implementation plan

> **For agentic workers** — REQUIRED SUB-SKILL superpowers:subagent-driven-development. Use the checkbox steps below and one combined review.

**Goal** — Run the bundled Telegram integration entirely over the private module API.

**Architecture** — Reuse the supervised host, module mail route, command registry and Tasks gateway. Keep the existing executable and module contributions.

**Tech stack** — Go, protocol 2, modkit.

**Spec** — [Telegram](../specs/2026-12-14-telegram-module-design.md). Base `d2ebb231`.

## Global Constraints

- Follow AGENTS.md. Use focused failing tests first. Temporary base and runtime, disabled or random HTTP, fake Telegram only. Clean installation prepared by operator. No release, migration, new dependencies or unsolicited features. Preserve unrelated work. Inspect scoped diff and commit only owned files using git commit --only -F - with a quoted heredoc.
- Contract for all tasks is `modproto.PermTelegramCallbacks = "telegram.callbacks"`, private POST `telegram/command` with `modproto.TelegramCommand{Command string, Params map[string]any}` JSON fields `command`, `params`. Standard module envelope. Use command operation IDs and current registry argument names. T3 supplies these declarations. T1 supplies `modulehost.TelegramManifest(version string) Manifest` and `(*Host).PrepareTelegram(ctx context.Context, source BundledModule, coreSocket string) error`. T2 supplies the executable and its manifest output. Coordinate manifest data with T1 before implementation.
- Agent command names are agent.ps, agent.run, agent.inspect, agent.start, agent.stop, agent.kill, agent.alias.set, agent.reprovision, agent.harness, agent.model, agent.effort, agent.cwd, agent.interactive and loop.{interval,timeout,hard-timeout,max-idle,on-timeout,on-error}. Task names are tasks.list, tasks.get, tasks.create, tasks.update and tasks.comments.add. Keep parameters limited to those used by today's commands. Mail goes to mail/send.

### Task 1 — Pin and supervise Telegram

**Files** — internal/core/modulehost, internal/modules/telegram/manifest{,_test}.go and the shared Telegram declaration agreed with T2.

- [ ] Move manifest ownership out of the bot. Preserve settings, operator actions and mail sink/source. Supply protocol 2, mail.send and the Telegram callback permission. Share one declaration with the executable without an import from the bot to the module host or the daemon to the bot.
- [ ] Reuse supervised launch, permissions and verification, allowing the existing exact executable for this one provider. Check the manifest reader, missing binary, modules-off, per-life private socket and original inbox delivery. Keep protocol 1 unchanged. Ensure only the pinned provider receives the new permission.
- [ ] Run focused host tests. Record results and commit.

### Task 2 — Move the bot to the private client

**Files** — cmd/tariboy-module-telegram and internal/modules/telegram except manifest{,_test}.go.

- [ ] Replace operator paths with named calls and the module mail endpoint. Keep existing reply formatting, editable fields, topic scope, errors, timeouts, revision checks and update idempotency. Send the bearer on every request.
- [ ] Serve the existing inbound actions, routes and delivery using modkit with the workdir lock and protocol 2. Print the matching manifest on request. Keep version output.
- [ ] Adapt the routing and round-trip tests, including a real module mail handler. Run the bot package tests. Record and commit.

### Task 3 — Bind the private command surface and activate the provider

**Files** — internal/modproto, internal/moduleapi, internal/daemon, internal/gateway, dependency guards and docs. Controller owns this task.

- [ ] Declare the contract. Reuse guardPrivate for Telegram. Validate requests and argument allowlists before dispatch. Bind core commands through registry.Call and Tasks through its existing gateway command path. Preserve errors. Exercise rejected commands and the Tasks-off case.
- [ ] Prepare Telegram on the private socket, remove the old discovery path and bot import, and verify real startup and contributions. Update the module API snapshot and affected product docs. Keep public routes unchanged.
- [ ] Check import boundaries, run affected tests and both CI jobs. Review and rebase merge after verification.
