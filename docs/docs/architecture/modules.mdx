---
title: Core and modules
description: What stays in the daemon core, how core modules and external modules run beside it, the protocol 2 manifest, the gateway, the module API, hooks, events, and how to operate modules.
sidebar:
  label: Core and modules
  icon: boxes
---

`tariboyd` without any module is the **core**. A **module** is a separate
process that the core starts, supervises, and talks to over HTTP on Unix
sockets. A module can add
operator commands, operator routes, agent tool routes and agent programs, and
it can keep its own database. It reaches the core only through the documented
[module API](#module-api).

This page describes the model, the contract a module implements, and how an
operator runs modules.

## The model

### Core, core modules and external modules

| Term | Meaning |
| --- | --- |
| Core | The daemon without modules: agents, iterations, the AI proxy, mail, schedules, published images, groups, backup and maintenance, and the module host itself. |
| Core module | A module shipped beside `tariboyd` and installed and enabled by default. `scripts` runs agent scripts. `tasks` runs Native Tasks, Goal and workflows. `assessments` stores assessments and computes metrics. `stores` manages sources, automatic builds, image transfers and `image-creator`. `compose` handles teams and first-run setup. `telegram` connects forum topics and agent mail. The core can run independently of all six. |
| External module | Any other module. The operator installs it from a directory. It speaks the same protocol, but it is not installed automatically and it cannot hold the permissions reserved for core modules. |

A module is a **plugin** whose `plugin.json` declares `protocol_version: 2`.
There is one extension mechanism: modules use the plugin host, the plugin
install directory, the plugin commands (`tariboy plugin …`) and the plugin
state. A protocol 1 plugin works as described in
[Plugins](/docs/plugins#external-plugins). Everything that this page says about
a module applies only to protocol 2.

### Processes and sockets

```mermaid
flowchart LR
  operator[Operator, Desktop or CLI] -->|operator API| api[tariboyd operator API]
  agent[Agent tool program] -->|per-agent tools socket| tools[tariboyd tools socket]
  api --> gw[Gateway]
  tools --> gw
  gw -->|/commands, raw routes, /tools, /hooks, /services| module[Module]
  module -->|/api/module/v1/ with the module token| mapi[tariboyd module API]
```

- The core creates the module's socket path and passes it in the environment.
  The module listens on it and serves `/health`, its commands, its routes and
  its hooks and services.
- The module calls the core under `/api/module/v1/` with the token it got at
  start. Most modules use the daemon socket. Tasks, Assessments, Stores, Compose and Telegram share a
  [private Unix socket](#tasks-startup) for these calls.
- The module process runs under the same account as the daemon.

### Ownership

| The core owns | A module owns |
| --- | --- |
| `tariboyd.db`, the agent directories, the event log, the plugin records | Its working directory `<base-dir>/plugins/<name>/workdir/` and any database in it |
| Starting, health-checking, restarting and stopping the module process | Its own child processes |
| Argument validation of the module's operator commands, and the identity of every caller | What its commands and routes do |
| Agent removal, agent backup and restore, the nightly database backup | Deleting, exporting, importing and snapshotting its own data through events and hooks |

A module never reads `tariboyd.db`. The core never reads a module database.
There are no transactions across the two: the core writes an event in the
same transaction as the change it describes, and the module applies it later.

### Go package boundary

The daemon implementation lives in `internal/core`. The six shipped module
executables use the module protocol and cannot link any core package.
Within the repository, `cmd/tariboyd` and the packages in `internal/core`
can depend only on core and the following shared packages under `internal/`.

- `apischema`, `modproto`, `scriptproto`, `storeproto`, `taskproto` and `telegramproto`
- `imagecontract`, `imagefile`, `imageref`, `portablearchive`, `rolefile` and `workflowproto/workflowfile`
- `migrate`, `recurrence`, `refstore`, `safefs`, `tidy` and `version`

Each entry permits just that package. Subpackages need their own entry.
The [dependency tests](/development#modules) check direct and indirect
production imports. Tests can use both sides through helpers such as
`internal/testutil/moduleapitest`.

### The Go SDK

The repository has an internal Go package, `internal/modkit`, that the core
modules are written with. It serves the module protocol (health, commands,
routes, hooks), takes a single-instance lock on `<workdir>/module.lock`, prints
the handshake, refuses a socket directory that group or other can access,
creates the socket with mode `0600`, and has a client of the module API,
including an event follower that handles `410 cursor_expired`. It is internal
to this repository: an external module, in Go or any other language,
implements the wire protocol on this page directly. A test in
`internal/modkit` limits what a package under `internal/modules/` may import
from the repository to `internal/modproto`, `internal/modkit`,
`internal/scriptproto`, `internal/storeproto`, `internal/taskproto`, `internal/telegramproto`,
`internal/workflowproto/workflowfile`,
`internal/workflowproto/workflowarchive`, `internal/apischema`, `internal/migrate`,
`internal/version` and other packages under `internal/modules/`. The guard
keeps the implementations under `internal/modules/tasks`,
`internal/modules/stores` and `internal/modules/compose` private to their respective modules. Among modules
and the SDK, only Stores can import the catalog in `internal/stores`
and the archive service in `internal/imageportable`. Only Compose may use
`internal/composefile`, `internal/imageref`, `internal/teamportable` and the
YAML library.
The task service in `internal/modules/tasks/tasks`
uses the SDK's time, SQLite and cleanup helpers.

## Manifest protocol 2

The manifest is `plugin.json` in the version directory of the module,
`<base-dir>/plugins/<name>/<version>/plugin.json`, as for every plugin. The
wire types are in `internal/modproto`; the validation is in
`internal/core/plugins/manifest.go` and `manifest_v2.go`.

### Example: the scripts module

The core module `scripts` prints its manifest with
`tariboy-module-scripts manifest`. This copy is abridged: the module declares
nine commands, and only `script.ls` is shown, with its component schemas
shortened.

```jsonc
{
  "name": "scripts",
  "version": "0.116.0",
  "protocol_version": 2,
  "exec": "tariboy-module-scripts",
  "description": "Agent scripts: one-shot and fixed-interval local commands run as the agent",
  "requires": {"core": ">=0.116.0", "modules": {}},
  "permissions": ["mail.send", "agents.read", "agents.runtime", "events.read"],
  "capabilities": ["scripts"],
  "mail": {
    "senders": ["system:scripts"],
    "legacy_key_prefixes": ["script-result:"],
    "kinds": [{"kind": "script.result"}]
  },
  "api": {
    "commands": [
      {
        "path": "script.ls",
        "summary": "List an agent's local scripts",
        "args": [{"name": "name", "type": "string", "required": true, "help": "agent name"}],
        "http": {"method": "GET", "path": "/api/agents/{name}/scripts"},
        "result_schema": {"$ref": "#/components/schemas/AgentScriptList"},
        "schemas": {
          "AgentScriptList": {"type": "object", "additionalProperties": false /* … */},
          "AgentScript": {"type": "object", "additionalProperties": false /* … */},
          "AgentScriptRun": {"type": "object", "additionalProperties": false /* … */}
        }
      }
      // script.run, script.schedule, script.rerun, script.runs, script.run-get,
      // script.logs, script.cancel, script.rm
    ],
    "groups": [{"path": "script", "summary": "Manage agent background scripts"}],
    "raw_routes": [
      {"method": "GET", "path": "/api/agents/{name}/script-runs/{id}/download"}
    ],
    "agent_routes": [
      {"method": "POST", "path": "/tools/script/run", "capability": "scripts"},
      {"method": "POST", "path": "/tools/script/schedule", "capability": "scripts"},
      {"method": "POST", "path": "/tools/script/rerun", "capability": "scripts"},
      {"method": "GET", "path": "/tools/script/ls", "capability": "scripts"},
      {"method": "GET", "path": "/tools/script/runs/{id}", "capability": "scripts"},
      {"method": "GET", "path": "/tools/script/logs/{id}", "capability": "scripts"},
      {"method": "POST", "path": "/tools/script/cancel", "capability": "scripts"},
      {"method": "POST", "path": "/tools/script/rm", "capability": "scripts"}
    ]
  },
  "agent_bins": [{"name": "tscripts", "exec": "tariboy-scripts"}],
  "hooks": ["agent.export", "agent.import", "data.snapshot", "module.stop"],
  "events": ["agent.removed"],
  "agent_data": [
    {"name": "scripts", "on_remove": "delete", "backup": true},
    {"name": "script_runs", "on_remove": "delete", "backup": true},
    {"name": "script_result_outbox", "on_remove": "delete", "backup": true}
  ],
  "legacy_tables": ["scripts", "script_runs", "script_result_outbox"]
}
```

### Fields

| Field | Meaning and rules |
| --- | --- |
| `name` | Plugin name, `^[a-z0-9][a-z0-9_-]*$`. |
| `version` | Directory name of this version. Not empty, no `/` or `\`, not `.` or `..`, and not a reserved entry name (`active-version`, `logs`, `workdir`, `plugin.sock`, `disabled`, and `embedded`). |
| `protocol_version` | `2`. A protocol 1 manifest that has any protocol 2 field is rejected. |
| `exec` | Executable file relative to the version directory. An absolute path or a path that leaves the directory is rejected; at start the resolved path, after symlinks, must stay inside the directory. |
| `description` | Optional text. |
| `types` | Optional for protocol 2. A listed type must be a known plugin type, and `mail.receive` still needs `mail-sink`. |
| `requires.core` | Empty, or exactly `>=X.Y.Z`. Install fails when the running version is lower. A leading `v` and a `-` or `+` suffix of the running version are ignored, and a running version that does not parse, such as a development build, passes. |
| `requires.modules` | Names of modules that must be installed, enabled or not. Only the names are checked; the version values are ignored. |
| `permissions` | Any of `mail.send`, `mail.send_as`, `mail.close`, `mail.read`, `mail.addresses`, `agents.read`, `agents.fields`, `agents.references`, `agents.runtime`, `runtime.environment`, `events.read`, `ai.limits`, `ai.usage`, `iterations.images`, `images.latest`, `images.portable`, `modules.call:<module>`, `iteration.focus`, `operations.write`, `compose.callbacks`, `telegram.callbacks`, `stores.callbacks`, `stores.workflows.read`, `audit.redelivery`. See [Permissions](#permissions). |
| `agent_fields` | The core agent fields whose projections this module owns and may write with `PUT agents/{name}/fields/{field}`. The one known field is `current_goal_task_key`. Needs `agents.fields`; shipped modules only. The `tasks` module declares exactly `["current_goal_task_key"]`. |
| `capabilities` | Agent capabilities the module provides. See [Install checks](#install-checks). |
| `mail.senders` | `system:<component>` names (`^system:[a-z][a-z0-9-]*$`) the module may send as. Needs `mail.send`. Core modules only, and never a sender of the core itself (`plugins.CoreMailSenders`: `system:proxy`, `system:schedule`, `system:tariboyd`). The core module `tasks` declares `system:budget`, `system:goal`, `system:tasks` and `system:workflow`. |
| `mail.legacy_key_prefixes` | Idempotency key prefixes that the core does not namespace, so keys of data moved out of the core keep their form. Each ends with `:` or `-` (the tasks module keeps `task-goal:` and the outbox key `tn-<hex>`). Needs `mail.send`. Core modules only. |
| `mail.kinds` | The letter kinds the module owns: a list of `{kind, reply, prompt_hint}`. See [Letter kinds](#letter-kinds). `mail.close` and `mail.read` need at least one kind. |
| `mail.address_schemes` | Recipient schemes the module owns, such as `queue`: a letter to `<scheme>:<name>` goes to the module once it has registered that address. Each matches `^[a-z][a-z0-9-]*$`, appears once, and is not a scheme the core resolves itself (`agent`, `group`, `plugin`, `system`, `user`; `mail.CoreAddressSchemes`). Needs `mail.addresses`. See [Letters to a module address](#letters-to-a-module-address). |
| `mail.send` | Optional; needs the `mail.send` permission. |
| `api.commands` | Operator commands. See [Commands](#commands). |
| `api.groups` | Command groups the module adds: `path` and `summary` are required. |
| `api.raw_routes` | Operator routes outside the command registry: a method and a path under `/api/`. Optional `stream: true` marks a `GET` route that a browser opens as a WebSocket or an event stream; `stream` on another method is rejected. See [Raw routes and agent routes](#raw-routes-and-agent-routes). |
| `api.agent_routes` | Agent tool routes: a method, a path under `/tools/`, and a `capability` the manifest declares. |
| `api.service_routes` | Typed routes on the module socket. Set `module_callable: true` on a service to share it with authorized modules through the core. See [Service routes](#service-routes). |
| `agent_bins` | Agent programs: `name` is a valid plugin name, `exec` a relative file that stays in the version directory. Core modules only. See [Agent programs](#agent-programs). |
| `hooks` | Any module can declare `agent.export`, `agent.import`, `data.snapshot`, `maintenance.nightly` and `module.stop`. Only shipped modules can declare `iteration.prepare` and `mail.tidy` (one provider each) or `agent.remove.check` (all enabled providers). See [Hooks](#hooks). |
| `events` | Event types the module reads: `agent.created`, `agent.removed`, `agent.changed`, `iteration.finished`, `agent.config_changed` and `customer.renamed` (the last three shipped modules only), and `ai.limit.exhausted` with the permission `ai.limits`. |
| `agent_data` | Per-agent data the module keeps: `name` and `on_remove`, which must be `delete`. `backup` is informational; the core backs up a module's data when the module declares `agent.export`. |
| `legacy_tables` | Core tables the module takes over once. Core modules only. See [Handover](#legacy-table-handover). |
| `ui` | Reserved and ignored. |

Route paths may not contain a `..` segment. The other protocol 1 fields
(`commands`, `operator_commands`, `settings`, `prompt`, `mail.receive`) keep their
protocol 1 meaning.

`tariboy plugin inspect` shows only the `send` and `receive` flags of the
`mail` section; the senders, key prefixes, kinds and address schemes are in
the manifest.

### Letter kinds

An entry of `mail.kinds` declares a letter kind the module sends and owns:

| Field | Meaning and rules |
| --- | --- |
| `kind` | Two or more dot-separated lower-case words, `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`, for example `task.question`. Listed once, and not a kind the core sends itself (`budget.warn`, `schedule.fire`; `plugins.CoreMailKinds`). |
| `reply.refuse` | Optional `{code, message}`. The core refuses a reply to a letter of this kind with `409 <code>` and the message; the agent tool, `tmail reply` and the operator mail API all answer it. `code` matches `^[a-z][a-z0-9_]*$`; `message` is not empty. `reply` without `refuse` is rejected. |
| `prompt_hint` | Optional line the iteration prompt shows under a letter of this kind, after its `data:` line. One line, no line break. |

The refusal message and the prompt hint are at most 500 bytes each and may
use two placeholders: `{letter.id}`, the id of the letter, and
`{data.<name>}`, the string value of the top-level field `<name>` of the
letter's `data` (`<name>` matches `^[a-z][a-z0-9_]*$`). Any other `{...}`
is a validation error. A `{data.<name>}` that is absent or not a string
renders empty in a refusal; a prompt hint with an empty value is left out.
The core keeps the rules of the enabled modules in memory and rebuilds them
when the set of modules changes.

A declared kind is the module's own to send, too. `mail/send` of the module
API and `POST /api/plugin/mail` of a protocol 1 plugin refuse a letter whose
`kind` another enabled module declares, or that the core sends itself, with `403 forbidden`:
`module <name> may not send letters of kind <kind>: it belongs to <owner>`
(`plugin <name> ...` for a protocol 1 plugin, `the core` for a core kind). A
kind nobody declares and an empty kind pass, so a module whose manifest
predates a kind it sends keeps working. An installed module owns its kinds
only while it is installed and enabled: while the owner is disabled, another
module may send that kind. The core's own letters and the mail of agents and
the operator are not checked.

The rule of the tasks module is the one the mailbox has always applied to a
task question:

```jsonc
{
  "kind": "task.question",
  "reply": {"refuse": {
    "code": "answer_on_task",
    "message": "letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} \"<answer>\""
  }},
  "prompt_hint": "answer: ttasks comment {data.task_key} \"<answer>\""
}
```

### Commands

A command is the serializable part of a registry command:

| Field | Meaning |
| --- | --- |
| `path` | Dotted command path, unique in the manifest, for example `script.ls`. Its parent group must exist in the core or in `api.groups`. |
| `summary`, `help` | One-line and long description. `summary` is required. |
| `args` | `name`, `type` (`string`, `bool`, `int`, `integer_list`, `secret_file`, `json_object`), and optional `flag`, `short`, `default`, `required`, `repeatable`, `rest`, `help`, `schema`. |
| `http` | Required: `method` and a `path` under `/api/`, with `{name}` wildcards. Optional `max_body_bytes` limits the JSON body; `0` or absent keeps the default of 1 MiB, and a negative value is rejected. |
| `result_schema` | Required. Use a component `$ref`, or `type: array` with a component `$ref` in `items`, as in `store.list`. |
| `schemas` | The component schemas the result reaches, by name. |
| `cli_hidden` | Hides the command from the CLI. |

A `GET` or `DELETE` command may not declare an argument named `token`: the
gateway never passes the `token` query parameter to a module.

### Install checks

Besides validation, every install, operator or bundled, checks:

| Check | Answer |
| --- | --- |
| An external module declares `agents.runtime`, `runtime.environment`, `agents.fields`, `mail.send_as`, `mail.read`, `ai.limits`, `ai.usage`, `iteration.focus`, `operations.write`, `stores.workflows.read`, `agent_fields`, `mail.senders`, `mail.legacy_key_prefixes`, `legacy_tables` or `agent_bins`, or a shipped-only hook (`iteration.prepare`, `mail.tidy`, `agent.remove.check`) or event (`iteration.finished`, `agent.config_changed`, `customer.renamed`) | `403 permission_denied`, naming the permission, field, hook or event |
| An install requests `audit.redelivery` or `agents.references` outside the host's verified Tasks launch path | `403 permission_denied` at the permission check |
| An install requests `iterations.images`, `images.latest` or `modules.call:<module>` without a trusted bundled identity | `403 permission_denied` |
| An install requests `telegram.callbacks` without the trusted bundled `telegram` identity | `403 permission_denied` |
| An install requests `compose.callbacks` without a trusted bundled identity named `compose` | `403 permission_denied` |
| An install requests `images.portable` or `stores.callbacks` without a trusted bundled identity named `stores` | `403 permission_denied` |
| Any module declares a sender of the core in `mail.senders` | `403 permission_denied`, naming the sender |
| An operator install uses the name of a bundled module, of a bundled record, or of a removed bundled module | `409 name_reserved` |
| A capability that the core provides itself, or that another installed plugin already declares | `409 capability_conflict` |
| A mail kind or an address scheme that another installed module already declares | `409 capability_conflict`, `module X declares mail kind "k", which plugin Y already declares` (the same for an address scheme) |
| `requires.core` above the running version, or a module of `requires.modules` that is not installed | `409 requires_unmet` |

Any other install failure, a validation error included, is
`400 install_failed`. The core checks the routes and command paths later, when
the module first serves; see [Activation](#activation).

## Starting a module

The core starts the active version's `exec` with no arguments, in its own
session and process group:

| Item | Value |
| --- | --- |
| Working directory | `<base-dir>/plugins/<name>/workdir/` |
| `TARIBOY_PLUGIN_NAME` | The installed name |
| `TARIBOY_PLUGIN_SOCKET` | `<base-dir>/plugins/<name>/plugin.sock` by default. Tasks, Assessments, Stores, Compose and Telegram use `<runtime-dir>/modules/<name>.sock` to keep the socket path short |
| `TARIBOY_PLUGIN_WORKDIR` | The working directory |
| `TARIBOY_DAEMON_SOCKET` | The Unix socket for the module API. Tasks, Assessments, Stores, Compose and Telegram use the private listener |
| `TARIBOY_STORES_PLUGINS_DIR` | Absolute installed plugins directory for prompt assembly, supplied only to the verified Stores process |
| `TARIBOY_PLUGIN_TOKEN` | The module token, new for every start |
| Other variables | The daemon's environment without `ANTHROPIC_API_KEY` and `OPENAI_API_KEY` |

The directory `<base-dir>/plugins/<name>/`, which normally holds the socket, the
version directories, `workdir/` and `logs/`, is created with mode `0700`.
A module should listen only when that directory is not open to group or
other, and should make its socket `0600`; `modkit` does both.

Readiness:

1. Within 5 seconds the module prints one JSON line to stdout, at most 64 KiB:
   `{"name": "<name>", "version": "<version>", "types": [], "protocol_version": 2, "socket": "<socket>"}`.
   The name must equal the installed name and the protocol must be `2`.
2. The core calls `GET /health`. The first `2xx` answer makes the module
   `running`. The core then [activates](#activation) it and links its agent
   programs. The core declares [Tasks](#supervised-tasks-startup),
   [Assessments](#the-assessments-module), [Stores](#the-stores-module) and
   [Compose](#the-compose-module) routes before launch. These
   routes answer 503 until ready.
3. The core calls `GET /health` every 5 seconds. Three failures in a row
   restart the module.

The rest of stdout and all of stderr go, with a timestamp on each line, to
`<base-dir>/plugins/<name>/logs/plugin.log` (`tariboy plugin logs NAME`).

A module that exits, fails the handshake or becomes unhealthy is started
again after a pause of 0.5 seconds, doubled after each failure up to 30
seconds. A life that stayed `running` for at least 30 seconds resets the
pause; a shorter one, such as a module that answers `/health` and then fails
its own start, keeps doubling it.

A module built on the module SDK (`internal/modkit`) runs its start-up work
after the handshake. When that work calls the module API and the daemon
socket cannot be reached yet, it tries again with a growing pause of 50
milliseconds up to 1 second, for at most 60 seconds, and then fails its start
with `core not reachable within 1m0s`. Any answer of the core, an error
included, ends the wait at once. A stop of the module ends the wait as well.

A module must also serve:

| Route | Purpose |
| --- | --- |
| `GET /health` | Health check |
| `POST /commands/<path>` | An operator command, see [Gateway](#gateway) |
| Each `api.raw_routes` and `api.agent_routes` route | The same method and path |
| `POST /hooks/<name>` | Each declared hook |
| `POST /services/<name>` | Each declared service route |

A protocol 2 module that also declares `mail.receive` gets its letters at
`POST /deliver`, as a protocol 1 plugin does. A module that declares
`mail.address_schemes` gets the letters to its addresses at the same route;
see [Letters to a module address](#letters-to-a-module-address).

### Activation

For a module without a pre-launch declaration, the core registers its
commands and groups and adds its routes to the gateway when it becomes
`running`. The commands then
appear in `/api/openapi.json` and `/api/help.json`. The same activation
makes the module's service declarations available to core callers. Activation
is refused when the manifest has:

- a command path or group that the core or another active module owns;
- a command route, raw route or agent route that the core or another active
  module serves, compared with wildcard names ignored;
- a route pattern that overlaps an existing one;
- a command whose parent group does not exist;
- a `GET` or `DELETE` command with a `token` argument.

A refused module is stopped with the state `error` and the detail
`activation: <reason>` in `tariboy plugin ls` and `tariboy plugin inspect`, and
it is not restarted. Install does not run these checks, so
`tariboy plugin install` can report success while the module then ends in this
state. A new version replaces the active one only when the new manifest is
accepted; when it is refused, the module stops serving.

## The Assessments module

`tariboy-module-assessments` stores assessments and computes metrics.
Before the first start, the operator prepares an empty data directory.
There is no import, conversion or automatic reset. The module opens
[`assessments.db`](/architecture/state-model#assessments) under its
own workdir lock. A daemon restart, `tariboy plugin restart assessments`
or disabling and re-enabling the module reopens the same database.

The host declares an installed, enabled provider before agent reattachment.
On each launch it checks the active installation, manifest and executable
against [the compiled declaration](/development#the-assessments-module)
and the sibling beside `tariboyd` before issuing a token. Tasks and
Assessments have separate processes, tokens, locks and request drains.
Restarting one leaves the other running.

| Operator command | HTTP route |
| --- | --- |
| `assessment.ls` | `GET /api/assessments` |
| `assessment.show` | `GET /api/assessments/{id}` |
| `metrics.task` | `GET /api/metrics/tasks/{key}` |
| `metrics.server` | `GET /api/metrics` |

A missing executable on a fresh installation, removal, disable or
`--modules=off` leaves all four routes absent (404). An enabled provider
keeps its routes while starting, down or missing its executable and returns
`503 module_unavailable`. The [agent tools](/plugins/built-in/assessments)
also return 503 for reads and authorized writes when no provider is active.

The module requests only `iterations.images`, `ai.usage` and
`modules.call:tasks` for its [reads](#module-reads). It starts independently
of Tasks. Without Tasks, agents can still assess an iteration and everyone
can read assessment history. Only a typed `503 module_unavailable` from the
Tasks service lets a [server report](/architecture/metrics#report-snapshots)
return usage with empty task aggregates. A write with a task key and a
single-task report both require Tasks. The core's Usage commands and Tasks
work independently of Assessments.

## The Tasks module

The daemon installs `tariboy-module-tasks` and its client `tariboy-tasks`
from the same directory as `tariboyd`. The module declares `ttasks` under
[agent programs](#agent-programs). It owns `<base-dir>/plugins/tasks/workdir/tasks.db`
and serves the following routes through the gateway.

- the 58 task operator commands (`tasks.*`) with their HTTP routes under
  `/api/tasks`, `/api/task-queues`, `/api/task-principals` and
  `/api/task-activity`, including the 512 KiB body limit of
  `tasks.queue.secret.set` and `tasks.queue.env.set`;
- the five [workflow image commands](/docs/workflow-images#commands)
  (`workflow.validate`, `workflow.build`, `workflow.ls`, `workflow.inspect`
  and `workflow.rm`) under `/api/workflow-images` and two raw archive routes,
  `GET /api/workflow-images/{name}/{tag}/export` and
  `POST /api/workflow-image-imports`. Neither archive route declares
  `stream` or accepts a query token;
- the task event stream `GET /api/tasks/ws`, a [stream
  route](#raw-routes-and-agent-routes);
- the agent tool route `POST /tools/tasks/{action}`, with the capability
  `tasks`;
- the agent tool route `POST /tools/goal/set`, with the capability `goal`: an
  agent's Goal selection during an iteration (see
  [Selecting a Goal during an iteration](/docs/architecture/iteration-loop#selecting-a-goal-during-an-iteration));
- the hooks `iteration.prepare` and `mail.tidy` (see
  [The iteration hooks of Tasks](#the-iteration-hooks-of-tasks)).

It also reads the events `iteration.finished`, `agent.changed` and
`agent.config_changed`: it records the end of every iteration, wakes the Goal
reconciler and applies Goal configuration transitions (see
[The end of an iteration](/docs/architecture/iteration-loop#the-end-of-an-iteration)).
It declares the hook
`agent.remove.check` for its pool memberships and
[`maintenance.nightly`](#maintenancenightly) for expired task trees, their
files and task mutation idempotency records. It handles `module.stop`
for workflow handoff, `agent.export` and `agent.import` for
[Goal archives](#private-goal-archives), and `data.snapshot` for nightly
database copies. `agent.created` and `agent.removed` trigger ownership checks.

The operator OpenAPI spec includes the command paths, arguments, results
and errors described in [Native Tasks](/docs/tasks). The
`tariboy` CLI registers the `tasks` group, its subgroups and their summaries
from the module's code, so `tariboy help` lists the `tasks` group with modules
off and while the daemon is down. Every task command is `cli_hidden` and is
left out of the CLI help and `--help-json`: `tariboy tasks …` runs the `ttasks`
client in operator mode, which builds its commands from the same code.

Tasks serves four typed routes for the core and the Assessments module.

| Service | Caller and purpose |
| --- | --- |
| `startup.status` | The host checks recovery and registration for the current process. |
| `metrics.snapshot` | Metrics reads task history and workflow metadata for one key or a server report. |
| `assessment.subject` | Assessment creation resolves a task and checks its link to the subject iteration's agent. |
| `task.titles` | Agent Usage resolves titles that are visible to the reported agent. |

The module serves these routes on its existing Unix socket and reads its task
tables in `tasks.db`.

The Tasks manifest declares these permissions, capabilities and mail rules.

- the permissions `mail.send`, `mail.send_as`, `mail.close`, `mail.read`,
  `mail.addresses`, `ai.limits`, `ai.usage`, `events.read`,
  `iteration.focus`, `agents.read`, `agents.fields`, `operations.write`,
  `stores.workflows.read`, `runtime.environment`, `agents.references` and
  [`audit.redelivery`](#goal-redelivery-audit), the declared agent
  field `current_goal_task_key`, and the event types `ai.limit.exhausted`,
  `iteration.finished`, `agent.changed`, `agent.config_changed`, `agent.created` and `agent.removed`;
- the capabilities `tasks` and `goal`;
- the senders `system:budget`, `system:goal`, `system:tasks` and
  `system:workflow`, and the key prefixes `task-goal:` and `tn-`, so a letter
  keeps the sender and the idempotency key it had before;
- the kinds `task.question`, `task.answered`, `task.assigned`, `task.triage`,
  `task.goal` and `task.budget_exhausted`, with the reply rule and the prompt
  hint of `task.question` (see [Letter kinds](#letter-kinds));
- the address scheme `queue`.

So Tasks owns its mail end to end, and the core's mail code names no task
table:

- The notification worker sends each task notification with `mail/send`, as
  the principal that caused it (`mail.send_as`). Only when the core answers
  `400 unknown_sender`, because that principal no longer exists, does it send
  again as `system:tasks`. A core it cannot reach is not an attempt; any other
  refusal backs off.
- The Goal reconciler sends `task.goal` with `mail/send` and reads open and
  sent Goal letters with `mail/letters`.
- Letters close with `mail/close`. A close that belongs to a task write is
  written in the same transaction to `task_mail_close_outbox` and run after
  the commit; the iteration-end close and the stale-notice close are direct
  calls. See [Task notifications](/docs/architecture/messaging#task-notifications).
- Each task queue is the address `queue:<prefix>`. Tasks registers every
  queue during recovery and a new queue right after its commit. The
  daemon waits up to ten seconds for the initial registration attempt. The
  letters arrive at the module's `POST /deliver`, where a queue trigger may
  create a task.

And it owns the AI spending of its tasks, so the AI proxy names no task table
either:

- Each [task budget](/docs/tasks#task-budget) is an AI limit of the core.
  Tasks registers, with `PUT ai/limits`, one limit for each task with a
  budget above 0, closed tasks included: its id is `task:<id>`, its label
  `task_id`, its values the keys of the task and of every task under it and
  their old keys from `task_key_aliases`, its message
  `budget exceeded: task KEY` and its scope `task:KEY`. The AI proxy refuses
  a request under such a limit; see
  [Task budgets](/docs/architecture/ai-proxy#task-budgets). Of several
  exhausted limits the core reports the one with the fewest values, which
  for the limits of one tree is the nearest task above the request.
- The set follows the tree within one pass of the notification worker. A
  command whose commit can change it (a task created under a parent, a move,
  a requeue, an import, a budget change) marks the set, and the pass that the
  commit wakes sends the whole set again; the core rewrites only the limits
  that changed. A pass runs, in this order: the repair of the queue
  addresses, the sync of the limits, the sends, the closes. Whatever the
  sync returns, the pass goes on. A core that cannot be reached is called
  again by the next pass; a set the core refused is sent again no sooner than
  a minute later; and the module sends its set at least once an hour even
  when nothing marked it. Tasks registers the set at start, after the
  queue addresses. The AI proxy starts serving, and the daemon reports
  ready, only after both attempts end or after the 10 seconds above, whichever
  comes first; the proxy's listener is bound before, so the requests of
  iterations running across a restart wait for it. The limits are kept in
  `tariboyd.db`. The proxy checks the last committed set, even when
  registration fails or takes longer than ten seconds. See
  [When the limits lag the tree](/docs/architecture/ai-proxy#when-the-limits-lag-the-tree).
- Tasks reads the spending of a budget with `POST ai/usage/sum` over the same
  values, before it opens a transaction, and the AI usage of
  `tasks.activity` with `GET ai/usage/by-label`. A command that needs the
  spending fails with nothing written when the core cannot be reached, or
  when its answer lacks the sum of a set it was sent.
- Its follower of the event `ai.limit.exhausted` (cursor `budget` in
  `task_event_cursor`) pauses a workflow task or blocks a flexible one when
  the proxy refused a request of the task; see
  [The event of a refusal](/docs/architecture/ai-proxy#the-event-of-a-refusal).

The end of an iteration and the changes of an agent reach Tasks as the events
`iteration.finished`, `agent.changed` and `agent.config_changed`, which the
module's reader applies under the one cursor `iteration`, and an agent's Goal
selection during an iteration is the module's route `POST /tools/goal/set`,
which sets the iteration's focus with `POST iterations/focus`; the agent loop
calls no Tasks code. Before, the loop recorded the end of an iteration and
selected a Goal by calling the task service and the Goal store itself.

The Goal state itself is Tasks-owned now. `task_agent_goals`
(`current_task_key`, `last_delivery_at`) is the authoritative row; the core's
`agents.current_goal_task_key` and `agents.last_goal_delivery_at` are its
projection, written as one pair by `PUT agents/{name}/fields/current_goal_task_key`.
After each Goal commit, Tasks enqueues a repair. The worker reads one agent
view (all views at startup) and validates the names and incarnations before
draining pending iteration events. A failed drain stops the attempt.
After the drain the worker reads the latest owned pair and sends it with
the `incarnation` and `goal_config_revision` captured before the drain.
A conflict leaves the projection untouched. Each retry starts with a fresh
read and recomputes the pair. The worker drops a deleted agent on
`404 not_found`, retries an unreachable core after 1 second and other
failures after 1 minute. The core also checks the intended agent during
[Goal delivery](/docs/architecture/messaging#goal-delivery) and iteration
closes. [Private Goal recovery](#private-goal-recovery) guards local writes
against work prepared for another incarnation.

A `goal_enabled` transition bumps the revision, clears the projected key and
writes `agent.config_changed` in the same core transaction. An existing
Tasks row always takes precedence, even with an empty key. Only a verified
owner missing its local row can use the projection. See
[State model](/docs/architecture/state-model#native-task-state).

The daemon resolves the [customer login](/docs/architecture/state-model#customer-identity-and-read-state)
once per start and supplies it to Tasks. Changing the setting affects new
work after the next daemon start. Event retention cannot reassign existing
tasks or rewrite their history.

Tasks validates and publishes workflow images, manages tags and queue
bindings and handles archives. It declares [`stores.workflows.read`](#store-workflow-sources)
for Store selectors and [`operations.write`](#workflow-build-operations)
for builds. Stores owns the catalog. The core owns the operation runner.
Tasks also declares [`runtime.environment`](#workflow-environments) for
workflow scripts and required secret checks.

### Tasks startup

Provide an empty data directory before the first start. The daemon
resolves the customer login once, defaulting to `customer`, and supplies
absolute data and workflow image paths to the child. Tasks creates its
private schema under the SDK lock. On restart it reopens the database
of this installation. It never resets an unreadable or mismatched file.

The core serves its module API on a private Unix socket for Tasks,
Assessments, Stores, Compose and Telegram even with a custom Unix or TCP-only operator listener. Tasks uses one
authenticated client for registry reads, workflow tag resolution, orphan
wait cleanup, mail, budgets and other callbacks. It opens the workflow
image store once for commands, archives, iteration preparation and scripts.

Tasks uses the data root (`<base-dir>`) for task and queue source state,
run logs, recorder files, nightly cleanup, import staging and temporary
exports. The workflow image root (`<base-dir>/workflows`) holds the image
files and tags. Tasks uses the supplied paths throughout its lifetime.
Changing the working directory or environment after startup does not
redirect these files. The module lock lives in `plugins/tasks/workdir/`.
The daemon still owns agent images.

Tasks loads the registry with `GET agents` and `GET groups` under `agents.read`
before a write transaction. The core serves these as two separate read-pool
queries, so they can observe different instants. An explicit empty list is
valid. Missing or null lists, unnamed entries and duplicate names fail the
read. Only the core can guarantee that a well-formed list omits no rows.
Tasks has no fallback to direct store reads. A local Goal row takes precedence
over the projection even when its task key is empty. Dry-run previews stay
offline.

On shutdown the daemon ends operation leases and event long polls.
It drains the manager's accepted agent requests before stopping the
module. The private API remains available through that drain. The core
refuses new environment preparation and redelivery audit calls once it
cancels or stops operation leases. A failure of the private listener ends
the daemon with an error.

### Supervised Tasks startup

The host accounts for the installed owner before cleanup and declares the
enabled provider before agent reattachment. Before each launch it verifies
the installation, active version, manifest and executable against the
sibling programs beside `tariboyd`. The required manifest comes from
[the host's generated declaration](/docs/development#the-tasks-module).
An installed, enabled provider stays required even if its sibling is
missing. Only a verified launch gets a fresh token for the private module
API. The host applies workflow deadline rules at declaration and launch.
Every replacement child receives the same login and absolute roots.
The child uses [its own database](/docs/architecture/state-model#modules)
under the SDK lock.

| Tasks state | Operator route | Authorized agent tool | Required iteration preparation |
| --- | --- | --- | --- |
| Absent, removed, disabled or modules off | 404 | 503 | Skipped, with no registration wait |
| Enabled but still starting, down or missing its executable | 503 | 503 | Fails and retries under the usual rules |
| Ready | Served | Served | Runs |

The daemon distinguishes three signals from the current child and ignores
late replies from an earlier process. Once the primary API serves, the
daemon waits up to ten seconds for the first registration attempt before
serving the proxy and reporting ready. From an operator shell, check
`tariboy tasks list --limit 1` for readiness of Tasks itself.

1. **Health.** The SDK serves `/health`, `module.stop` and the private
   `startup.status` service. The first valid poll after activation lets the
   child recover. It verifies the installation, ensures the default queue,
   reconciles [pool references](#private-tasks-pool-recovery) and
   [Goal ownership](#private-goal-recovery), drains iteration and budget
   events and accounts for running workflows before claiming new work.
   Mail closes from recovery stay in the local outbox.
2. **First attempt.** Tasks offers the full queue address set and then
   the complete budget limit set, even if the first call fails. The
   `attempted` flag ends the daemon's registration wait described above.
   Proxy service and `Ready` can proceed while the child retries.
3. **Admission.** The `ready` flag requires confirmation of both current
   sets. Tasks publishes its handler, including archive and snapshot hooks,
   and starts workers once. The publisher finishes its first pass over
   closes before Goal delivery. The host starts queue delivery only after
   observing readiness for that child.

Each replacement needs a complete local read, including for an empty set.
The core rechecks the token under the writer. Tasks requires HTTP 200,
`ok: true`, the exact count and, for limits, a nonnegative `changed` count.
Zero changes can confirm a retry after a lost reply. Each PUT allows at
most 10,000 entries. The body limit is 4 MiB for addresses and 16 MiB for
limits. Each limit allows up to 100,000 values of 1–128 bytes. An oversized
set keeps Tasks unavailable. Splitting a replacement would delete entries
from previous batches. Tasks retries unconfirmed or changed sets on later
passes, waiting at least one minute after a budget refusal. A skipped
retry leaves readiness unchanged.

The host checks the same child lifetime before each queue delivery and
again before admitting the cursor write. Withdrawal blocks new deliveries
and cursor writes, cancels pending calls to `/deliver` and waits for the
delivery loop, including any cursor write already admitted. The loop
holds no host lock across the socket call or database write.

On withdrawal the host also stops accepting new tools.
It drains accepted calls through the response body, including a late
upload, within the agent request deadline of 30 seconds. The private
API remains available for callbacks. The host then sends `module.stop`
before revoking the token. The child records the reason before cancelling
workers. Handoff leaves workflow recorders running. Stop and disable
interrupt them. The child joins admitted handlers, builds, drains, workers
and snapshots before closing the database and releasing the SDK lock.
The host waits for that process to finish before reusing its socket.

### Workflow script handoff

The Tasks supervisor uses the daemon's stop reason before
cancelling its worker context. Each check, watch or queue source gets a
private `tariboy-module-tasks --workflow-recorder` process. This mode starts no services,
opens no database and needs no module token. The recorder and script each
have their own process group.

Before claiming a new run, the supervisor requests a
[prepared environment](#workflow-environments). Preparation uses a worker
slot and keeps the task or source busy while the supervisor continues to
observe existing runs. The worker checks cancellation again at claim time.
For a source it also verifies the bound digest, script and due time in the
insert transaction. An adopted run keeps its original launch and never
requests another environment to start the script.

The worker claims a row, locks a new `run.state` beside its log and passes
the open file as descriptor 3. It writes the task snapshot for a check or
watch and transfers the prepared launch through a private pipe. Only a
complete transfer can start a script. The recorder retains the lock, runs
the usual executor and syncs the classified result before releasing the
lock. The worker reaps its child separately.

On handoff the worker joins launch preparation and database writes, then
leaves active recorders alone. A crash can also leave a recorder running.
A regular stop requests interruption and waits for recorders within a shared
three-second window. A result still awaiting a database write can be
recovered on the next start. See the [run records](/docs/architecture/state-model#workflow-run-recovery)
and [upgrade limits](/docs/task-workflows#restarts-and-upgrades).

### The iteration hooks of Tasks

The module declares `iteration.prepare` and `mail.tidy`, and is their only
provider. Its `Preparer` (`internal/modules/tasks/prepare.go`) answers both:

- `iteration.prepare` applies the pending iteration events (not in a dry
  run), checks the local Goal against the `agent_config` snapshot the core
  sends with the request — the module never reads the `agents` table itself,
  and a snapshot naming another agent (or naming none) is refused as no row (in a dry
  run, the reconcile without a commit, still from that snapshot and with no
  core call of its own), closes the stale notices among the
  letters it was sent, chooses the iteration task, resolves the lease labels
  by the walk to the task's root, and builds the two slots. The texts of the
  Goal section (the flexible Goal with its guidance, the workflow block, the
  Goal of a letter task) and of the modes `workflow` and `flexible` are built
  in the module (`goal_prompt.go`, `goal_prompt_workflow.go`); the core keeps
  only the text of the request mode and the Goal section of an iteration
  without a provider. The module commits the Goal reconcile before it calls
  the core to close letters.
- `mail.tidy` applies the pending iteration events, closes the agent's stale
  task notices and answers how many it closed.

Each application of the pending events (the drain) waits at most 5 seconds; a
drain that fails or runs out of time is logged as `drain iteration events` and
the answer goes on. What a drain past its deadline started to apply goes on in
the background under the reader's lock, and the next drains wait for it
within their own 5 seconds. See
[The end of an iteration](/docs/architecture/iteration-loop#the-end-of-an-iteration).

A preparation that fails is answered `500 internal` with the error's own text,
for example `read current agent goal: sql: no rows in result set`, so the
core's error names the hook, the module and the cause. What the loop does with
the answer and with a failure is described in
[The iteration focus](/docs/architecture/iteration-loop#the-iteration-focus).

## Gateway

The gateway forwards operator commands, raw routes and agent routes to the
running module. Every request to a module has the URL host `module`.

### Identity headers

The core sets these headers on every forwarded request:

| Header | Operator command or raw route | Agent route |
| --- | --- | --- |
| `X-Tariboy-Caller` | `operator` | `agent` |
| `X-Tariboy-Principal` | `user:<customer login>` | `agent:<name>` |
| `X-Tariboy-Agent` | — | The calling agent |
| `X-Tariboy-Iteration` | — | The agent's current iteration, when there is one |

Before it sets them, the core removes every `X-Tariboy-*` header the client
sent, and the `Authorization` and `Cookie` headers. A module therefore sees
only the core's values and never the operator's daemon credentials. A module
takes the caller's identity from these headers, never from the request body.

### Commands

For an operator command, the core:

1. reads the parameters from the path, the query and the JSON body, without
   the `token` query parameter;
2. validates and converts them as for a core command: a missing argument is
   `400 missing_param`, a wrong type `400 invalid_param`, a bad body
   `400 bad_json`, a body over the limit (`http.max_body_bytes`, or 1 MiB)
   `413 too_large`, and the module is not called;
3. sends `POST /commands/<path>` with the body `{"params": {...}}`,
   `Content-Type: application/json` and the identity headers, and no other
   client header;
4. returns the module's status, `Content-Type` and body unchanged.

The module answers in the envelope of the operator API, `{"ok": true,
"result": ...}` or `{"ok": false, "error": {"code": ..., "message": ...}}`, with
a result that matches its `result_schema`.

### Raw routes and agent routes

A raw route is reverse-proxied with the same method, path and query (without
`token`) and the client's headers, less hop-by-hop headers, `X-Forwarded-*`,
`Authorization`, `Cookie` and `X-Tariboy-*`. The response streams to the
client as the module writes it.

A raw route declared with `stream: true` is a stream route. For it the core
does what it does for its own stream routes:

- on the bearer-authenticated TCP listener it accepts the daemon token as the
  `token` query parameter, because the browser `WebSocket` and `EventSource`
  APIs cannot set an `Authorization` header. The module never sees the
  parameter. The token is accepted only for a `GET` request that the
  stream route itself answers: a `HEAD` request, or a path that the router
  redirects such as `/api/demo//ws`, gets no query token. A stream route path
  cannot end in `/`, since the router would redirect the path without it and
  repeat the query;
- in the gateway's dispatch, before the module is called, it refuses an
  unauthenticated request whose browser `Origin` the loopback listener does
  not allow with `403 forbidden_origin`, the rule of the core's WebSocket
  routes. The module cannot tell whether the request was authenticated, so
  the core checks;
- it passes a `101 Switching Protocols` answer and the two-way stream after
  it. Either side closing the connection closes the other.

A raw route without `stream` gets neither the query token nor the `Origin`
check. A stream that is open when its module is deactivated or stops ends
when the module's connection closes; a new request gets the answers in
[Timeouts and errors](#timeouts-and-errors).

An agent route arrives on the agent's [tools
socket](/docs/architecture#system-context-and-trust-boundaries). Routes the
core serves itself win. Otherwise, when the path is an agent route of an
active module, the core checks the route's capability against the agent's
plugin list and proxies the request with the agent identity headers.
The host allows every agent to call `GET /tools/assessment/ls` and
`GET /tools/assessment/show/{id}` on the verified Assessments module. A
manifest cannot grant this exception. `POST /tools/assessment/add` requires
`assessments`.

### Timeouts and errors

| Route | Limit |
| --- | --- |
| Operator command | The whole answer within 30 seconds |
| Raw route | Response headers within 30 seconds, then the body streams without a limit |
| Agent route | Response headers within 30 seconds, then the body streams without a limit. For Tasks and Assessments the gateway bounds the whole tool call at 30 seconds |

The plugin host assigns seven exceptions when declaring Tasks and
on each verified launch. Each registration gets its own
in-memory rules, keyed by the exact registered HTTP method and path template.
Validation, listing, inspection, removal and both archive transfers keep the
operator request's deadline and cancellation without the gateway's 30-second
limit. For builds, Tasks must hold `operations.write` and declare `wait` as a
boolean without a schema. The exception applies only when the bound value
is true. Both `true` and `"true"` qualify. A missing or false value keeps
the ordinary limit.

The verified [Stores provider](#the-stores-module) also has exceptions for
its commands, archive transfers and synchronous agent build. Verified Compose
uses the caller's deadline for team commands and archives. A copied manifest, module name,
header or URL cannot grant an exception. Clients can impose their own
timeouts. Disconnecting from a waiting build ends the wait while the
[operation](#workflow-build-operations) continues.

| Condition | Answer |
| --- | --- |
| A declared module is starting, restarting, unhealthy or down after a crash | `503 module_unavailable`, `module <name> is unavailable` |
| The module's socket cannot be reached, or the limit above passes | `503 module_unavailable` |
| The module is inactive because it was disabled, removed, stopped or refused, has yet to be declared, or is an installed module held off by `--modules=off` | Operator command and raw route: `404 not_found`, `unknown route <METHOD> <path>`. Agent route: see below |
| The agent lacks a required capability | `404 plugin_disabled`, `command not available: plugin '<capability>' not enabled for this agent` |

For agent routes, the core keeps a table of the capabilities of core modules
and their path prefixes, `assessments` → `/tools/assessment/`,
`scripts` → `/tools/script/`, `tasks` → `/tools/tasks/` and
`goal` → `/tools/goal/`. Stores provides `image-creator` → `/tools/image/`.
Tasks provides `goal`. The host reserves `image-creator` and its build route
for Stores. When no active route matches a request under one of these
prefixes, the gateway checks the
required capability first. The two assessment reads need no grant. A missing
required grant gives `404 plugin_disabled`. An authorized request gets
`404 not_found` if a provider is active or `503 module_unavailable` if none
is active. An inactive external module's agent route is an unknown route.

### Service routes

Any protocol 2 module can declare `api.service_routes`. Each declaration
needs a summary and references to its request and result schemas. Names use
at least two dot-separated lowercase words, as in `mail.kinds`. A module can declare each
name once, and other modules can use the same name. The Go SDK's
`modkit.ServiceOf` derives schemas from named Go types, and the SDK builds
the manifest from the handlers it serves. The socket uses the standard
`ok` envelope with a typed `result` or an `error`.

The gateway looks up the service on the active module and releases its lock
before sending a JSON `POST /services/<name>` on the module socket. The
request carries `X-Tariboy-Caller: core` for a core call or
`X-Tariboy-Caller: module:<name>` for a [module call](#module-reads).
The gateway omits principal, agent, iteration, authorization and cookie
headers. A service that needs a domain actor gets it as a field in the
typed request. Only the core can call a service unless the provider sets
`module_callable: true` on that declaration. Neither the operator nor
the agent router exposes these routes.

The default 30-second deadline covers the entire response, including the body.
The gateway makes one attempt and caps the request at 16 MiB, a successful
response at 64 MiB and an error response at 64 KiB. A missing or inactive
module or service, an unreachable socket, or a timeout yields
`503 module_unavailable`. Typed error envelopes preserve the status, code,
message and details. Malformed or oversized responses are protocol errors
and reach public callers as `500 internal` if the caller propagates them.

Callers release any SQL transaction or writer connection before the socket
call. The service exchanges typed data and keeps SQL and table identifiers
on the owning side of the boundary.

## The Compose module

`tariboy-module-compose` serves the `team` and `onboarding` commands,
`GET /api/groups/{name}/export` and `POST /api/team-imports`. The host
checks the executable beside `tariboyd` against its
[compiled declaration](/development#the-compose-module). The process
uses `agents.read` and [private callbacks](#compose-callbacks).
The [local Compose verbs](/binaries/compose) run in the CLI.

A team archive contains YAML. Upload a file of known length up to 256 MiB
or send YAML to `POST /api/team-imports/preview-yaml`. Preview returns
a plan and import ID. Inspect the plan again with
`tariboy team import archive plan ID` (`GET /api/team-imports/{id}/plan`).
The module rechecks image availability on apply and records
[progress](/architecture/state-model#team-imports) in its workdir.
No Store is needed when all required images are already present.

The module also runs [first-run setup](/architecture#first-run-setup).
The core keeps the default Store removal decision even when Compose
is disabled. Without the module, the team and onboarding routes return
404. An enabled process that is down returns 503. Core group operations
remain available in both cases.

## The Stores module

`tariboy-module-stores` runs the host's only Store catalog and automatic
build scheduler. The gateway routes the seven Store commands, runnable
image transfers and agent build tool to this process. The core keeps
[image publication](/architecture#store-image-builds), operations and
[first-run setup](/architecture#first-run-setup). Tasks uses the core's
[workflow source API](#store-workflow-sources).

Prepare an empty installation for the first start. There is no conversion.
The host checks the installed executable and manifest against the sibling
beside `tariboyd` and the [compiled declaration](/development#the-stores-module)
before each launch. The operator routes return 404 on a fresh core-only
installation, with `--modules=off` or after disable or removal. An enabled installation
keeps its routes even if the executable goes missing. The gateway responds
with `503 module_unavailable` until the provider recovers.

The module in `internal/modules/stores` runs one catalog under the SDK's
`module.lock` in `<base-dir>/plugins/stores/workdir/`. On first start in
an empty workdir it creates `image_stores` in `stores.db`. Restarts reopen the same
database with registrations, Git refs, automatic build policies, last
cycle times and per-image results intact. The module manages Git clones in
`stores/<name>/` and temporary build files in `image-build/` under the
workdir. Operator-supplied local directories stay in place. The module
takes an absolute plugins directory for prompt assembly.

The [`data.snapshot` hook](#datasnapshot) writes only `stores.db` into an
empty directory. It leaves existing files untouched and excludes Git
clones, local sources and temporary files.

The manifest requests only `images.latest` for [tag reads](#latest-image-tags),
`stores.callbacks` for [builds and removal](#stores-build-and-removal-callbacks)
and `images.portable` for [runnable image transfers](#runnable-image-transfers).

`GET /health` can succeed before the database opens. Until the catalog
is ready and once shutdown begins, new commands, archive and agent
requests, service calls, source requests and snapshots return
`503 module_unavailable`.

### Store commands

The module declares the same `store` group and result schemas as the
[installed commands](/images#stores-on-a-server). For a verified Stores
process the host assigns the caller's deadline to all seven commands
and all three [archive routes](#image-archives-and-agent-builds). The
rules match the exact method and path template and stay out of the manifest.

| Operator command | HTTP route | Result |
| --- | --- | --- |
| `store.add` | `POST /api/stores` | `StoreView` |
| `store.list` | `GET /api/stores` | `[]StoreView` |
| `store.show` | `GET /api/stores/{name}` | `StoreDetail` |
| `store.refresh` | `POST /api/stores/{name}/refresh` | `StoreDetail` |
| `store.auto` | `POST /api/stores/{name}/auto` | `StoreDetail` |
| `store.ref` | `POST /api/stores/{name}/ref` | `StoreDetail` |
| `store.remove` | `DELETE /api/stores/{name}` | `StoreRemoveResult` |

`StoreView` contains `name`, `source`, `path`, `ref` and `commit`.
`StoreDetail` adds `images`, `workflows` and an `auto` object with
`interval_minutes`, `images` and `results`. Empty collections encode as
`[]`. Each image reports its source `version` alongside the published
`built_version`, `latest_status` and `update_needed`. Source diagnostics
appear in `error` and tag read failures in `latest_error`.

Repeated `--image` flags on `store.auto` supply a list. The required
`ref` argument of `store.ref` accepts `""` to follow the default branch.

After deleting a registration, Stores releases the catalog lock and calls
`StoreRemoved` once with the deleted row's name and source. A confirmed
removal returns `{"removed":true}`. A callback failure reaches the operator
even though the deletion has committed. Stores never repeats the deletion
or callback after a lost reply.

### Image archives and agent builds

The module owns the portable archive wrapper and stages previews in
`image-imports/` under its workdir. Three [raw routes](#raw-routes-and-agent-routes)
use ordinary HTTP bodies.

- `GET /api/images/{ref}/export` returns the `application/gzip` attachment
  `tariboy-image.tar.gz`.
- `POST /api/image-imports` requires a known `Content-Length` up to 64 MiB
  and returns `import_id`, `ref` and `digest` after validation.
- `POST /api/image-imports/{id}/apply` keeps the exported ref for an empty
  body or accepts a new target such as `{"ref":"copy:stable"}`. A successful
  apply consumes the preview, including when it reuses an existing image.

The core owns published artifacts and image name locks. It checks the
runnable image and installed plugins at preview and again under the
target name lock at apply. Stores never retries an unconfirmed install.

`POST /tools/image/build` requires the `image-creator` capability. Stores
takes the agent name from the [gateway](#identity-headers), checks that
the request supplies `name` and `path`, and passes them and the optional
`tag` to `BuildAgentImage`. The core rechecks the agent's capability,
resolves relative paths from the agent's workdir and publishes the image.
The tool returns the build result synchronously. The build leaves no
entry in the operator's operation history.

Only builds the host admits for a supervised Stores process get separate
deadlines. The gateway allows 30 seconds to receive and forward the
complete JSON request (up to 1 MiB). The build can then run as long as
the caller waits. From the first response byte the gateway has another
30 seconds to deliver the reply, including errors.

The gateway keeps the same process reserved through the last byte.
On shutdown or withdrawal the host refuses new calls and keeps callbacks
available to accepted builds for up to 30 seconds. Earlier cancellation
or transfer deadlines still apply. The gateway cancels stalled calls
before releasing the reservation. A replacement inherits no calls.

### Setup services

Only the core can call these two [services](#service-routes) on the module
socket.

- `POST /services/catalog.read` returns `registrations`, an array of
  `{name, source}` pairs. For `onboarding.status`, `{"setup":false}` skips
  Git, filesystem scans and the catalog lock, even during a build.
  `{"setup":true}` waits for the lock and runs `List` with Git lookups.
  Results stay in name order so setup can select the first match by
  name or source.
- `POST /services/catalog.add` requires `name`, `source` and `ref` strings.
  Use `"ref":""` for the default branch or a local directory. It returns
  `{name, source, path, ref, commit}`. A lost reply leaves the result
  unknown. Read the catalog before trying again.

The background worker uses its own deadline for the setup read and add,
so Git can take longer than 30 seconds. Both calls keep the usual body
limits and make one attempt. Status and the immediate `onboarding.retry`
reply use the lightweight read with the ordinary 30-second limit.
Closing the request cancels that read and leaves accepted setup running.

Only automatic setup can poll the lightweight read for a bounded time
when the host expects a verified provider to start. Status reports
`pending` during that wait. An absent or disabled provider skips the wait.
If Stores is unavailable outside that wait, status reports `failed` with
the catalog error and still returns starter image, harness and agent data.

The core owns the starter image build and the `onboarding.default_store`
marker. Once the core records an explicit
[removal](#stores-build-and-removal-callbacks), even under an alias,
a late success or failure cannot overwrite `removed`. Restarting the
daemon leaves the Store unregistered.

### Automatic builds and shutdown

Every minute the scheduler records each due Store's attempt time before
refreshing it. It compares selected source versions with the core's
[latest tags](#latest-image-tags) and requests a build only when both
versions exist and differ. It releases the catalog lock before calling
[`BuildAutoImage`](#stores-build-and-removal-callbacks) so the core can
open a [source stream](#private-store-source-stream). The core owns the
operation and publication. Stores records each result independently.
After a lost reply the scheduler waits for the next due cycle to check
versions again.

On shutdown Stores cancels lock waits, open sources and the scheduler.
It waits for the scheduler and admitted handlers to finish before closing
`stores.db` and releasing the SDK lock.

## Private Store source stream

The core client in `internal/core/storesource` can hold a source on the Stores
module's Unix socket. The module registers three private POSTs through
`modkit.Module.Routes`. They have no manifest
entries, gateway services, operator routes or module API permissions.
Each request uses a fresh HTTP/1 connection, exactly one
`X-Tariboy-Caller: core` header and one `application/json` object.
Supply every field exactly once, with no nulls or extra fields.

### Open, prepare and check

1. Send `POST /sources/open` with `{"kind":"image","selector":"team/basic"}`.
   The selector is `STORE/NAME`. Use `image` for the working copy, `auto`
   for a temporary export of Git `HEAD`, or `workflow` for a workflow
   directory. HTTP 200 starts an `application/x-ndjson` stream without a
   fixed length. Keep it open. Every message carries an `event` and the
   same random `id` matching `^[A-Z2-7]{26}$`. A workflow sends `ready`
   with its absolute `path` immediately. Skip to step 4.
2. For either image kind, read `preflight` and check the target name and
   tags before allowing skill installation. The message gives the source
   `name`, the absolute directory `path` to inspect and the working copy's
   absolute `source_path` for provenance. For `auto`, `commit` identifies the
   exported Git commit with 40 or 64 lowercase hexadecimal digits.
   The [skills lock digest](/images#automatic-refresh-and-build) in
   `lock_digest` is `sha256:` followed by 64 lowercase hexadecimal digits.
   Both fields are empty strings for `image`. If validation fails, close
   the stream here.
3. Call `Prepare` once. It sends `POST /sources/confirm` with `{"id":"…"}`.
   Success only acknowledges the signal. The open handler installs skills
   and assembles any `extends` layers. It streams `log` messages with
   standard base64 `data`. Forward the decoded bytes to the operation log
   in order as they arrive, including partial lines. Only `ready` gives
   the absolute `path` to capture. It can differ from the preflight path.
   A preparation failure ends the stream with an `error` event carrying
   an integer `status` from 400 to 599 and nonblank UTF-8 strings
   `code` and `message`.
4. After reading the files and before publication, send
   `POST /sources/check` with the same `{"id":"…"}`. Checks can repeat while
   the source is ready. Both control calls require a complete HTTP 200
   JSON reply `{"ok":true,"result":{"id":"…"}}` echoing the exact ID.
   A stale or foreign ID, early check, repeated confirmation or workflow
   confirmation gives `404 not_found`.

### Lifetime and failures

Defer `Close` immediately after opening the source and watch `Done()`.
Keep the stream open through publication, even after a successful check.
An assembled layer can still refer to files in the export. Closing the
stream cancels preparation. The open handler invalidates the ID, removes
any temporary assembly and then the export, and releases the catalog lock
last. It leaves the working copy in place. Repeated close is safe.

The host pins the stream to one active, supervised Stores process. Without
one, opening fails with `503 module_unavailable`. An ordinary plugin at the
same socket path cannot serve as a replacement. The client checks the
process before each control call and again after reading its reply.
Caller cancellation, shutdown or loss of that process ends the source,
even if a new process reuses the path. Use the build operation's context
so an operator who stops waiting leaves an accepted build running.

Stores flushes one UTF-8 JSON object per line. Each line including its
newline allows 128 KiB, or 64 KiB for an error. Each log chunk holds
one byte to 32 KiB of decoded output. The stream has no combined log limit.
Invalid fields, a changed ID, a missing newline or an unexpected event
invalidate the source. After `ready`, EOF or even one more byte ends it.
A lost source or failed control call prevents publication.

Requests allow 16 MiB. Control replies and HTTP error envelopes allow
64 KiB. A wrong or missing caller gives `403 forbidden`, malformed input
gives `400 bad_request` and an oversized body gives `413 too_large`.
Before streaming, catalog errors use the usual JSON error envelope.
Only a complete `409 store_busy` at open allows a retry. The client retries
image opens and passes a busy workflow open back to the caller after the
10-second catalog lock wait. Tasks owns the workflow retry policy.
The client follows no redirects and never replays a control call.

The host allows four seconds to connect. Each control call, request write,
request body read and response write including flush has a 30-second limit.
The opening request has no overall service timeout. Git, installation
and the time the source stays open follow the caller's context.

## Module API

The core serves the module API under `/api/module/v1/`. The
[runnable image transfers](#runnable-image-transfers) and
[Stores callbacks](#stores-build-and-removal-callbacks) require the private
Unix socket. Other routes also accept calls on the daemon's operator
listeners. A request carries the module token as `Authorization: Bearer
<token>` or `X-Plugin-Token: <token>`. Answers use the operator API envelope
except for a successful binary image export.

| Condition | Answer |
| --- | --- |
| No token, or a token that is not live | `401 unauthorized` |
| The token belongs to a protocol 1 plugin, or the manifest lacks the route's permission | `403 forbidden` |
| Unknown route or method | `404 not_found` |
| JSON body larger than 1 MiB (16 MiB for `PUT ai/limits`, `POST ai/usage/sum`, `POST ai/usage/by-iteration` and service calls, 4 MiB for `PUT mail/addresses`, 2 MiB for `PATCH agent-references`) | `413 too_large` |
| Malformed JSON request body | `400 bad_json` |

A token is valid only for one life of the module process. It is revoked when
the process ends.

### Routes

| Method and path | Permission | Request | Result |
| --- | --- | --- | --- |
| `POST mail/send` | `mail.send` | `{from, to, subject, text, kind, data, notice, instant, idempotency_key, if_goal}` | `{letters}` |
| `POST mail/close` | `mail.close` | `{ids, kinds, to, data, author, created_before, note, if_recipient}` | `{closed}` |
| `GET mail/letters` | `mail.read` | Query `to`, `kinds`, `state`, `idempotency_key`, `order`, `limit` | `{letters}` |
| `PUT mail/addresses` | `mail.addresses` | `{addresses}` | `{addresses}`, the number the module holds |
| `POST mail/addresses` | `mail.addresses` | `{address}` | `{addresses}` |
| `DELETE mail/addresses/{address}` | `mail.addresses` | — | `{addresses}` |
| `GET mail/position` | `mail.addresses` | — | `{seq}` |
| `GET agents` | `agents.read` | — | `[{name, incarnation, event_after, enabled, group, image, goal_enabled, goal_wait_customer_timeout_s, goal_delivery_cooldown_s, current_goal_task_key, last_goal_delivery_at, goal_config_revision, policy_halted, halted}]` |
| `GET agents/{name}` | `agents.read` | — | The same fields for one agent |
| `GET agent-references` | `agents.references` | Query `offset`, `limit`, `version` | `{version, references, total}` |
| `PATCH agent-references` | `agents.references` | `{version, hold, release}` | `{version}` |
| `GET groups` | `agents.read` | — | `[{name}]`, the stored group names |
| `GET agents/{name}/iterations` | `agents.read` | — | `[{id, status, ended_at}]`: the newest 64 iterations of any status, insertion order (`rowid DESC`, read pool) |
| `GET agents/{name}/iterations/terminal` | `agents.read` | — | `[{id, status, ended_at}]`: the newest 64 ended iterations (`ended_at <> ''`, `ended_at DESC, id DESC`, read pool) |
| `PUT agents/{name}/fields/{field}` | `agents.fields` | `{value, last_delivery_at, goal_config_revision, incarnation}` (see v1 compatibility below) | The agent view after the projection |
| `POST agents/{name}/audit/redelivery` | `audit.redelivery` | `{iteration_id, subject, failures, pause_s, last_status}` | `{attempted: true}`, a [Goal redelivery audit](#goal-redelivery-audit) attempt |
| `POST agents/{name}/runtime` | `agents.runtime` | `{argv, tools_socket}` | `{cwd, env, argv, agent_dir}` |
| `POST runtime/environment` | `runtime.environment` | `{scope:"global"}` or `{scope:"agent", agent}` | `{data}`, a [prepared environment](#workflow-environments) |
| `GET events` | `events.read` | Query `after`, `types`, `limit`, `wait_s` | `{events}` |
| `PUT ai/limits` | `ai.limits` | `{limits}`, at most 10 000 | `{limits, changed}` |
| `POST ai/usage/sum` | `ai.usage` | `{label, sets}`, at most 1000 sets of `{id, values}` | `{sums}` of `{id, cost_usd}`, in the order of the sets |
| `GET ai/usage/by-label` | `ai.usage` | Query `label` (only `task_id`), `agent`, `since`, `until` | `{rows}` of `{value, agent, iterations, requests, tokens, cost_usd, first_ts, last_ts}` |
| `POST modules/{module}/services/{service}` | `modules.call:<module>` | Service request object | Service result object |
| `POST iterations/images` | `iterations.images` | `{ids}` | `{rows}` of `{id, agent, image_ref, image_version, image_digest}` |
| `POST images/latest` | `images.latest` | `{names}`, 1 to 512 distinct image names | `{rows}` of `{name, status, version, error}` in request order |
| `POST images/export` | `images.portable` | JSON `{ref}` | [Binary frame](#runnable-image-transfers) |
| `POST images/validate` | `images.portable` | Binary frame | `{valid: true}` |
| `POST images/apply` | `images.portable` | Binary frame with `target` | `{ref, digest, reused}` |
| `POST images/agent-build` | `stores.callbacks` | `{agent, name, tag, path}` | `{name, tag, tags, digest, layers}` |
| `POST images/auto-build` | `stores.callbacks` | `{selector}` | `{completed: true}` |
| `POST stores/removed` | `stores.callbacks` | `{name, source}` | `{completed: true}` |
| `POST telegram/command` | `telegram.callbacks` | `{command, params}` | The command result |
| `POST compose/team/snapshot` | `compose.callbacks` | `{name}` | `{lead, members}` |
| `POST compose/team/images` | `compose.callbacks` | `{refs}` | `{available}` |
| `POST compose/team/create-group` | `compose.callbacks` | `{name, lead}` | `{name}` |
| `POST compose/team/run-agent` | `compose.callbacks` | `{name, image, group, cwd, harness, model, effort, interactive, plugins, timeout_s}` | `{name, status, error?}` |
| `POST compose/setup/claim` | `compose.callbacks` | `{}` | `{source, automatic, claimed, catalog_startup_wait_ns}` |
| `POST compose/setup/facts` | `compose.callbacks` | `{}` | `{marker, tags}` |
| `POST compose/setup/tools` | `compose.callbacks` | `{}` | `{tools, harnesses}` |
| `POST compose/setup/catalog` | `compose.callbacks` | `{setup}` | `{registrations}` |
| `POST compose/setup/register` | `compose.callbacks` | `{}` | `{name, removed}` |
| `POST compose/setup/build` | `compose.callbacks` | `{store}` | `{completed: true}` |
| `POST ai/usage/by-iteration` | `ai.usage` | `{since, until}` or `{task_keys}`, optional `include_fallback_versions` | `{rows}` and, when requested, `fallback_versions` |
| `POST iterations/focus` | `iteration.focus` | `{agent, iteration, key, labels: {task_id, epic_id}, clear: {key, labels}}` | `{leases, set: {key, labels}}` |
| `POST stores/workflow-source` | `stores.workflows.read` | `{selector}` | `{id, path}`, then the response stays open |
| `POST stores/workflow-source/{id}/check` | `stores.workflows.read` | `{}` | `{id}` |
| `POST operations` | `operations.write` | `kind`, optional `initiator` and one of `path` or `source` | `{operation}` with status `running`, then the response stays open |
| `POST operations/{id}/log` | `operations.write` | `{line}` | `{id}` |
| `POST operations/{id}/finish` | `operations.write` | One of `{workflow_result}` or `{failure}` | `{operation}` with the stored outcome |
| `GET handover/{table}` | — | Query `after`, `limit`, `include_sequence` | `{rows, done, next, more}` and optional `sequence` |
| `POST handover/{table}/done` | — | — | `{rows: [], done: true, next: 0, more: false}` |

Paths are relative to `/api/module/v1/`.

**`POST mail/send`.** `from` defaults to `plugin:<name>`. Any other value
must be in `mail.senders`, or, for a module that holds `mail.send_as`, an
`agent:<name>` or `user:<login>` with a non-empty name; else the answer is
`403 forbidden`, `module <name> may not send as <from>`. Whether that
principal exists is the mail service's check (`400 unknown_sender`). The tasks
module sends a notification as the principal that caused it this way. A
`kind` that another module or the core owns is `403 forbidden`,
`module <name> may not send letters of kind <kind>: it belongs to <owner>`;
its own kind, a kind nobody declares and no kind pass (see
[Letter kinds](#letter-kinds)). The letter is a request unless `notice` is true. An `idempotency_key` longer than 256 bytes is
`400 bad_idempotency_key`. A key is stored as `plugin:<name>:<key>`, except a
key that starts with one of the module's `mail.legacy_key_prefixes`, which is
stored unchanged. A repeated key returns the first letter once any
condition has passed. When the recipient's inbox is full, the letter is
stored dead and the answer is
`409 inbox_full` with the letter under `error.details.letter`. Recipient and
other mail errors have the codes of the operator mail API.

The optional `if_goal` object requires both `incarnation` (32 lowercase
hexadecimal digits) and `goal_config_revision` (an unsigned 64-bit integer,
including zero) from the same agent view. Trusted Tasks must supply it
when sending `task.goal`. Omission gives `400 bad_request`. The host sets
this policy when issuing the token. Other v1 callers retain the original
behavior when they omit the field.

In the mail transaction, before looking up a duplicate or inserting a
letter, the core checks that the agent still exists, is enabled, has Goal
enabled, uses an image other than `bare:latest` and matches both values.
A mismatch gives `409 goal_conflict` without returning any previous letter.
A recipient missing during initial address resolution still gives
`unknown_recipient`.

A letter in an answer of `mail/send`, `mail/letters` and `error.details.letter`
is the whole letter of the operator mail API (`id`, `seq`, `from`, `to`,
`subject`, `body`, `kind`, `data`, `needs_reply`, `created_at`, `answered_at`,
`close_note`, `dead_at`, `dead_reason` and the rest). `modproto.Letter` is the
part a module reads; it ignores the other fields.

**`POST mail/close`.** Closes the open letters (not closed, not dead) that the
request selects: it sets `answered_at`, and `close_note` to `note`, and
answers how many it closed. A repeated call closes nothing more. The fields
combine with AND:

| Field | Selects |
| --- | --- |
| `ids` | These letter ids, at most 1000 |
| `kinds` | These kinds. Every kind must be one of the module's `mail.kinds`, else `403 forbidden` naming the kind. Empty means all of them |
| `to` | The recipient |
| `data` | String values of top-level `data` fields; each key matches `^[a-z][a-z0-9_]*$` |
| `author` | The asker: `data.from` when it is set, else the sender. Empty means no author filter |
| `created_before` | An RFC 3339 time; the letter was created at or before it |
| `note` | Required, at most 200 bytes |
| `if_recipient` | Optional object with required `source_seq`, a nonnegative signed 64-bit integer |

Neither `ids` nor `kinds` is `400 invalid_argument`, and so is a missing or
long note, a bad data key, an empty string in `author`, and a
`created_before` that does not parse or is the zero time (both would widen
the close), and more than 1000 `ids`. The close is always limited to the
module's kinds, also when it names letters by id, so a module cannot close a
letter of another kind. A module that declares no kind is `403 forbidden`.
A close changes only the letter: it emits nothing, neither a mail hint to the
recipient nor an audit event.

With `if_recipient`, the core applies the filters in the same writer
transaction only if the agent exists and `source_seq` is strictly greater
than its [lifetime boundary](/docs/architecture/state-model#agent-lifetimes)
`event_after`. A disabled agent can still match. An absent agent or an
earlier or equal sequence gives `closed: 0`. Zero explicitly matches no
lifetime and is reserved for [legacy recovery](/docs/architecture/messaging#legacy-iteration-closes).
Omitting the condition keeps the ordinary close semantics.

**Conditions on both routes.** Each requires `agents.read` in addition
to the route's permission and exactly one canonical `agent:<name>` in
`to`. A conditional send also requires `agents.fields`, declaration of
`current_goal_task_key`, the declared sender `system:goal` and the declared
kind `task.goal`. Null, missing, repeated or unknown condition members are
invalid. A missing guard implementation or removal marker reader gives
`503 unavailable`. Both calls recheck the token and shutdown state at
writer admission. A marked agent gives retryable `409 agent_removing`.
A database error or missing identity for an existing agent fails the call.

For conditional sends and all closes, the SDK requires a complete HTTP
200 success envelope with `ok: true`. A conditional send must return
one letter with a nonblank ID and the expected sender, recipient and
kind. The one delivery exception is a complete `409 inbox_full` carrying
that matching letter marked dead with
`queue_limit`. Every close must return an explicit nonnegative integer
`closed`, even when zero. A missing or malformed reply cannot confirm
either operation.

**`GET mail/letters`.** Reads the letters of the module's kinds to one
recipient. `to` and `kinds` (comma-separated) are required
(`400 invalid_argument`), and a kind the module does not declare is
`403 forbidden`. `state` is `open` (default) or `any`; `order` is `oldest`
(default) or `newest`; `limit` is 1 to 500, default 100 (another value is
`400 bad_request`). `idempotency_key` selects the letter sent with that key,
mapped as on `mail/send`; longer than 256 bytes is `400 bad_idempotency_key`.
There is no cursor: the stale-notice check of Tasks reads the oldest page and,
when that page is full, the newest page.

**`PUT mail/addresses`, `POST mail/addresses`, `DELETE mail/addresses/{address}`.**
`PUT` replaces the module's addresses with the set, at most 10 000 (the body
may be 4 MiB); `POST` adds one, and a repeat is a no-op. In `PUT` and `POST`
an address is `<scheme>:<name>` with a scheme of the module's
`mail.address_schemes` and a name matching
`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, else `400 invalid_argument`; an address
another module holds is `409 address_taken`, and a `PUT` with one changes
nothing. `DELETE` validates nothing: it removes the address when the module
holds it and does nothing otherwise. Each answers how many addresses the
module holds after the call. See [Letters to a module
address](#letters-to-a-module-address).

**`GET mail/position`.** The highest letter `seq` the core has written, `0`
when it has written none. A module reads it before it starts something that
must not see the letters already written; the tasks module stores it in a new
queue trigger.

**`GET agents`, `GET agents/{name}`.** A narrow, read-only projection, read
through the store's read pool: `name`, `enabled`, `group` and `image` (the
active image ref), the Goal settings `goal_enabled`,
`goal_wait_customer_timeout_s` and `goal_delivery_cooldown_s`, the projected
Goal pair `current_goal_task_key` and `last_goal_delivery_at`, the
current `goal_config_revision`, and the halt flags
`policy_halted` (an error-reason halt only) and `halted` (either halt). An
unknown agent is `404 not_found`. The pair is a projection of the Tasks-owned
Goal row, not its authority; a reader that must decide on the current Goal
uses the owned row (workflow availability does; ordinary task visibility does
not consult Goal state at all).

Each view includes the [agent lifetime](/docs/architecture/state-model#agent-lifetimes)
from the same read as the settings. `incarnation` is an opaque string of
32 lowercase hexadecimal digits. `event_after` is a nonnegative 64-bit
integer, included even at zero. Missing identity metadata fails the entire
read. The same fields travel in `iteration.prepare`'s `agent_config`,
including prompt previews. Operator responses and event payloads omit
them. The event reader continues to use its saved cursor.

**`GET groups`.** The stored group names, `[{name}]`, through the read pool —
including a group with no members. A module decides principal existence and
snapshotted visibility from this list and `GET agents`, loaded before its
transaction; it never reads the core's `agents` or `groups` tables itself.

**`GET agents/{name}/iterations` and `.../iterations/terminal`.** Two distinct
histories, each capped at 64 independently and each answered `404 not_found`
for an unknown agent. The recent history is every status in insertion order
(`rowid DESC`); the terminal history is only ended rows (`ended_at <> ''`),
ordered by end time then id (`ended_at DESC, id DESC`), so it still finds the
last ended iteration behind 64 newer running rows. The Goal reconciler reads
both: the recent window counts the failed-iteration streak, the terminal
window names the latest terminal iteration.

**`PUT agents/{name}/fields/{field}`.** Writes one declared module-owned
field projection. The only known field is `current_goal_task_key`, and the
calling module must declare it in `agent_fields` and hold `agents.fields`
or receive `403 forbidden`. An unknown field gives `404 not_found`. No
request value is used as a SQL identifier.

Send `value` (the key) and `last_delivery_at` together with the
`goal_config_revision` and `incarnation` from one agent view. Both strings
in the projected pair can be empty. A nonempty timestamp outside canonical
store time gives `400 bad_request`. The core checks both guards in one
update and reads the resulting view or the cause of refusal in the same
transaction. An unknown agent gives `404 not_found`.
A stale incarnation or revision gives
`409 projection_conflict`, even if Goal is disabled. A current nonempty key
while disabled gives `409 goal_disabled`. A current clear is allowed.

Trusted writers must supply all four fields. The host identifies them
by the origin of the token it minted. A name or copied manifest cannot
select this policy. For v1 compatibility, other authorized module
processes can still omit `incarnation` and use the revision check alone.
The host has no installation date for this decision. Omission by a
trusted writer gives `400 bad_request`. An explicit empty, null, malformed
or duplicate incarnation always fails with HTTP 400.
Of the shipped modules, only Tasks declares `agents.fields`.
Scripts reads agent views and can ignore the two added fields.

**`POST agents/{name}/runtime`.** The launch of a command "as the agent", the
same launch the core uses for an agent's processes: `cwd` is the agent's
effective working directory; `env` is the daemon environment, the agent's
environment and its secrets, with the agent bin directory on `PATH`; `argv`
is the request's `argv` wrapped so that Bash first sources the global and the
agent shell scripts; `agent_dir` is the absolute agent directory. With
`tools_socket: false` the environment has none of `TARIBOY_TOOLS_SOCKET`,
`TARIBOY_DAEMON_SOCKET`, `TARIBOY_PLUGIN_SOCKET` and `TARIBOY_PLUGIN_TOKEN`.
An empty `argv` is `400 bad_request`, an unknown agent `404 not_found`. When
the agent exists but the launch cannot be built, for example because its
secrets cannot be read or Bash is missing, the answer is
`422 launch_failed` with the cause as the message and the agent directory
under `error.details.agent_dir`.

**`GET events`.** See [Event log](#event-log).

**`PUT ai/limits`.** Replaces the module's whole set of AI spending limits in
one transaction and answers how many limits it got and how many it added,
changed or deleted; a limit that did not change is not rewritten, and an
empty set deletes every limit of the module. The set has at most 10 000
limits and the body at most 16 MiB. A limit is `{id, label, values,
limit_usd, message, scope}`: `id` matches `^[a-z0-9][a-z0-9:._-]{0,63}$` and
appears once in the set; `label` is `task_id` or `epic_id`, the lease label
the AI proxy records in `ai_requests`; `values` are 1 to 100 000 values of 1
to 128 bytes, stored sorted without duplicates; `limit_usd` is a finite
amount above 0; `message`, the text of the refusal, is one line of 1 to 200
bytes; `scope`, the scope of the audit event `budget_block`, is one line of 1
to 100 bytes. One invalid limit refuses the whole set with
`400 invalid_argument` naming the limit and the field, and nothing is stored.
A limit is exhausted when the cost of the requests whose label is one of its
values, rounded to 6 decimals, reaches `limit_usd`. The proxy checks the
`task_id` of every request against the limits over `task_id`, whatever
module registered them; it checks no request against a limit over
`epic_id`. See [Task budgets](/docs/architecture/ai-proxy#task-budgets).

**`POST ai/usage/sum`.** Sums the cost of the requests whose `label`
(`task_id` or `epic_id`) is one of each set's values, rounded to 6 decimals,
and answers one sum for each set, in the order of the sets. At most 1000 sets
and a body of at most 16 MiB; each set has a non-empty `id`, used once, and
at most 100 000 values of 1 to 128 bytes. A set without values sums to 0.
Anything else is `400 invalid_argument`.

**`GET ai/usage/by-label`.** The AI work per value of `label` and agent:
iterations, requests, tokens, cost and the first and last request time.
`label` must be `task_id` (else `400 invalid_argument`); `agent` narrows it to
one agent; `since` and `until` are stored times (UTC, nine fractional digits)
bounding the request time as `[since, until)`, and an empty bound is open.
`tasks.activity` reads it.

**`POST iterations/focus`.** Sets the focus of an agent's running
iteration: the `task_id` and `epic_id` labels of its AI lease, which the AI
proxy records on every request of the iteration, and its focus key, which
selects the instant letters and goes into the iteration's
`iteration.finished` event. It acts only on `iteration` when that is the
agent's running iteration as the core knows it. The two parts are set
separately, each only when it is empty: the labels when the lease carries
none (a lease that already carries the same labels keeps them), then the
key, only when exactly one live lease matched and the iteration has no key.
`leases` is the number of live leases the labels call matched: 0 when the
iteration is another one or has no live lease, or when its lease carries
other labels, and then nothing is set. `set` tells what this call set. With
`clear`, the call takes back the parts it names instead (`labels` empties
the lease labels, `key` the focus key), ignores `key` and `labels`, and
answers what it cleared with `leases` 0. An empty `agent` or `iteration`, or
a set without `labels.task_id`, is `400 bad_request`. The focus key lives in
the daemon's memory, as the one `iteration.prepare` answers; an iteration
adopted after a daemon restart has none, and a set then changes only the
labels.

**Handover routes.** See [Legacy table handover](#legacy-table-handover).

### Module reads

The three POST routes used by Assessments and the [latest image read](#latest-image-tags)
require a live token issued by the host for a trusted bundled module and
the exact permission in the table. The core rechecks the token after reading
the body. Assessments makes the following calls through the private socket
without holding a local SQL connection.

- `(*modkit.Client).CallService` sends the provider's JSON object directly
  to `modules/{module}/services/{service}` and unwraps one result envelope.
  The caller needs a grant for another module by name, such as
  `modules.call:tasks`. Wildcards and self-calls are invalid. Tasks shares
  `metrics.snapshot` and `assessment.subject`. The readiness probe
  `startup.status` and the visibility check `task.titles` stay private.
  A missing grant gives 403 before dispatch. A private, unknown or
  unavailable service gives `503 module_unavailable`. Only this typed
  status and code permit server metrics to omit task data. A failed
  connection to the core or a malformed reply fails the read.
- `IterationImages` sends one or two distinct nonempty iteration IDs to
  `iterations/images`. It returns only the snapshots it finds.
- `AIUsageByIteration` sends either a request-time interval
  `[since, until)` in [stored UTC time](/docs/architecture/state-model#stored-times)
  or a nonempty list of exact task keys to `ai/usage/by-iteration`.
  Rows group by iteration, agent and original task label, including work
  without a task. They contain `iteration`, `agent`, `task_key`,
  `started_at` (iteration start or first request), `input_tokens`,
  `output_tokens`, `cache_write_tokens`, `cache_read_tokens`, unrounded
  `cost_usd` and the three image fields. When the iteration image is
  unavailable, those fields come from the requests. With
  `include_fallback_versions`, the same read maps each nonempty digest to
  the greatest nonempty version across all iterations. This map can be
  nonempty even when the selected period has no usage.

Each iteration read uses one read-only transaction and releases it before
writing the reply. No matches give `rows: []`. The SDK requires every
row field even when zero or empty. It makes one request without redirects,
reads through EOF and accepts up to 64 MiB for a success or 64 KiB for
an error. A service call allows 35 seconds, including five seconds to
receive the gateway timeout. An earlier caller deadline always applies.

#### Latest image tags

`(*modkit.Client).LatestImages` sends `POST /api/module/v1/images/latest`
with one JSON object such as `{"names":["reviewer","basic"]}`. The only
field is `names`, an array of 1 to 512 distinct names matching
`^[a-z0-9._-]+$` except `.` and `..`. An invalid name, a duplicate or an
unexpected field rejects the whole request with `400 bad_request`.
The request body limit is 1 MiB. The SDK allows 30 seconds or the
caller's earlier deadline.

The core reads only the requested `latest` tags, locking each image name
separately. Different rows can reflect different instants. A successful
reply has one row per name in request order. All four fields are required.

| `status` | Meaning | `version` | `error` |
| --- | --- | --- | --- |
| `built` | The manifest declares a version | Its `image_version` | `""` |
| `unversioned` | The manifest has no version | `""` | `""` |
| `missing` | The `latest` pointer is absent | `""` | `""` |
| `error` | The pointer or its target cannot be read, including a missing target | `""` | Diagnostic text |

An `error` row leaves the other rows usable. An unavailable reader gives
`503 unavailable`. A reader failure or inconsistent result gives
`500 internal`. The SDK rejects an incomplete reply, a name out of order or
fields inconsistent with the status. A failed call returns no partial rows.

Stores uses `images.latest` for inventory and automatic builds.

### Runnable image transfers

The three image transfer routes require a live token for the trusted
bundled module named `stores` with `images.portable`. The private listener
returns `403 forbidden` for a different module or a missing grant.
The operator listeners return `404 not_found` for all three routes.
[Operator imports and exports](/images#import-and-export) reach Stores through
the gateway with a 64 MiB upload limit.

The packaging service owns the outer archive, staged files and preview
IDs. The socket carries only the inner runnable image and its metadata.
No staging path or import ID crosses it. The methods on `*modkit.Client`
implement `imageportable.Artifacts`.

- `OpenImageArtifact` sends `application/json` with a single nonblank
  `ref`, for example `{"ref":"demo:latest"}`. HTTP 200 returns a binary
  frame. The core captures the metadata and bytes together, so moving a
  tag during the download cannot change the image in flight. Read through
  EOF and verify the size and SHA-256 before accepting it. Always close
  the returned stream, even after a read error. Closing early cancels
  the request. A short export aborts the stream without appending JSON.
- `ValidateImageArtifact` uploads a frame. The core checks the compressed
  bytes, runnable archive, image digest, plugin order and current plugin
  availability. HTTP 200 with `{"ok":true,"result":{"valid":true}}`
  confirms validation. The core retains no preview.
- `InstallImageArtifact` uploads the staged image again. The core reads
  and verifies the bytes before locking the target name, repeats the
  archive and plugin checks under the lock and publishes or reuses the
  image. It holds no image lock during socket I/O. HTTP 200 with `ok: true`
  requires an `ImageInstallResult` containing the installed `ref`, its
  `digest` and an explicit `reused` boolean, even when false. The caller
  owns the upload files for both validation and apply. Close each file
  after the call returns, including on failure.

**Binary frame.** Use `Content-Type: application/octet-stream` with no
additional content encoding. Set `Content-Length` to exactly
`4 + metadata byte count + artifact.size`. Write the three parts in order.

1. A four-byte unsigned big-endian count of metadata bytes.
2. One strict UTF-8 JSON object of that length, at most 16 MiB. It holds
   `artifact` and, for apply only, a required string `target`. An empty
   target keeps the original ref. A nonempty target specifies the
   destination ref. Missing, null, duplicate or unexpected fields are
   invalid.
3. Exactly `artifact.size` raw bytes of the compressed runnable archive,
   from one byte to 64 MiB independently of the metadata limit.

All five `artifact` fields are required. The `ref` and `digest` identify
the image. The `sha256` field has 64 lowercase hexadecimal digits and
covers the exact compressed bytes counted by `size`. Preserve the manifest
order in the `plugins` array of names. Use `[]` for an image with no plugins.

**Deadlines and outcomes.** The server allows 30 seconds to read the
request and 30 seconds to write a binary export. After a complete upload
it clears the socket deadlines during validation and the wait for the
target lock, then allows four seconds for the JSON reply. The SDK sets a
separate 30-second deadline for the HTTP exchange, including the export
stream through EOF or close. Earlier caller cancellation still applies.
For uploads, the SDK waits for any local `Read` in progress before
returning the reader to the caller. A blocked read can outlast the
deadline. Use a staged file or a reader you can cancel independently.

The core rechecks the token after upload. Disconnect, token revocation
and shutdown cancel the request. The provider checks cancellation again
after acquiring the lock and before publication. Cancellation cannot
undo a committed install.

Invalid media, framing or binary lengths give `400 bad_request`. A missing
provider or shutdown gives `503 unavailable`. Typical refusals are
`404 image_not_exportable`, `400 bad_archive` and `409 image_import_failed`.
The SDK accepts JSON replies up to 64 MiB for success and 64 KiB for
errors. A complete HTTP 4xx or 5xx error envelope becomes a
`*modproto.ServiceError` with status, code, message and optional details.

The SDK makes one attempt and follows no redirects. A lost, truncated
or malformed reply after sending apply leaves the outcome unknown
(`modkit.ErrImageInstallUnknown`). Check the target before deciding
whether to try again.

### Telegram commands

The daemon verifies `tariboy-plugin-telegram` against the declaration in
`internal/telegramproto`. The process keeps its forum settings and polling
offset in its workdir. It publishes plugin actions and a mail sink.
[Forum commands](/docs/plugins#bundled-telegram-plugin) use
`POST telegram/command` on the private listener. The host checks the
command name and its supported fields before dispatch. Agent operations
run in core. Task operations use the active Tasks gateway and return
`503 module_unavailable` when Tasks is offline. Agent commands and mail
remain available. Telegram waits up to 20 seconds for a command and reads
up to 4 MiB of reply data. A lost reply can follow a completed operation.

### Compose callbacks

The private Unix socket accepts these requests from the trusted bundled
`compose` module with `compose.callbacks`. The operator socket does
not expose them. The [Compose process](#the-compose-module) uses these
calls for import, export and first-run setup.

Each request is one JSON object of at most 1 MiB. Send
`Content-Type: application/json` without compression or query parameters.
The SDK sends each request once. If a write loses its reply, the error
matches `modkit.ErrComposeCallbackUnknown`. Inspect the current state
before issuing another write.

Team export reads the group's lead and the members' public configuration.
Import checks exact image references in batches of up to 512 and receives
availability in the same order. Group creation and agent startup use the
same core services as a local import. A matching agent can be reused.

Only one automatic setup claim can succeed per daemon start. Status reads
can request harness information on the daemon's PATH and read Store
registrations without waiting for Git. Registration uses the configured
default source and respects the operator's removal of that Store. Building
the starter image uses the registered Store's name and records the
initiator as `onboarding`. Registration and build wait for completion or
cancellation independently of status reads.

### Stores build and removal callbacks

Only the trusted bundled module named `stores` with `stores.callbacks`
can call these three POSTs on the private Unix socket. The core checks
the identity and permission before and after reading the body. A wrong
module or missing grant gives `403 forbidden`. Operator listeners return
`404 not_found`.

Send one UTF-8 JSON object with `Content-Type: application/json`, no
compression and no query parameters. All fields in these three
[requests](#routes) are required strings. The body limit is 1 MiB
(`413 too_large`). Malformed JSON gives `400 bad_json`. Missing, null,
duplicate or unexpected fields give `400 bad_request`.

The three methods on `*modkit.Client` wait for HTTP 200 with `ok: true`
and a complete `result`.

- **`BuildAgentImage`** calls `POST images/agent-build`. Send the calling
  agent's name in `agent` and the target image name in `name`. The agent
  name must match `^[a-z0-9][a-z0-9_-]*$`. Under the image name lock the core
  checks that the agent exists (`404 agent_not_found`) and still has
  `image-creator` (`404 plugin_disabled`). The synchronous tool builder
  resolves relative `path` values from `agents/<agent>/workdir` regardless
  of the agent's configured CWD. It accepts absolute paths, resolves
  `extends` and checks plugins. A blank name or path gives `400 missing_args`.
  Invalid image refs give `400 build_failed` with the builder's diagnostic.
  Send `"tag":""` to publish `latest` and, when present, `image_version`.
  A nonempty tag publishes only that tag. The result gives the requested
  `name`, a nonempty array of published `tags`, the first entry as `tag`,
  a nonempty `digest` and a nonnegative integer `layers`, including zero.
  The build creates no entry in the operator's operation history.
- **`BuildAutoImage`** calls `POST images/auto-build` with just a
  `selector` in the form `STORE/NAME`.
  Both names must match `^[a-z0-9._-]+$` excluding `.` and `..`. Release
  the catalog lock before calling so the builder can acquire it for source
  preparation. The core runs one [automatic build](/images#automatic-refresh-and-build)
  through `image.build` with `initiator: auto` and `wait: true`. It returns
  `{"completed":true}` only after success. A failure returns the build
  error, for example `409 store_not_git`. Disconnecting ends the wait.
  Once the operation starts, the daemon runs it independently of the caller.
- **`StoreRemoved`** calls `POST stores/removed` after a successful deletion.
  Send the valid Store `name` and nonblank `source` exactly as registered.
  The callback never deletes a Store. The core records
  `onboarding.default_store` as `removed`
  when the name is `tariboy` or the source matches the configured or built-in
  default, even under an alias. This prevents registration on restart. Both a
  successful update and an unrelated Store give `{"completed":true}`.
  `store.remove` reads and deletes the registration under one catalog lock,
  then reports the deleted row through this callback. A failed deletion
  leaves the marker alone. A failed marker write returns `500 internal` after deletion.

The server allows four seconds to read the body and four seconds to
write the reply. It clears the socket deadlines during the call. Both
builds use the caller's context without a fixed SDK timeout. `StoreRemoved`
allows 30 seconds or the caller's earlier deadline. Disconnection or
token revocation cancels the request. A missing provider or shutdown
gives `503 unavailable`, except that an accepted agent tool can drain
during shutdown under its original token. Cancellation cannot undo
a committed write.

The SDK makes one attempt and follows no redirects. It accepts up to
64 MiB for success and 64 KiB for errors. A complete HTTP 4xx or 5xx
error envelope preserves the status, code, message and optional details
in `*modproto.ServiceError`. A lost or invalid reply or cancellation
after dispatch leaves the outcome unknown (`modkit.ErrStoreCallbackUnknown`).
Check the image, operation history or onboarding state before taking
further action. Never replay an unconfirmed request automatically.

### Agent references

Only Tasks requests `agents.references`. Both routes require a trusted
token issued by the host for a [verified Tasks child](#supervised-tasks-startup).
The token identifies the owner. An authorized request without a configured
reference store gets `503 unavailable`. After acquiring the writer, the
core rechecks the token lifetime, permission, cancellation and shutdown
before applying a patch.

- `GET agent-references` returns the owner's set in binary name order.
  Start at `offset=0`. Use the first page's `version` on every later page
  and advance by the number returned until reaching `total`. The limit
  defaults to 500 and accepts 1 through 500. The 2 MiB reply limit can end
  a page early. The SDK rejects a change of version or total, missing
  progress, duplicates and out-of-order names.
- `PATCH agent-references` requires the expected `version` and both arrays
  `hold` and `release`. At most one array may be nonempty. Each entry is
  a unique agent name paired with its `incarnation` from the agent view.
  The core checks the version and every pair in one transaction. Each
  patch can contain up to 500 pairs in at most 2 MiB. A pair must also
  fit a future page and release with a full-width version. A successful
  patch always [changes the version](/docs/architecture/state-model#module-agent-references),
  even when both arrays are empty.
- HTTP 409 distinguishes `reference_conflict` (the set version changed),
  `agent_changed` (the agent is missing or replaced) and `agent_removing`
  (a new hold on a marked name). A refusal changes nothing. A missing
  reply leaves the commit uncertain. Read the full set again before
  deciding what to hold or release.

Agent removal marks the name before taking the runtime gate.
A hold that sees the marker fails and a release remains possible. Every
enabled `agent.remove.check` hook runs in name order. Incomplete
inventory, a failed call, a stopped provider or a change of token lifetime
during dispatch gives `503 module_unavailable` ahead of any refusal. If all
providers allow removal, the core reads the first owner through the single
writer so an earlier hold has committed or rolled back before shutdown.
A remaining owner, even a disabled or absent module, gives `400 rm_failed` with
`agent <name> is referenced by module <module>`.

The marker stays through teardown. `keep` and a purge of leftovers also
serialize on the name and temporarily block new holds, but skip hooks
and owner reads. Restore marks the destination through file unpack and
module import. A forced replacement checks durable references before entering the
runtime gate. It also retains the [foreign key](/docs/architecture/state-model#module-agent-references)
in the restore transaction and makes no removal hook call.

#### Private Tasks pool recovery

Tasks takes the SDK workdir lock before opening `tasks.db` and
holds it until the database closes. On first open, the SDK installs
the private schema, including the pool member identity table and all eight
triggers. The service creates the default `TASK` queue if absent. Tasks
declares no `legacy_tables` and copies no task data from the core.

On every start, Tasks verifies that the core and the private
database belong to the same installation before Tasks can change core
references. Tasks checks local memberships and saved
[incarnations](/docs/architecture/state-model#agent-lifetimes) against
the full agent projection, including disabled agents. The module
admits work and snapshots only after successful reconciliation and
[registration](#supervised-tasks-startup).
A sticky or manually selected holder must also match the operation’s
captured identity inside the assignment transaction.

One cancellable lock serializes pool edits, reconciliation and the
read-only removal hook. Tasks releases SQL connections before every
socket call. A rebind first reserves all requested identities in
conditional batches. Until every hold is confirmed, membership stays
unchanged. After commit or a confirmed rollback, Tasks checks the
affected names across every queue and releases only confirmed nonmembers.
Cleanup failure preserves the command result.

At startup or before the next change after an uncertain operation, Tasks
reads all references at one version, reserves missing members and releases
extras. Even matching sets require an empty conditional patch. This
advances the version so a delayed release cannot undo a new reservation.
If the old release wins first, Tasks starts a fresh pass, up to three
attempts in total. Only a confirmed version conflict permits this retry.
A lost reply invalidates the cached version. A late reply cannot replace
a newer confirmation.

#### Private Goal recovery

After verifying the installation and reconciling pool references, Tasks
reads the full registry,
including stopped agents, before and after scanning the retained Goal
changes. A different registry restarts the scan. A missing or contradictory
reply keeps service blocked. Reconciliation retires missing [Goal owners](/docs/architecture/state-model#agent-lifetimes).
It also binds replacements unless an [agent restore](#private-goal-archives)
is still in progress.

Startup, an expired cursor, a lifetime mismatch, a periodic check and
the module's create and remove subscriptions all trigger reconciliation.
Each pass invalidates work prepared before it, even when the owner and
cursor stay the same. Ordinary event saves leave admission unchanged.
The reader [replays retained events](/docs/architecture/iteration-loop#the-end-of-an-iteration)
through an explicit empty page before
allowing preparation, preview, selection, assignment, projection repair
or mail publication. The publisher finishes its first pass
over due closes before [Goal delivery](/docs/architecture/messaging#goal-delivery).

#### Private Goal archives

An agent backup carries the authoritative Goal selection in `modules.tasks`.
The core agent row holds its projection.
The same version supports restores under a new name or with `--force`.
The archive does not contain the task tree or queue.

After checking the source owner, `agent.export` returns the local pair in
`meta.json` under `modules.tasks`. It preserves both strings verbatim,
including an empty selection and any fractional seconds in the delivery
time. For example, a cleared selection can still have a delivery time.

```json
{"current_task_key":"","last_delivery_at":"2026-12-13T08:13:14.123456789Z"}
```

An owner without a row exports `{}`. Export never seeds the row. The
archive carries no local owner identity, generation or completion record.

Before the core transaction commits, restore binds the destination's
in-memory reservation to the new incarnation and the archived Goal
configuration revision. The list and single-agent reads
expose `restore_revision` only for that incarnation while the reservation
is active. The value stays fixed even if the agent changes Goal settings.
The reservation ends on return, including rollback or failure.

Tasks records the previous owner or its absence and the local generation
before reading the destination through the module API. It checks the
incarnation and active reservation, then rechecks ownership and generation
in one local transaction. That transaction binds the new owner at the
archived revision, clears pending completion evidence, replaces the pair
or removes it for `{}`, and advances the generation. Tasks queues projection
repair after commit. Reconciliation defers the marked name. Selection,
workflow assignment, projection repair and pending Goal changes wait for
a fresh read after release.

A hook admitted before a timeout can still commit first. Once recovery
or another import binds the owner, a late hook cannot overwrite a later
choice or reset. On restart, Tasks keeps a committed pair for the matching
owner even if the reply was lost. **Only a verified owner without a row**
can fall back to the core projection, which may lag. This can happen when
import was skipped or interrupted before commit. Startup never replays
the hook. See [Backup and restore](#backup-and-restore) for retry behavior.

### Goal redelivery audit

Tasks calls `POST agents/{name}/audit/redelivery` once after it
commits a [retry delivery](/docs/architecture/messaging#goal-delivery)
and queues projection repair. The request names an existing agent and
contains exactly five fields.

| Field | Accepted value |
| --- | --- |
| `iteration_id` | ID of the newest failed iteration in the recent history, 1 to 256 bytes |
| `subject` | Delivered task key, 1 to 256 bytes, preserved verbatim including legacy and imported keys |
| `failures` | Failure count in the recent window, 1 to 64 |
| `pause_s` | Positive integer seconds. A configured cooldown longer than 600 seconds still applies |
| `last_status` | `harness_error`, `timeout` or `no_i_am_done` |

Invalid JSON or UTF-8 gives `400 bad_json`. An oversized body gives
`413 too_large`. Invalid, duplicate or unknown fields give `400 bad_request`.
The core validates the agent and rechecks the token lifetime,
permission, trusted identity and cancellation. An unknown agent gives
`404 agent_not_found` and shutdown gives `503 unavailable`. The core trusts
Tasks to report the delivery and iteration history. It records
`goal_redelivered` from `system` in the same per-agent sequence as other
daemon entries, with the iteration ID and data fields `task_key` (from
`subject`), `failures`, `pause_s` and `last_status`. It emits no operator
stream event.

HTTP 200 with `{"ok":true,"result":{"attempted":true}}` confirms an attempt.
A log write can still fail. A crash after the delivery commit can lose the
entry, and a lost reply leaves the outcome unknown. Cancellation cannot
undo a write already underway. The SDK waits at most two seconds or until
earlier caller cancellation. During that wait Tasks holds the Goal
reconciler lock and, for inline event handling, the reader lock. It releases
the SQLite writer before the call. If the audit fails, Tasks continues
without repeating the call or the letter. The event cursor can advance.

### Workflow environments

`POST runtime/environment` requires a live bundled identity with
`runtime.environment`. Tasks uses `(*modkit.Client).GlobalShellEnv` and
`ScriptRuntime` over the private Unix socket. The global scope runs the
configured global profile. Agent scope also loads the named agent and
its secrets in one read snapshot, releases the connection, and sources
the global then agent profile in the holder's working directory.
An invalid scope, missing or unexpected agent, or duplicate or unknown
field gives `400 bad_request`. There is no command, directory or script
parameter. See [Run modes](/docs/task-workflows#run-modes).

The result's `data` is standard base64 of the working directory followed
by a NUL and zero or more NUL-terminated `NAME=value` entries. The directory
is empty for global and absolute for agent. Values may be empty or contain
non-UTF-8 bytes. The limits are 65,536 entries, 8 MiB decoded including the
directory, 12 MiB for the reply and 64 KiB for errors. The shell gets 30
seconds plus up to one second for pipe cleanup. The SDK allows 40 seconds
or the caller's earlier deadline and refuses redirects.

Only a complete `422 launch_failed` or, for agent scope, `404 agent_not_found`
confirms a setup failure. Tasks records a fixed local message and starts
no process. Revocation, disconnection, `503 unavailable`, a missing route
or an invalid response leaves checks and watches pending and sources due
without inserting a run. Tasks waits at least one poll interval before
retrying that job. It has no local fallback.

For required secrets, Tasks uses only names with nonempty global values.
It calls core before writing, or rolls back the entire write when a moved
tag needs a lookup and retries with the names. This includes all items in
a source completion, which keeps its ten-second deadline. Publication
releases the registry lock before following tags. Builds follow with the
operation lease even if a waiter disconnects. Imports use the request
context. A failed follow leaves the publication available for a later retry.

### Store workflow sources

For a `store/workflow` selector, Tasks opens a source over the private
module API socket. The core opens a [source stream](#private-store-source-stream)
on Stores, which checks the registration, directories and regular
`Workflowfile.yaml`. The core gives Tasks a separate random ID and the
absolute path. Stores holds the catalog lock against refresh and removal
until the stream closes. Direct edits remain possible. Tasks
handles a local `--path` itself. The CLI makes the path absolute before
sending it. Direct HTTP validation and build requests resolve relative
local paths against the daemon's working directory.

After 10 seconds waiting for the lock, Stores returns `409 store_busy`
without acquiring the source. Only this complete response lets the SDK
retry until cancellation. Each attempt allows 30 seconds through the first
envelope. An open source has no idle timeout.

Tasks checks the ID after capture, before returning validation results or
publishing a workflow. The core confirms the source with Stores outside its lock, then
rechecks the ID and the original Tasks process. The ID expires if either
process or the open request ends. A replacement cannot confirm or release
another process's source. A stale or foreign ID returns `404 not_found`.
A failed or lost confirmation prevents publication, including a role update
on a repeat build.

Tasks keeps the response open through publication, queue notification and
tag lookup, then closes it even on error. On source disconnect, token
revocation or shutdown, the core invalidates the ID and closes the stream to release the catalog.
Daemon cancellation and API listener failure also cancel pending lock
waits before HTTP shutdown.

### Workflow build operations

A bundled module with `operations.write` can report a build it runs itself.
The core assigns the ID and records the build in the same
[operation history](/docs/architecture#background-operations) operators
already read. All three POST routes accept one JSON object of at most
1 MiB (`413 too_large` above that). Unknown or duplicate fields, nulls,
malformed JSON and trailing data return 400 before any write.

1. **Open** with `kind` set to `workflow.build` and exactly one nonempty
   `path` or `source` after trimming. The core uses the target for the title
   and parameters. It never opens the path or executes a command. The
   optional `initiator` is display text. Read the first JSON envelope as
   soon as the core flushes it and keep that response open as the lease.
2. **Append** a string `line` on a separate request. The runner logs it
   literally and emits the same operation events as for core builds.
3. **Finish** once, also on a separate request. A `workflow_result` needs
   nonempty `name`, `version` and `digest`, a string array `tags` (possibly
   empty) and a boolean `created` (false for a repeat publication).
   A `failure` needs nonempty `code` and `message`. The core checks the
   stored result before confirming `succeeded` or `failed`. Once the runner
   accepts an outcome, it completes the write even if the caller disconnects.
   Never retry a write whose outcome is unknown.

Only the token that opened the lease can append or finish. Missing, closed,
core-owned and other modules' operations all return `404 not_found` for
those writes. Losing the opening connection or revoking its token before
finish is accepted fails the build with `module_unavailable`. Daemon
shutdown interrupts it. The API returns 503 during shutdown or when
the runner is unavailable.

The server allows four seconds each for reading a body and writing a reply.
It clears the write deadline after flushing the opening envelope. The SDK
allows 30 seconds for headers and the complete first envelope, then keeps
the connection open under the module's context even for a quiet build.
Each log or finish call has its own 30-second timeout. The opening stream
can end before the finish reply arrives, so keep reading that reply.

Tasks rejects `bad_source` and `missing_path` before opening an operation.
Store lookup and file reads run inside the operation. Without `wait`, Tasks
returns the initial `running` record even if the build already finished.
With `wait: true`, it waits for the finish acknowledgement and returns the
stored operation on success or the original command error, including
validation details. A lost acknowledgement fails the wait. Check operation
history before starting another build.

An operator disconnect ends the wait only. The build runs under the module
context. On shutdown or loss of the module listener, Tasks stops admitting
image requests, cancels builds and waits for builds and synchronous handlers
to finish before the private database closes.

### The module API contract

The route table in `internal/core/moduleapi/api.go` builds both the router and an
OpenAPI 3 document of the module API, with each operation's permission in
`x-permission`. The document is committed as
`internal/core/moduleapi/testdata/openapi.json`, and `TestModuleOpenAPISnapshot`
fails when it differs from the code. After a change to a route, regenerate it:

```bash
go test ./internal/core/moduleapi -run TestModuleOpenAPISnapshot -update-module-openapi
```

The daemon does not serve this document. The hooks are calls of the core to
a module, not routes of the module API, so they are not in the snapshot either;
they are described on this page. The version in the path changes only for an incompatible change; a new
route or an optional field keeps `v1`.

## Letters to a module address

A module that declares an address scheme, such as `queue`, owns the
recipients `<scheme>:<name>` that it registers through the module API. The
core then accepts a letter to such an address from any sender and stores it
closed, as a letter to `system:*`: it counts against no inbox and wakes no
agent, and the sender's Sent view shows it. A letter to an address that no
module registered is `400 unknown_recipient`.

- **Registration.** The addresses and the owner of each are in the core table
  `mail_addresses`. A module registers them with `PUT mail/addresses` (the
  whole set, for example at start), `POST mail/addresses` and
  `DELETE mail/addresses/{address}`. They outlive the module process: a
  module that restarts or is disabled keeps them.
- **Cursor.** The core keeps one cursor per module in `mail_address_cursors`.
  It starts at the mail position when the module first registers an address
  and advances to each letter's `seq` as the core saves its acknowledgement.
- **Delivery and order.** While the module runs, one delivery goroutine of
  the core reads the letters to the module's addresses past its cursor, up to
  50 at a time, in `seq` order, and posts each to the module's `POST /deliver`
  with the body `{"letter": {...}}`, the whole letter, within 10 seconds. A
  complete, direct `2xx` reply allows the core to advance the cursor. The
  core waits for that write before sending the next letter to any address
  of the module.
- **Retry.** A redirect, interrupted reply, timeout, other failed delivery
  or failed cursor write stops the batch. The core retries the same letter
  on a wake or after 5 seconds. Delivery failures leave `attempts` unchanged
  and never mark the letter dead. Delivery is at least once. After a restart
  the core resumes at the first unacknowledged letter, even if the module
  already committed its effects. Handlers must make retries idempotent.
- **Stopped module.** While the module is not running (crashed, restarting,
  `plugin disable` or modules off), its letters
  are accepted and wait; it gets them in order when it runs again.
- **Removed address.** When a module removes an address, or a `PUT` drops it,
  the letters to it that the module has not received are marked dead with
  reason `address_removed` in the same transaction.
- **Removed module.** `plugin rm` deletes the module's addresses and its
  cursor and marks the letters it has not received dead with reason
  `module_removed`. A later letter to such an address is
  `unknown_recipient`.
- **Retention.** Maintenance keeps letters awaiting a cursor update.

The tasks module registers `queue:<prefix>` for every task queue; see
[Queue triggers](/docs/architecture/messaging#queue-triggers).

## Permissions

| Permission | Grants |
| --- | --- |
| `mail.send` | Sending letters from `plugin:<name>` and, for a core module, from the names in `mail.senders` |
| `mail.send_as` | Sending as any `agent:<name>` or `user:<login>`, with `mail.send`. Core modules only |
| `mail.close` | Closing open letters of the module's own `mail.kinds` |
| `mail.read` | Reading letters of the module's own `mail.kinds` to one recipient. Core modules only |
| `mail.addresses` | Registering addresses of the module's `mail.address_schemes` and reading the mail position |
| `agents.read` | The agent list and one agent, the stored groups, and both iteration histories, read-only |
| `agents.fields` | Projecting the agent fields declared in `agent_fields` (the one known field is `current_goal_task_key`), guarded by `goal_config_revision` and, for trusted writers, `incarnation`. Core modules only |
| `agents.references` | Reading and changing the module's own [agent references](#agent-references). Verified Tasks only |
| `audit.redelivery` | Requesting a [Goal redelivery audit](#goal-redelivery-audit) attempt. Trusted Tasks only |
| `agents.runtime` | The launch environment of any agent, secrets included. Core modules only |
| `runtime.environment` | [Workflow environments](#workflow-environments) after shell profiles, including daemon variables and agent secrets. Bundled modules only |
| `events.read` | The event log, limited to the types in `events` |
| `ai.limits` | Replacing the module's AI spending limits. Core modules only |
| `ai.usage` | Reading AI spending per label value. Core modules only. [Usage by iteration](#module-reads) also requires host trust |
| `iterations.images` | Reading iteration image snapshots. Trusted bundled modules only |
| `images.latest` | Reading [latest image tags](#latest-image-tags) by name. Trusted bundled modules only |
| `images.portable` | Exporting, validating and installing [runnable images](#runnable-image-transfers) on the private socket. Trusted Stores only |
| `modules.call:<module>` | Calling explicitly shared services of the named module. Trusted bundled modules only |
| `iteration.focus` | Setting and taking back the AI lease labels and the focus key of an agent's running iteration. Core modules only |
| `telegram.callbacks` | [Forum commands](#telegram-commands) on the private socket. Trusted Telegram only |
| `compose.callbacks` | [Team and first-run operations](#compose-callbacks) on the private socket. Trusted Compose only |
| `stores.callbacks` | Requesting [agent and automatic builds or reporting a removed Store](#stores-build-and-removal-callbacks) on the private socket. Trusted Stores only |
| `stores.workflows.read` | Opening and confirming [Store workflow sources](#store-workflow-sources). Bundled modules only |
| `operations.write` | Opening, logging and finishing [workflow build operations](#workflow-build-operations) for the current token lifetime. Bundled modules only |

The core checks the permission on every module API call and shows a module's
permissions and capabilities in `tariboy plugin inspect` and
`tariboy plugin ls`. Permissions are a declared contract, not a sandbox: a
module runs under the daemon's account. See
[Security and controls](/docs/security-controls#modules).

## Event log

The event log is the table `module_events` in `tariboyd.db`. The core writes an
event in the same transaction as the change it describes, so an event is never
lost and never appears without its change. The exceptions are
`ai.limit.exhausted`: a refusal changes nothing, and the AI proxy writes the
event in its own transaction off the request path; and `agent.changed`, which
the agent manager writes in its own transaction, so a failed write is logged
and the operation still stands. For Start and Restart it is written after the
agent's settings are saved and before the agent's process starts; for Stop,
after the settings are saved and the agent's loop is told to stop, and before
the running iteration's process is killed; for a loop settings change, before the agent's engine is woken; for an
image change, after the new image is installed and before the agent starts.

| Type | When | `data` |
| --- | --- | --- |
| `agent.created` | An agent is created | `{"name"}` |
| `agent.removed` | An agent is removed | `{"name", "mode"}`, where `mode` is `remove`, `keep` or `purge` |
| `agent.changed` | An operation may have changed what the agent works on: it was started or stopped, its loop settings changed, it was restarted, or its image changed | `{"reason"}`, where `reason` is `start`, `stop`, `config`, `restart` or `image`. A restart writes `stop`, then `restart` |
| `agent.config_changed` | The same transaction as a `goal_enabled` transition and its `goal_config_revision` increment | `{"field": "goal_enabled", "enabled", "goal_config_revision"}`: the new value and the revision after the transition. It never carries a task key — the key is module-owned state the reader resets and re-selects itself. Only a module shipped with tariboy may declare it |
| `customer.renamed` | Reserved for shipped modules. The daemon emits no such event and Tasks has no subscription | — |
| `iteration.finished` | An iteration of the event's `agent` ended: its row got a terminal status | `{"iteration", "focus_key", "prepared_at", "finished_at", "status"}`: the iteration id; the focus key the iteration ran with, empty when it had none or the daemon restarted while it ran; when it was prepared, as sent in `at` to `iteration.prepare` (RFC 3339 with nanoseconds in UTC, trailing zeros of the fraction trimmed; absent when the iteration was not prepared); the row's `ended_at` as stored (UTC, nine fractional digits); and its terminal status. Both times parse as RFC 3339 with nanoseconds. A manual run refused because the agent's session is alive writes one with the status `failed` and no focus |
| `ai.limit.exhausted` | The AI proxy refused a request of the event's `agent` because a module's limit is spent | `{"module", "limit", "label", "value", "limit_usd", "spent_usd"}`: the module and the id of the limit, its label, the label value of the refused request, the limit and what its values spent. At most one event for each module, limit and value in 10 seconds; the throttle is in memory, and a failed write is logged and forgotten, so the next refusal writes it |

`iteration.finished` carries the focus key of every agent's iterations, so
only a module shipped with tariboy may declare it; an operator install that
does is `403 permission_denied` naming the event. `agent.changed` carries
only a reason and is open to any module, as `agent.created` is.
`agent.config_changed` and the reserved name `customer.renamed` remain
shipped-only. An operator install that declares either gets
`403 permission_denied` naming the event.

The data of `ai.limit.exhausted` names task keys and spending, and the event
is written for every module's limits alike, so only a module that holds
`ai.limits` may declare it in `events`; a manifest that declares it without
that permission is `403 permission_denied`, a core module included. The
tasks module handles only the events whose `module` is `tasks`.

An event has `seq` (increasing), `type`, `agent`, `ts` (UTC, nine fractional
digits) and `data`.

`GET /api/module/v1/events` reads it:

| Parameter | Meaning |
| --- | --- |
| `after` | Cursor: return events with a greater `seq`. Default `0`. |
| `types` | Comma-separated types. Empty means every type in the manifest's `events`. A type the manifest does not declare is `403 forbidden`. |
| `limit` | 1 to 500, default 100. |
| `wait_s` | 0 to 25 seconds, default 0. When no event is ready, the request waits up to this long for one. |

A bad value is `400 bad_request`. A module whose manifest declares no event
type always gets an empty list. When the daemon starts to stop, every waiting
request returns at once with what is there.

Delivery is at least once. The module keeps its cursor in its own storage,
saves it after it has handled an event, and handles events idempotently.

The nightly maintenance deletes events older than the retention period. A
cursor older than the oldest kept event is answered `410 cursor_expired`, with
`error.details.first_seq`, the oldest `seq` a read can still return. So is a
cursor greater than the last `seq` the log ever issued: `tariboyd.db` was
replaced with an older copy, and the events after that copy are gone. To
recover, a module reconciles its state with the core through the read API (for
example, it removes the data of agents that `GET agents` no longer lists),
then saves and reads on from `first_seq - 1`, or from `0` when the log still
answers it. Neither cursor expires again, even when no event follows.
Tasks treats an [iteration cursor ahead of the log](/docs/architecture/iteration-loop#the-end-of-an-iteration)
as an error to avoid counting finishes twice.

## Hooks

A hook is `POST /hooks/<name>` on the module socket with a JSON body. The
module answers in the operator envelope: `{"ok": true, "result": ...}`. A
non-`2xx` answer is a failure that carries the module's `code: message`. The
core calls a hook only when the manifest declares it.

| Hook | When | Request | Result | Limit | On failure or timeout |
| --- | --- | --- | --- | --- | --- |
| `module.stop` | Before the core stops a running module process | `{"reason"}` | Ignored | 5 s | Logged; the stop goes on |
| `agent.export` | Agent backup | `{"agent"}` | `{"data"}`, any JSON | 60 s | The backup fails |
| `agent.import` | Agent restore, after the core rows are committed and the files unpacked | `{"agent", "old_name", "agent_dir", "data", "legacy_tables", "incarnation"}` | Ignored | 60 s | The restore fails |
| `data.snapshot` | Nightly database backup | `{"dir"}` | Ignored | 5 min | A warning; the core backup stays |
| `maintenance.nightly` | Scheduled or manual cleanup with general retention enabled | `{"retention_days", "cutoff"}` | `deleted` and optional `error` | 5 min per provider | The run records the error and continues |
| `iteration.prepare` | Preparation of an iteration, and the prompt preview (`dry_run`) | `modproto.IterationPrepareRequest` | `modproto.IterationPrepareResponse` | 30 s | The preparation of the iteration fails |
| `mail.tidy` | Before the core counts an agent's open letters to decide whether the letters need an iteration | `{"agent"}` | `{"closed"}` | 10 s | Logged; the check of the letters goes on |
| `agent.remove.check` | Before the core tears down an agent on `remove` or `purge` | `{"agent", "mode"}` | `{"allow", "message"}` | 10 s per provider | Fail-closed: a down or failing provider refuses the removal with `503 module_unavailable` |

### `iteration.prepare` and `mail.tidy`

Only a module shipped with Tariboy may declare either
hook: `iteration.prepare` decides what an agent works on and can keep its
iterations from starting. An operator install that declares one is
`403 permission_denied` naming the hook. Each hook has one provider: a second
module that declares it is refused at install with `409 capability_conflict`
naming the hook and the module that provides it, so no rule merges the
answers of several modules. Disabling or removing a module withdraws its hooks.
Starting with `--modules=off` skips them too. When no module provides a hook, the core
does not call it (`plugins.(*Host).PrepareIteration` and `TidyMail` report it
as not handled); a provider that is not running is an error.

The request of `iteration.prepare`:

| Field | Meaning |
| --- | --- |
| `agent` | The agent whose iteration is prepared. |
| `iteration` | The id of the iteration; absent in a dry run. |
| `at` | The moment of preparation (RFC 3339). |
| `dry_run` | `true` for the prompt preview: no iteration and no letters, and the module changes nothing. |
| `agent_config` | One core `AgentView` snapshot of the agent, loaded by the core before the preparation (in a dry run, the same snapshot a real preparation carries, supplied by the core — the module makes no core call of its own). The provider decides from this snapshot alone and refuses one naming another agent. |
| `letters` | The agent's open letters in render order, at most 500: `id`, `kind`, `from`, `focus_key`, `data`. `focus_key` is the key the core compares with the focus when it selects the letters of the iteration: the letter's `data.task_key` as SQLite's `json_extract` gives it as text (`12` for the number 12), absent for a letter about no task. A module chooses the focus from `focus_key`, not from `data`, so its choice and the core's selection agree. |
| `letters_known` | `false` when the core could not read the letters, and in a dry run. |

The answer:

| Field | Meaning |
| --- | --- |
| `focus` | `{"key", "mode"}`: what the iteration works on. Only the module interprets the key; the mode of an iteration without a focus is `request`. |
| `letters_by_focus` | `true`: the prompt shows only the letters whose focus key equals `focus.key` (an empty key selects the letters about no task). `false`: it shows all. |
| `labels` | `{"task_id", "epic_id"}`, the labels of the iteration's AI lease. |
| `slots` | Prompt texts by slot: `mode`, the text after the mode name in the mode line, and `goal`, the text of the Goal section. |

The core bounds the answer it trusts. It reads at most 16 MiB of a hook's
answer; a larger answer is an error of the hook. The mode name must match `^[a-z][a-z0-9_-]{0,31}$`: an
empty name fails the preparation with `iteration mode is not set`, and a name
of another form fails it with `iteration mode name is invalid` quoting the
name. The prompt preview applies the same check. A well-formed name the core
does not know is written into the mode line with the module's text.

### `agent.remove.check`

Only a module shipped with tariboy may declare `agent.remove.check`; an
operator install that declares it is `403 permission_denied` naming the hook.
Unlike the two single-provider hooks above, every enabled module that
declares it is consulted, in module-name order (the `tasks` module
included), before the core stops the agent or deletes any row. The request is
`{"agent", "mode"}`, where `mode` is `remove` or `purge`; `keep` is never
sent, and a purge of leftovers with no agent row makes no call at all. Every
provider is called, even after one refuses or is down — a refusal never stops
the remaining read-only checks. When all answer, the first refusal by
provider order is the answer, with its `message` (or `removal of agent <name>
refused` when the message is empty). Any provider that is not running or
whose hook call fails makes the whole check fail closed: `503
module_unavailable`, `module <name> is unavailable`, naming that provider and
taking precedence over any refusal. Each provider gets 10 seconds (`AgentRemoveCheckTimeout`).
Tasks refuses a pool member and names each queue and pool.
After all providers allow removal, even when there are none, the core
checks [durable references](#agent-references) before stopping the agent.
The restrictive foreign key in the core backs up this check.

### `module.stop`

After the hook answers or its limit passes, the core sends `SIGTERM` to the
module's process group and `SIGKILL` 5 seconds later. The hook is not sent
after a crash. The reason says what comes next:

| Reason | Sent by |
| --- | --- |
| `handoff` | A daemon stop while the handoff marker exists (`tariboy update`, `tariboy daemon restart`), `tariboy plugin restart`, a version switch, and a restart after failed health checks. The process will start again. |
| `stop` | A plain daemon stop (`tariboy daemon stop`, a Desktop stop), and a module whose activation was refused. |
| `disable` | `tariboy plugin disable` and `tariboy plugin rm`. |

A module that runs work of its own decides from the reason whether to leave it
running for the next process or to end it.

### `agent.export` and `agent.import`

`agent.export` returns the module's data of one agent as `data`. A non-empty,
non-`null` value goes into the archive's `meta.json` under
`modules.<module>`. A provider declaring `current_goal_task_key` in
`agent_fields` must return explicit, non-null data. A missing or null
answer fails the backup.

`agent.import` gets that value as `data`. `agent` is the restored name,
`old_name` the name in the archive, and `agent_dir` the absolute directory of
the restored agent. Only the provider declaring `current_goal_task_key`
receives the new destination `incarnation`. Scripts keeps its existing
request fields. For an archive that contains rows of the module's legacy
tables, `legacy_tables` holds that agent's rows of the module's legacy tables, by table
name. On a restore with `--force`, the module replaces the data it holds for
`agent`.

### `data.snapshot`

`dir` is an absolute, empty directory that the core created with mode `0700`:
`<base-dir>/backups/db/modules/<module>-<UTC time>/`. The module writes a
consistent copy of its data into it.

### `maintenance.nightly`

Any protocol 2 module can declare this hook without an extra permission.
After a successful core backup, module snapshots and iteration pruning,
the core calls enabled providers one at a time in module-name order. It
holds no transaction or writer connection during a call. With `--modules=off`
it skips module cleanup. Failure to list installed modules is a cleanup error.
With modules on, the core also reports unreadable manifests of
enabled modules. An unavailable provider, a failed call or a timeout is a
cleanup error. Each provider gets one attempt per run. The core never retries
a timeout because the module may already have committed.

The request contains only the general `retention_days` and its exact UTC
`cutoff` (RFC 3339 with nanosecond precision). A run with zero general
retention skips the hook even when mail expires. The SDK's
`modkit.MaintenanceNightlyHook` rejects malformed requests, nonpositive
days and missing or zero cutoffs with `400 bad_request` before cleanup.

Return HTTP 200 with a `result.deleted` object of committed row counts,
including zeros. Omit failed categories and put any cleanup errors in the
optional `result.error` string so the core can keep the successful counts.
An empty object is valid. The core rejects the provider's entire result if
the object is missing or null, a category name is empty, or a count is null
or negative.

The core records counts as `module:<provider>:<category>`. The bundled modules
keep three counts without a prefix. Tasks reports `tasks` and
`task_idempotency`, and Assessments reports `assessments`. See
[Nightly backup and data retention](/architecture/state-model#nightly-backup-and-data-retention)
for the deletion rules and run result.

## Legacy table handover

A **legacy table** holds data in `tariboyd.db` that a core module takes
over once. Both GET and POST check the live module token, the manifest's
`legacy_tables` and the core's list for that module in
`store.LegacyModuleTables`. Both lists must name the table. New tables also
require a host-issued bundled identity. A failed ownership check returns
`403 forbidden`. Only Scripts has a grant today, for `scripts`, `script_runs`
and `script_result_outbox`. Tasks has no legacy grant.

`GET handover/{table}` returns rows in `rowid` order after the cursor
`after` (default 0). The row `limit` is 1 to 5000 (default 1000). A bad
parameter returns `400 bad_request`. In an active page
`{"rows": [...], "done": false, "next": N, "more": true|false}`,
`next` is the last returned `rowid`. An empty page keeps the requested
cursor and has `more=false`. Follow `more` even on a short page.

For new tables the host enforces strict reads. It checks the first row
without a lower bound and rejects nonpositive row IDs. Cells must be SQL
NULL or match their declared type (64-bit INTEGER, finite REAL or valid
UTF-8 TEXT, including embedded NUL). Invalid values fail the page before
encoding. The receiver must still check its schema and constraints.

The encoded `rows` array has a **4 MiB target**, including JSON escaping,
brackets and separators. One larger row travels alone so the cursor can
advance. The envelope is extra. Memory use also depends on the largest
row and a possible lookahead row that the host measures and reads again
on the next page. The three Scripts tables retain count-only paging,
their original cursor query and conversion of BLOB values to strings.

Stop writes to the source table for the entire handover. The core reads
the allocation counter and the rows in separate SQL statements.
Set `include_sequence=1` to receive the SQLite `AUTOINCREMENT` counter as
a 64-bit integer in `sequence` on the first unfinished page (`after=0`).
It preserves the last allocated ID even when all rows have been deleted.
A table with no entry in `sqlite_sequence` returns zero. A duplicate,
malformed or unreadable counter fails the request. Use only `next` to
advance the cursor.

The default `include_sequence=0` skips the lookup and omits the field.
Values other than 0 and 1 return `400 bad_request`. Later pages and completed
handovers always omit `sequence`.

Both SDK clients request the counter only for `after=0` and decode
numeric cells as `json.Number`. A non-nil `Sequence` pointing to zero
means the core returned zero. Older cores ignore the option and leave
`Sequence` nil. Scripts uses `modkit.Client.Handover` and `HandoverDone`
to stay compatible with replies that omit the counter or paging fields.

New importers call `modkit.NewStrictHandover(env.Core)` before reading.
It requires the SDK client and uses the same token and Unix transport.
There is no fallback. Both methods require HTTP 200 on the original route,
one `ok=true` envelope and a complete result. They reject duplicate keys,
invalid UTF-8, unpaired surrogate escapes and trailing data. The fields
`rows`, `done`, `next` and `more` must be present and non-null. A nonempty
page must advance. A completed GET or a successful POST must return
`{"rows": [], "done": true, "next": 0, "more": false}` without a counter.
The SDK limits acknowledgements and errors to 64 KiB and omits remote
messages and details from diagnostics.

SQLite can renumber implicit row IDs during `VACUUM`. Use one sequential
pass per table, starting at `after=0`. The core remembers the compaction
generation in memory. A later page returns `409 handover_restarted` if
the generation changed or the daemon forgot the pass on restart. For
strict tables the core also checks that no compaction is active and the
generation stays stable throughout **every** page read, including the
first. Scripts retains its original first-page behavior. Completed tables
return `done` before these checks.

The strict adapter reports `modkit.IsHandoverRestarted` only for a complete
HTTP 409 failure envelope with `ok=false`, code `handover_restarted` and
no result. Discard the partial pass and start again at `after=0`, requesting
the counter again. Bound the number of attempts. Never acknowledge a failed
pass. If the source needs repair, stop the import before any acknowledgement
and discard the unconfirmed copy before starting over.

The `scripts` module rolls back the table's transaction and tries at most
three passes per table at each start. The third refusal fails the import
like any other handover error (see
[Upgrading an installation with agent scripts](#upgrading-an-installation-with-agent-scripts)).

Scripts completes the handover once per table.

1. The module reads the pages, from `after=0` on with each page's `next`,
   until `more` is false. On `409 handover_restarted` it starts again from
   `after=0`, with nothing of the refused pass kept.
2. The module writes the rows of every page and its own mark that the table
   was taken over, in one transaction. It holds one page in memory at a time.
3. The module calls `POST handover/{table}/done`. The core records the table in
   `module_handover`.

After that, `GET handover/{table}` returns
`{"rows": [], "done": true, "next": 0, "more": false}`. A failure before
the commit of step 2 leaves nothing of the table imported, and the next start
reads it again from the first page. A failure between steps 2 and 3 is safe:
at the next start the module sees its mark and only repeats step 3, which is
idempotent.

After handover the core no longer reads, shows, runs or backs up legacy script rows. It
deletes an agent's rows when the agent is removed with `remove` or `purge`
and keeps them with `keep`. The tables stay in `tariboyd.db`.

## Agent programs

`agent_bins` names client programs that agents run. Only a core module may
declare it: `<runtime-dir>/bin` comes before the rest of `PATH` for agents and
the daemon, so a program there takes the place of any program of that name.
While the module is running, the core links `<runtime-dir>/bin/<name>` to
`<base-dir>/plugins/<module>/<version>/<exec>`. That directory is on the
`PATH` of agent processes of a packaged daemon. A link is refused when the name
is a core command or a program another module links. The core removes the link
when the module is disabled, removed or stopped. The link stays while a module
restarts after a crash and through a daemon restart or update handoff. When
the daemon starts, before any module serves, it keeps the link of a module that
is installed and enabled, pointed at the file of its active version, so an
agent's call gets `503 module_unavailable` until the module serves; it
removes every other module link: of a module that is removed or disabled, and
every module link when the daemon runs with `--modules=off`.

A bundled module's install copies each `agent_bins` file from beside the
module executable into the version directory.

## Agent data and removal

`agent_data` lets the core report a module's data without calling the module.
`tariboy agent rm` lists the `agent_data` names of the installed and enabled
modules after the core's entries, in module-name order: under `deleted` for
`remove` and `--purge`, under `kept` for `keep`. The module itself deletes its
rows when it reads the `agent.removed` event of a `remove` or `purge`, and
keeps them for `keep`.

The `tasks` manifest declares `task_agent_goals` once. It appears after
the core entries when Tasks is installed and enabled. Tasks processes the
removal through its event reader. The core keeps no copy of that table.
Before teardown, [agent removal checks](#agentremovecheck) and
[durable references](#agent-references) protect pool members.

## Operating modules

### Install, enable, disable and remove

| Command | Effect |
| --- | --- |
| `tariboy plugin install DIR` | Installs and starts an external module from a directory with `plugin.json` and its executable |
| `tariboy plugin disable NAME` | Stops the module with reason `disable`, keeps its data and state, writes the marker `<base-dir>/plugins/<name>/disabled` |
| `tariboy plugin enable NAME` | Removes the marker and starts the module |
| `tariboy plugin restart NAME` | Stops with reason `handoff` and starts again |
| `tariboy plugin rm NAME` | Stops with reason `disable`, then deletes `<base-dir>/plugins/<name>/`, its working directory and database included, and drops the module's mail addresses and AI limits in the core |

The enabled state is stored in the database and survives a daemon restart. The
`disabled` marker mirrors it for tools without database access; a daemon
start with modules on rewrites the marker to match the database.

Stopping a module normally allows up to 15 seconds for the hook and
process shutdown. Tasks, Assessments and Stores each drain their own accepted tool
requests before stopping.

Removing a core module writes a tombstone in `plugin_tombstones`, so the next
daemon start does not install it again, and an operator install of that name
is `409 name_reserved`. `tariboy plugin enable NAME` installs it again from the
executable beside the daemon and clears the tombstone. Use `plugin disable` to
keep a module's data: `plugin rm` deletes it.

`plugin disable` keeps the module's AI limits in the core, and the AI proxy
goes on refusing the requests under them; nothing updates them while the
module is off, and nobody reacts to the refusals. `plugin rm` drops them.

**Removing Stores deletes the catalog, managed clones and import previews.**
Use `tariboy plugin disable stores` to preserve the workdir and
`tariboy plugin enable stores` to reopen it. To delete the workdir, disable
Stores first, then run `tariboy plugin rm stores`. While the supervisor is
active, removal requires `--force`. Enabling after removal creates an empty
catalog. External local directories and published images survive either
action. Core directory builds still work.

**Removing Assessments deletes its private database.** Use
`tariboy plugin disable assessments` to preserve history. While the
supervisor is active, removal requires `--force`. The host still checks
the installation, waits for accepted calls and process exit, and requires
a free SDK lock. If removal is interrupted, fix the reported problem and
repeat the removal. Re-enabling after removal starts with empty history.

**Removing Tasks deletes its private database.** Use
`tariboy plugin disable tasks` to preserve tasks, Goal choices, queue
secrets, mail registrations, limits and pool references. Disabling
interrupts active workflow scripts. To remove an installation deliberately,
run `tariboy plugin rm tasks`. While the supervisor is active,
including during startup and restart attempts, removal requires `--force`.
The flag still requires a successful drain, process exit and a free SDK lock.

1. The host verifies the installation, stops the process and records the
   disabled installation and a removal marker together. While both exist,
   startup and enable cannot restart it. If removal fails, correct the
   reported problem and repeat the explicit removal command. If the
   process has stopped but the disabled state could not be recorded,
   the enabled provider still answers `503 module_unavailable`.
2. Only after confirming that the installation directory is gone does
   the host delete the installation record, references and reference
   version together. The marker stays. An absent record or a startup
   failure alone never authorizes removal.
3. After that commit the host drops queue addresses, the cursor and limits.
   Pending queue letters become dead with reason `module_removed`. A
   cleanup failure blocks reinstallation. A retry or daemon start can
   complete this cleanup without touching files.

`tariboy plugin enable tasks` after successful removal installs a fresh
module from the bundled pair and clears the marker. It cannot restore
deleted tasks.

### Core modules at daemon start

At each start, unless modules are off, the daemon:

1. moves packages of the legacy layout into their version directory and
   rewrites each `disabled` marker to match the database;
2. installs the plugins shipped beside the daemon executable, in the directory
   of the real file after symlinks are resolved, so a daemon started through
   the `~/.local/bin/tariboyd` link finds the release directory. Ordinary
   discovery considers regular, executable files named `tariboy-module-*`
   outside the separately selected providers. For each ordinary module it runs
   `<file> manifest`, with 2 seconds to print a manifest of at most 1 MiB and
   the provider keys removed from the environment, and validates the manifest
   as a core module's. A file that fails is logged and skipped;
3. starts every enabled plugin and module that is installed and not running
   yet.

The host selects [Tasks](#supervised-tasks-startup),
[Assessments](#the-assessments-module), [Stores](#the-stores-module),
[Compose](#the-compose-module) and [Telegram](#telegram-commands) before
agent reattachment and excludes their names and files from ordinary discovery. A bundled
install changes nothing when the active version already holds the same
`plugin.json`, executable and agent programs, byte for byte, as the files
beside the daemon. A new version, after an update, is installed and started
as the first life of that daemon; the version it replaces does not start.
Different files under a version that is already installed are refused,
because an installed version directory never changes: the daemon logs
`already exists with different bytes`, and the installed version normally
starts. Tasks, Assessments, Stores, Compose and Telegram each refuse to launch if their installed
files differ from their siblings. A name with a tombstone is skipped. A disabled
record stays disabled across daemon starts, including Telegram. The new
files are installed but nothing starts. A core module whose capability an operator-installed plugin
already declares is skipped with `capability_conflict` in the daemon log. A
core module that requires another core module is installed once that one is.

**Running a rebuilt core module of the same version.** A developer who
rebuilds a core module, for example `tariboy-module-scripts`, without
changing the version gets `already exists with different bytes` at the next
start, and the old build normally keeps running. Tasks, Assessments, Stores, Compose and Telegram
stay unavailable on a mismatch. Test a rebuild in a fresh, isolated
installation.
To run a new Scripts build on an isolated development daemon (never on the
live one):

1. Stop the daemon.
2. Delete the version directory `<base-dir>/plugins/scripts/<version>/`, and
   nothing else. The module's data in `<base-dir>/plugins/scripts/workdir/`
   and its logs in `<base-dir>/plugins/scripts/logs/` stay.
3. Start the daemon. With the version directory gone, the bundled install no
   longer finds an installed copy to compare with: it installs the new files
   under the same version and starts the module once, with its data as it
   was. A disabled module gets the new files and stays disabled.

A release does not need this: it changes the version, and the new version is
installed beside the old one.

### Leftover processes from an earlier daemon

A daemon that was killed leaves its plugin and module processes running,
because they run in their own sessions. Before it starts a plugin or module,
the daemon checks whether a process still listens on its socket. It stops that
process only when it can prove the process is this plugin's own: the process
has the daemon's user id, the daemon did not start it, and its executable or
working directory (on macOS, also the script argument of an interpreted
plugin) lies inside `<base-dir>/plugins/<name>/`. Such a process gets
`SIGTERM`, and `SIGKILL` 5 seconds later if it still verifies. A process that
does not verify is left alone with a warning in the daemon log. With modules
off, nothing is stopped. A `modkit` module also refuses to start while another
instance holds its working directory lock.

### Crash and restart

While a module is down between two starts, its operator commands, raw routes
and agent routes answer `503 module_unavailable`; the rest of the daemon works.
The core does not touch the module's child processes. A module that starts
after a pause first catches up on the event log.

### Daemon stop, restart and update

A daemon stop stops all modules in parallel: each gets `module.stop` and then
`SIGTERM`. `tariboy daemon stop`, `tariboy daemon restart`, `tariboy update`
and the Desktop app therefore wait up to 15 seconds for the daemon to exit
before they kill it. `tariboy daemon restart` and `tariboy update` leave the
handoff marker, so modules get `handoff`; a plain stop gives `stop`.

### Core-only mode

`tariboyd --modules=off`, or `TARIBOY_MODULES=off` in the daemon's
environment, runs the core alone. Any other value of either is a start-up
error; the flag wins over the variable. With modules off:

- no plugin or module process starts, protocol 1 plugins
  included, and no bundled plugin is installed;
- installed versions and enabled states do not change. `plugin enable` and
  `plugin install` record their change but start nothing;
- the gateway and module API are mounted with no active module. Tasks,
  workflow, Scripts, assessment, metrics, Store and image transfer routes
  return 404. Image builds with `--path` and published images remain available.
  Authorized module tools return 503. Agents run ordinary iterations with
  mail and no Goal provider.
  Existing pool holds, registered addresses and AI limits remain in the core.
- the event log is still written, and a module reads what it missed at its next
  start;
- the runtime `bin` directory has no `ttasks` or `tscripts` link. A global
  installation can still put the clients on `PATH`.
- an agent backup fails with `module_unavailable` when an installed module
  declares the `agent.export` hook (see [Backup and restore](#backup-and-restore)).

The CLI reads module commands from installed manifests even when the
daemon is down. `TARIBOY_MODULES=off` in the CLI environment skips dynamic
discovery. Static help for Tasks, workflows, assessments, metrics and Stores
stays available. `tariboy tasks …`
uses the same client as `ttasks` in operator mode.

For a fresh core-only installation, build into an empty directory with
`core_bin=$(mktemp -d)` then `make BINDIR="$core_bin" build-core`.
This produces `tariboyd`, `tariboy`,
`tariboy-shim` and `tariboy-mail`. Reusing an output directory can leave
modules beside the daemon.

### Backup and restore

Choose a fresh output path to keep an earlier backup. The command truncates
an existing output file before building the archive and removes the file
if the build or close fails.

| Case | Behavior |
| --- | --- |
| Backup of a missing agent, or a source whose incarnation or Goal configuration revision changes during the build | `400 backup_failed`. Retry with an existing, stable source |
| Backup; no installed module declares `agent.export` | The archive has no `modules` section |
| Backup; a module that declares `agent.export` is enabled and running | Its `data` goes into `meta.json` under `modules.<module>` |
| Backup; that module is disabled, not running, or held off by `--modules=off` | `409 module_unavailable`, naming the module and its state; no archive is left. Enable or remove the module, then back up again |
| Backup; the hook fails | `400 backup_failed`, naming the module |
| Restore; the archive has a module section or legacy table rows, and that module is installed, enabled, running and declares `agent.import` | The core restores its rows and files, then calls `agent.import` |
| Restore; that module is missing, disabled, down or held off by `--modules=off` | The restore succeeds without that data. The answer names the module once in `skipped_modules` |
| Restore; `agent.import` fails | `400 restore_failed`: the agent itself was restored, the message names the module and asks to restore again with `--force` once the module works |

The nightly maintenance run asks each enabled module that declares
`data.snapshot` for a copy after the core database copy. A module that fails
or does not run is a warning in the daemon log, and its partial directory is
removed. The newest configured number of copies is kept per module. See
[Nightly backup](/docs/architecture/state-model#nightly-backup-and-data-retention).
The core copy and the module copies are taken at different moments.

### Upgrading an installation with agent scripts

An installation whose `tariboyd.db` still holds rows of the legacy script
tables that no module has taken over is upgraded at the first start of a
version with the `scripts` module:

1. The daemon installs and starts the bundled `scripts` module.
2. The module takes the three script tables over through the
   [handover](#legacy-table-handover). Script ids, run ids and result
   idempotency keys (`script-result:<run id>`) keep their values, so a result
   letter that the earlier daemon already sent is not sent again.
3. A run that the earlier daemon left running through a `tariboy update` or
   `tariboy daemon restart` handoff is adopted from its state file, and its
   result is published once.
4. The core's own `tscripts` link in `<runtime-dir>/bin` is removed, and the
   module links its copy.

Until the module has started once, scripts do not run; `tariboy plugin ls`
shows its state. An earlier daemon version started after the handover does
not see scripts or runs created since.

A legacy run whose script is no longer in the `scripts` table is skipped; the
plugin log has a warning `legacy script run skipped: its script is missing`
with the run id and the script id, and the import goes on.

When the import fails, for example because a row cannot be converted or the
module's database cannot be written:

- Nothing of the failing table is written to the module's database, and the
  core keeps its rows; tables imported before it stay imported.
- The module's start fails and the process exits. The core starts it again
  after a pause that doubles up to 30 seconds, and each start tries the import
  again. `tariboy plugin ls` shows `scripts` as `unhealthy` with
  `process exited` between the starts and `running` while a start tries.
- Agent and operator script routes answer `503 module_unavailable`
  (`scripts are not available` while a start tries).
- The plugin log `<base-dir>/plugins/scripts/logs/plugin.log`
  (`tariboy plugin logs scripts`) names the table and the row, for example
  `module: import script_runs: row 12: ...`.

Correct the cause the log names, then run `tariboy plugin restart scripts` to
try again without waiting for the pause. To run the daemon without scripts in
the meantime, run `tariboy plugin disable scripts`; the rows stay in
`tariboyd.db` and are imported at the module's next start.

## Current limitations

- Modules have no frontend of their own. The Desktop UI is one bundle and the
  manifest's `ui` section is ignored. The **Scripts** tab calls the same HTTP
  routes, which answer `404` on a host where the module is not active
  (disabled, removed or modules off) and `503` while it crashed or restarts.
- The Tasks UI shares the Desktop bundle and requires a running Tasks
  provider. Task metrics and task-bearing assessment writes need its
  [service routes](#service-routes). Server metrics can return core results
  alone if Tasks is unavailable. The Metrics UI requires Assessments.
  Usage can show keys without titles. Compose and onboarding use Stores
  for catalog operations. Telegram uses the private module API.
- The module API has the routes, permissions, hooks and event types listed on
  this page and no others.
- A module is not isolated: it runs under the daemon's account, so the
  permissions are a contract, not a sandbox. For that reason an external module
  cannot hold `agents.runtime`, `runtime.environment`, `agents.fields`, `agents.references`,
  `mail.send_as`, `mail.read`, `audit.redelivery`,
  `ai.limits`, `ai.usage`, `iterations.images`, `images.latest`, `images.portable`, `modules.call:<module>`,
  `iteration.focus`, `operations.write`, `compose.callbacks`, `telegram.callbacks`, `stores.callbacks` or
  `stores.workflows.read`, send as a
  `system:<component>` sender, ship agent programs (`agent_bins`), declare
  `agent_fields`, declare the hooks `iteration.prepare`, `mail.tidy` or
  `agent.remove.check`, or read the events `iteration.finished` (which
  carries the focus key of every agent's iterations), `agent.config_changed`
  or the reserved `customer.renamed`.
- The delivery cursor is kept per module, not per address. An upgrade that
  drops an address scheme does not remove the module's addresses of that
  scheme; only `plugin rm` and the module's own address calls do. If address cleanup fails, the addresses may still accept
  letters until cleanup completes. Tasks requires the
  [removal evidence](#install-enable-disable-and-remove) above.
- `requires.modules` is checked by name at install only; the core does not
  order the start of dependent modules.
- `internal/modkit` is not a public SDK.

## Related reference

- [Plugins](/docs/plugins) — protocol 1 plugins and the plugin host.
- [scripts](/docs/plugins/built-in/scripts) — the core module `scripts`.
- [State model](/docs/architecture/state-model#modules) — the module tables and
  the module database.
- [Security and controls](/docs/security-controls#modules) — the module trust
  boundary.
- [Development](/docs/development#modules) — building and testing modules.
