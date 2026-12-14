# Telegram over the module API

Stage 6 of [Core and modules](2026-12-07-core-and-modules-design.md) replaces the bundled Telegram process's operator socket dependency. One PR keeps the switch atomic.

## User contract

Keep the installed name `tariboy-plugin-telegram`, CLI contributions, Settings, UID filter, topic mappings, polling offset, forwarding, management and agent commands, and both directions of `plugin:telegram` mail. No release or data import. The operator prepares an empty installation. Disable, enable, restart, removal and modules-off follow the existing bundled lifecycle. Other protocol 1 plugins stay compatible.

## Boundaries

- The daemon pins the Telegram declaration and verifies the sibling using the existing supervised host. Retain the single existing executable name as an exact exception. Keep plugin action, routes and delivery handlers on the Telegram listener. Use the protocol 2 handshake and SDK workdir lock. Telegram contributes no public module commands.
- Use the private socket and per-life bearer for every callback. Send ordinary letters through module mail/send, preserving update IDs, forwarding metadata, idempotency, inbox-full handling and delivery acknowledgements.
- Telegram translates slash commands into a closed set of command names and parameters. One private POST `telegram/command` accepts this vocabulary. The host checks both name and allowed arguments. It invokes existing bound agent handlers and routes the five task operations to the active Tasks gateway. Never accept a URL, method, unrestricted command, caller identity or arbitrary agent settings. Preserve result JSON, revisions, command errors and request cancellation. No automatic replay.
- Keep topic discovery and agent listings consistent. Tasks being offline affects task commands only. No operator fallback or public API changes. The daemon imports no Telegram bot implementation, and the bot imports no daemon packages.

## Verification

Exercise the private listener, bot and mail fixtures, agent and task calls, lifecycle and import boundaries. Use a fake Bot API with isolated fixtures. A live bot or user account is unnecessary.
