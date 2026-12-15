---
title: Plugins
description: Understand Tariboy's built-in capabilities and instructions and its separately installed external plugin processes.
sidebar:
  label: Overview
  icon: plug
---

Tariboy uses the word **plugin** for two related but operationally different
extension mechanisms. An image may name either kind, but their installation,
execution, and prompt behavior are not the same.

<CardGroup cols={2}>
  <Card title="Built-in plugins" href="/docs/plugins/built-in" icon="package-check">
    Core capabilities such as context and messages, instruction-only plugins
    such as workdir, and capabilities provided by Tasks, Scripts, Assessments and Stores.
  </Card>
  <Card title="External plugins" href="#external-plugins" icon="unplug">
    Bundles that the daemon installs and supervises as subprocesses, modules
    included.
  </Card>
</CardGroup>

## Plugins and modules

A **module** is a plugin whose `plugin.json` declares
`protocol_version: 2`. It uses the same plugin host, install directory,
`tariboy plugin …` commands and state as a protocol 1 plugin, and it can also
add operator commands and routes, agent tool routes and agent programs, keep
its own database, and call the daemon's module API. **Core modules** ship with Tariboy
beside `tariboyd`. The daemon installs and supervises them by default.
`scripts` provides agent scripts. `tasks` provides Native Tasks, Goal
and workflows. `assessments` stores assessments and computes metrics.
`stores` manages build sources, image transfers and `image-creator`.
`compose` manages team imports and setup. `telegram` connects forum topics
and agent mail. Every other module is an **external module**.
See [Core and modules](/docs/architecture/modules) for the protocol 2 contract
and for operating modules.

## Choose the right model

| Property | Built-in plugin | External plugin |
| --- | --- | --- |
| Implementation | Daemon, core module, bundled shim, or prompt instruction | Separately distributed executable |
| Installation | Ships with Tariboy | `tariboy plugin install <directory>` |
| Runtime process | One supervised process for each active core module | One supervised process per active plugin name |
| Image declaration | `plugins: [{name: context}]` | The installed plugin name |
| Version selection | Tariboy release | Active installed version; images select by name |
| Prompt injection in schema v2 | Never implicit | Never implicit |
| Agent Skill packaging | Only when explicitly listed under image `skills` | Only when an explicit image skill directory resolves into the plugin tree |

Schema-v2 images receive exactly the plugin names they declare. Most built-ins
enable a capability; `workdir` is instruction-only. Neither class inserts
instructions into the prompt. List every static instruction and runtime marker
under the image's ordered `prompts` template. See [Images](/docs/images) for the
complete manifest contract.

### Plugins of an existing agent

`tariboy agent plugins NAME` shows the plugin list of an agent.
`tariboy agent plugins NAME --value loop,mail` replaces it (HTTP
`POST /api/agents/{name}/plugins` with `value` as a comma list or a string
array). The new list applies from the next iteration. A running iteration
keeps its plugins and is not interrupted.

A schema-v2 image carries the skills of its plugins, so the list can only hold
plugins of the agent's active image. You can remove plugins of the image and
add them back, but you cannot add a plugin that the image does not have. An
unknown or repeated name returns `bad_plugins` (HTTP 400). A known plugin that
is not in the image returns `plugin_not_in_image` (HTTP 400). To add a plugin,
build an image with it and select that image with `tariboy agent image set`.
For a schema-v1 image, the list joins the core plugins, as `agent run` does.

A new image replaces the list with the plugins of that image. This occurs
after `agent image set` and also after a rebuild of the agent's image ref.
Run `agent plugins` again after the new image is active if you need a smaller
list. An empty list is allowed, but an agent without `loop` has no
`i-am-done` and cannot finish an iteration itself.

Prompt assets and Agent Skills are separate declarations. A plugin directory
such as `$PLUGINS/jira/2.5.0/skills/triage` becomes a packaged Agent Skill only
when an image lists it under `skills: [{dir: ...}]`; placing content under a
plugin's own skills directory does not opt it in automatically. At runtime Tariboy
uses a generated local plugin for Claude Code, a bounded prompt catalog for
Codex CLI, and an isolated config overlay for OpenCode. These integrations are
additive to each harness's normal global and CWD discovery. Native duplicate
precedence remains harness-owned; the Codex image entry points to its exact
absolute `SKILL.md` path rather than replacing a native entry.

## External plugins

An external plugin is a subprocess the daemon spawns and supervises. It binds
an AF_UNIX socket, prints a one-line JSON handshake, then serves `/health` and
its type-specific HTTP endpoints.

### Plugin types

Types are defined in `internal/core/plugins`:

- **`mail-source`** sends letters through `POST /api/plugin/mail`.
- **`mail-sink`** receives the letters addressed to it at `POST /deliver`.
- **`tool`** and **`harness`** are accepted in a manifest, but the daemon
  connects nothing to them yet.

### Mail

A plugin takes part in the [mailbox](/docs/architecture/messaging) as the
principal `plugin:<name>`. Its manifest declares what it does with mail, and
each flag needs its type:

```json
{
  "types": ["mail-source", "mail-sink"],
  "mail": {"send": true, "receive": true}
}
```

- **Inbound.** `POST /api/plugin/mail` with `{to, subject, text, kind, data,
  notice, idempotency_key}`, authenticated by the plugin token
  (`Authorization: Bearer …` or `X-Plugin-Token`), sends a letter from
  `plugin:<name>`; it is a request unless `notice` is set. The response holds
  the letters written. A repeated `idempotency_key` returns the existing letter
  and writes nothing. When the recipient agent's inbox is at its
  `messages_max_queue` cap, the letter is stored dead with reason
  `queue_limit` and the route answers `409 inbox_full`, so the plugin can tell
  its user. A plugin without `mail.send` gets `403 forbidden`, and so does a
  letter whose `kind` a module or the core owns (see
  [Letter kinds](/docs/architecture/modules#letter-kinds)).
- **Outbound.** The plugin host drains the inbox of `plugin:<name>`: it calls
  the plugin's `POST /deliver` with `{letter}` for each open letter and closes
  the letter with `close_note = delivered` when the call succeeds. A failed
  delivery stays open, is retried, and is dead-lettered after five attempts.
  The host wakes the drainer after a committed send; a 5-second fallback timer
  retries failed deliveries. A plugin receives only letters addressed to it, so
  it never sees its own letters.

There are no subscriptions, matchers or watches: a plugin that wants an agent
to receive something sends it a letter. An operator queue trigger can turn a
plugin event into a new task without giving the plugin authority over any
existing task: the plugin sends a letter to `queue:<prefix>`, which is matched
once and creates an ordinary Native Task. See [Task
workflows](/docs/task-workflows#queue-triggers).

### Installation and versioning

Install an external bundle from a daemon-accessible directory:

```bash
tariboy plugin install ./my-plugin
tariboy plugin ls
tariboy plugin inspect my-plugin
```

Third-party external plugins are optional and installed separately. A
first-party plugin may instead ship as a sibling Tariboy executable; the daemon
ensures its reserved manifest at startup through the same supervised-process
and versioned-directory path. Immutable versions live side by side under
`$PLUGINS/<name>/<version>`. Exactly one
version is active and one process is supervised per plugin name. Reinstalling
identical bytes is idempotent; different bytes at an existing name/version are
rejected.

| Command | Effect |
| --- | --- |
| `tariboy plugin disable NAME` | Stops the plugin, keeps its files and data, and writes the marker `$PLUGINS/<name>/disabled`. The state survives a daemon restart. |
| `tariboy plugin enable NAME` | Removes the marker and starts the plugin. |
| `tariboy plugin restart NAME` | Stops and starts the plugin in place. |
| `tariboy plugin rm NAME` | Stops the plugin and deletes `$PLUGINS/<name>/`, its working directory included. |
| `tariboy plugin logs NAME` | Shows `$PLUGINS/<name>/logs/plugin.log`. |

`plugin rm tasks` deletes the private database. It requires `--force`
while the supervisor is active, including during startup and restart
attempts. Use `plugin disable tasks` to preserve the database.
Read the [removal and retry rules](/docs/architecture/modules#install-enable-disable-and-remove)
before removing it.

`disable`, `restart` and `rm` wait up to 15 seconds for the process to stop. A
bundled plugin that the operator disabled stays disabled across daemon starts,
the Telegram plugin included: a newer bundled version is installed, but it does
not start.

Plugins run in their own sessions, so a daemon that was killed leaves them
running. Before a plugin starts, the daemon stops a process that still listens
on the plugin's socket when it can prove the process is that plugin's own: it
has the daemon's user id, this daemon did not start it, and its executable or
working directory lies under `$PLUGINS/<name>/`. Any other process is left
alone with a warning in the daemon log. See [Leftover
processes](/docs/architecture/modules#leftover-processes-from-an-earlier-daemon).

`tariboyd --modules=off` or `TARIBOY_MODULES=off` starts no plugin process at
all, protocol 1 plugins included. See [Core-only
mode](/docs/architecture/modules#core-only-mode).

An image selects an external capability by name, not by installed version.
Activating another installed version therefore changes what future launches of
that named plugin run without changing the image manifest. Keep any static
guidance explicit in the image template, normally with a `$PLUGINS/...` prompt
path.

### Operator CLI and settings contributions

An external manifest may declare `operator_commands` and `settings`. Command
paths are relative to the plugin name: a `telegram` manifest command named
`chat.setup` becomes `tariboy telegram chat setup`. The CLI obtains these
descriptors from the selected running daemon and invokes them through the
existing generic plugin action endpoint. Core commands remain available when
the daemon is down; contributed commands require the daemon that supplied
their schema. Secret command arguments are file-or-stdin inputs and are never
accepted as token values in argv.

Settings descriptors use only Tariboy's built-in string, password,
integer-list, status, and action controls. Desktop renders them under the
route-selected host's **Settings → Integrations** page, one tab for each plugin. Passwords are
write-only. A plugin cannot inject JavaScript, HTML, CSS, React components,
routes, or assets into the CLI or Desktop process. The daemon validates command
names, field types, required values, action fields, and namespace ownership
before forwarding an action to the supervised plugin.

## Bundled Telegram plugin

`tariboy-plugin-telegram` is installed and enabled automatically beside each
packaged daemon. The program uses protocol 2 and keeps its plugin commands,
settings and mail address. It uses the [private module API](/docs/architecture/modules#telegram-commands)
for commands and mail. The operator must first create a Telegram supergroup, enable
topics, add the bot, and give the bot permission to manage topics. Bots cannot
create a group, enable forum mode, or grant administrator rights, and Tariboy
never changes user or bot permissions.

Configure the bot with an owner-only token file (or stdin), then bind the
existing forum supergroup:

```bash
tariboy telegram configure --token-file ./telegram-token --allowed-uids 123,456
tariboy telegram chat setup --chat-id -1001234567890
tariboy telegram status
```

The same fields and actions are available for the selected host under
**Settings → Integrations → Telegram**. The token is write-only. An empty
allowed UID list is deny-all: no message or command is accepted, including from
the configured chat, and discarded update offsets still advance so old
messages cannot run after access is enabled later. Allowed users do not need to
be chat administrators.

Setup accepts only a forum `supergroup` and verifies the bot can manage topics.
It creates a `tariboyd` management topic and one retained topic per current
agent; reconciliation creates topics for later agents. Deleting an agent does
not delete its topic. If a mapped topic is removed in Telegram, the next agent
reply creates and records a replacement.

The management topic supports:

```text
/help
/agents
/agent create NAME IMAGE
/agent show NAME
/agent set NAME FIELD VALUE
/start NAME
/stop NAME
/kill NAME
/tasks [NAME]
/task show KEY
/task create QUEUE TITLE
/task assign KEY AGENT
/task status KEY open|in_progress|done|cancelled
/task comment KEY TEXT
```

Each agent topic supports the same lifecycle and task operations with the
agent implied:

```text
/help
/start
/stop
/kill
/tasks
/task show KEY
/task create QUEUE TITLE
/task assign KEY
/task status KEY open|in_progress|done|cancelled
/task comment KEY TEXT
```

`/help` prints the complete list for its topic. `/agent set` permits only
alias, image, harness, model, effort, working directory, interactive mode, and
loop interval, timeout, and policy settings; it cannot set environment variables or secrets. Ordinary
text in a live agent topic is sent as a letter from `plugin:telegram` to the
mapped agent, a request whose subject is the first line of the text, cut to
60 characters. Its
Telegram update is marked read only after the daemon has stored the letter.
When the agent's inbox is full, the plugin answers in the topic that the
message was not delivered. The agent answers with `tmail reply`, which
addresses `plugin:telegram`, and the plugin's `/deliver` posts each letter
from `agent:<a>` to that agent's topic. An agent writes to the customer's
Telegram unprompted with `tmail send --to plugin:telegram`. A message
without text uses its caption; one with neither, such as a sticker or an
uncaptioned photo, is dropped. Media files themselves are not delivered.

A message an authorized user forwards into an agent topic, from a channel, a
user, a hidden user, or a chat, reaches the agent with a first line naming its
source, for example
`Forwarded from channel "News" (@news) https://t.me/news/123:`, followed by the
original text. The post link is present only for public channels. The message
`data` also carries `telegram_forward` with `type`, `date`, and, when Telegram
provides them, `name`, `username`, `user_id` or `chat_id`, `message_id`,
`link`, and `author_signature`. Forwarded text never runs as a command, even
when it starts with `/`, and forwarded messages in the management topic are
ignored.

Private chats, other groups, the general topic, anonymous posts, unknown
topics, reactions, edits, and webhooks are not supported.

## Related reference

- [Built-in plugins](/docs/plugins/built-in) lists every built-in
  capability and its command surface.
- [Core and modules](/docs/architecture/modules) defines protocol 2 modules,
  the module API and the core modules.
- [Agent capability scripts](/docs/binaries/agent-tools) explains skill-local
  launchers and the `tasks` compatibility shim used inside an agent.
- [Mail](/docs/reference/mail) defines letters, `tmail`, the mail routes,
  schedules, and script results.
- [Command reference](/docs/reference/commands) lists operator and agent
  commands.
