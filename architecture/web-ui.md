---
title: Desktop web UI
description: React and xterm.js provide the Desktop control surface while host-local daemons remain API and WebSocket services.
sidebar:
  label: Web UI
  icon: monitor
---

The main UI is a React single-page application under `ui/src`, loaded by the
Tauri host in `desktop/src-tauri`. It talks to a selected local or remote
`tariboyd` over HTTP and WebSocket. Daemons expose API/WS only and do not
embed or serve the Desktop UI.

`npm run build:desktop` writes the SPA to ignored `desktop/dist`. `make desktop`
always rebuilds it before Tauri packaging, so this output must never be staged.
The separate store UI builds from `ui/store` into committed
`internal/storeui/dist` and is served only by
[`tariboy-store`](/docs/binaries/store).

`npm run build:android` builds the same SPA for the Android app with
`VITE_TARIBOY_SHELL=android`. In that mode `isDesktop()` is false, so servers
use the browser registry (`localStorage` metadata, `sessionStorage` tokens) and
no native command is called. The implicit same-origin "This daemon (local)"
host is absent, the router is `HashRouter`, the daemon banner is hidden, an
empty start screen offers **Add server**, and the server dialog accepts
`https://` or plain `http://` to a loopback port only. A web link navigates the
WebView, and the Android host's navigation guard cancels that without waiting
for the system browser. A background task opens the browser, so the navigation
callback does not block the Android UI thread. If the browser cannot open the
link, the current screen stays in place and the host logs a fixed message
without the URL or error details. The app shows no failure message for this
native attempt (see [Security and controls](/docs/security-controls)). See
[Remote hosts](/docs/remote-hosts#android-app).

Linux native UI verification uses `make desktop-e2e`: Playwright specs speak a
small W3C WebDriver client through `tauri-driver` to a real debug Tauri/WebKit
executable. The harness uses fresh owner-only daemon and Desktop state, rejects
the live listener, and owns all driver/display cleanup. This complements the
fast browser fixtures; it does not replace them and does not build Linux package
artifacts.

Tauri creates one visible main window and opens the SPA directly. Daemon
adoption/start and saved-host reconnect continue independently in the
background, so their existing status banners may be visible during startup.
Dock reopen and the menu-bar Open action raise the same main window.

Application settings live at `/app-settings` and remain available without a
daemon connection; **Settings → Application** opens them. Desktop update
checks use the native application host and never target the selected local or
remote daemon. The settings screen, update status, and ready banner use
English labels. Automatic
download is enabled by default, persists in WebView localStorage, runs on
startup and then every six hours while enabled, and never installs automatically. A verified package stays
only in Rust process memory, so quitting Desktop discards it. When one is ready,
the route-independent banner below the titlebar requires an explicit install
action and reports installation failures for retry.

There is no interface mode. Every user gets the same agent workspace, and it
uses progressive disclosure: the everyday views are tabs, and the rarer views
are one step away. The agent header's **⋯ → Diagnostics** opens the existing
diagnostic views, including **Mailbox**. **Settings → Advanced → Other views**
keeps its links to the same routes. The terminal hotkeys are behind **Keys**, and the
header's rarer actions are in its `⋯` menu. A value that an older release
stored under `app:ui-mode:v1` is ignored.

The **New agent** dialog shows five fields in this order: **Run on** (only when
the workspace has more than one host), **Folder**, **Image**, **Coding tool**,
and **Name**. One **Advanced** disclosure holds every other field. The dialog
and the first-run card on the home screen (see [First run](#first-run)) are one
component, `ui/src/pages/terminals/create-agent/NewAgentForm.tsx`, driven by
`useCreateAgentForm`. Ordinary creation starts with the documented defaults and
submits one complete create request; the daemon writes one complete stopped
agent row. A new agent opens on its **Terminal** tab.

- **Folder** is the agent's working directory on the selected host, with path
  autocomplete. It is required. **Advanced → Folder → Use a managed folder**
  clears it and sends an empty `cwd`, so the daemon makes a managed workdir.
- **Image** lists one row per image name, with the newest built tag selected.
  Each row shows the name, the newest `image_version`, and the source when the
  daemon knows it. Typing filters by name. `basic` is first and selected by
  default, the other names follow in A–Z order, and `bare` is last as **Plain
  terminal (bare)**. **Advanced → Image → version** picks another tag. When the
  host has no built image except `bare`, the host's checklist rows are shown
  above the field. When the list is closed and the selected image has a
  `ROLE.md`, a fragment of it is shown under the field. The fragment is the
  first paragraph that is not a heading, else the first list item, as plain
  text in two lines at most. The field's `aria-describedby` names it. If the
  file has more blocks or the fragment does not fit, **Show role** opens the
  full text as Markdown in a box of 240px at most, with its own scroll, and
  **Hide role** closes it. A new image closes it. The fragment comes from the
  manifest that the form already loads, so it adds no request. The form shows
  nothing for `bare`, for an image without `ROLE.md`, while the manifest
  loads, and when the manifest fails.
- **Coding tool** is a radio group from the host's harness detection
  (`GET /api/onboarding`), labeled with the harness ID, for example **Claude
  Code · claude**. `stub` is never offered. The form selects the image's
  default harness when it is found on the host, else the first found tool in
  the order Claude Code, Codex, OpenCode, Cursor. When the image declares no
  harness, the request carries that detected harness instead of an empty value.
  A tool that is not found stays selectable, shows its install hint, and blocks
  **Start agent**. A daemon without the onboarding route shows all four tools
  without found marks and blocks nothing. The field is hidden for a bare image.
- **Name** is suggested as `<folder basename>-<image name>`, or `<image name>`
  for a managed folder, made unique against the host's agents with `-2`, `-3`,
  and so on. The suggestion follows the folder and the image until you type a
  name.

**Advanced** has these groups: **Identity** (alias, team, color, notes),
**Image** (version, plugins), **Folder** (managed folder, environment),
**Coding tool** (**Headless (no terminal)**, off by default), **Autopilot**
(interval, soft and hard timeouts, timeout and error policies, idle limit, AI
inactivity timeout, message batch and queue limits, standing prompt), and
**Tasks** (the Goal settings), then **Create without starting**. Environment is
a string-valued JSON object, schema-v1 plugins remain editable, and schema-v2
plugins are image-owned and read-only. Bare images are always interactive.
There is no separate loop switch: **Create without starting** decides whether
the new agent starts, and the footer button reads **Start agent** or **Create
agent**. Interactive starts on for every new agent and selecting an image does
not change it; the manifest's `harness.interactive` is not applied. Clone mode
copies the source agent's value.

Ordinary creation defaults the soft iteration timeout to 7,200 seconds (2
hours) and the hard timeout to 10,800 seconds (3 hours). Clone mode continues
to copy both timeout values from the source agent.

Agent creation, clone, and the agent's **Settings** carry the per-agent Goal
settings: an enabled-by-default switch, a positive whole-second customer-wait
timeout (300 by default), and a positive Goal delivery cooldown (60 seconds by
default). Settings shows the daemon-selected goal key read-only. While the
agent works, the header sentence names that key. A question-mark action in the
Settings **Advanced → Goal** section explains the sticky selection and
release rules.
The former server-global policy screen is not part of Settings.

Right-clicking any grouped or individual sidebar agent exposes **Clone**.
Clone loads the source inspect projection from that agent's explicit host,
suggests a free name, and prefills every persisted agent-row configuration
field, including raw configured CWD and message limits. Clone mode uses the
same layout with **Advanced** open, so every copied field is visible. It does
not copy secrets, history, runtime evidence, messages, subscriptions, scripts,
workdir contents, retention, or budgets. The target host
and image remain editable, and every follow-up request stays pinned to that
explicit target. Older daemons that do not expose the complete clone projection
must be updated. Starting the agent remains a separate retryable lifecycle
request after creation.

The daemon rejects a folder that does not exist with `bad_cwd`, so a typo never
creates a stray directory. 300 ms after you stop typing, the form lists the
parent folder on the selected host with `GET /api/fs/list`. If the last part of
the path is not in that listing, the field shows **This folder does not exist.
Create it**. The link makes the create request send `create_cwd: true`, and the
daemon makes the directory and its parents (mode `0755`, owned by the daemon
user) before it validates the path. A path that exists as a file still fails.
If the parent cannot be listed, the form shows no link. A clone always starts
without `create_cwd`.

While **Start agent** is disabled, the footer names the first unmet condition
next to it: the source configuration, the target host's image list, an
unselected or unbuilt image, the starter image that the daemon still makes, the
image manifest still loading, an empty folder, or a coding tool that is not
installed on the host. A failed manifest load stays visible until the host or
image changes, and **Retry image** loads it again. While the daemon still
connects the catalog or builds `basic`, only `basic` waits: the image list shows
it with the waiting reason, and **Plain terminal (bare)** starts at once.

Model and effort are shown as one line under the coding tool, for example
**Model: opus · Effort: medium**. **change** opens the two fields. They are
editable preset fields: they start from explicit runtime defaults for schema-v2
images and accept arbitrary values. Their suggestions come in two labeled
groups. **From harness** holds the catalog the selected host returns from
`GET /api/harnesses/{type}/models` (see
[Harness model catalog](/docs/architecture#harness-model-catalog)); it shows a
loading note, the host's error, or a note that an older daemon does not list
models instead of failing. When the chosen model carries its own efforts
(Codex), the effort field offers those, otherwise the harness-wide list.
**Saved** holds the values the operator entered earlier for that harness, the
current value, and the image default, minus anything already listed under the
harness. Schema-v1 image defaults remain readable for compatibility. Successful
creates and successful Settings Model saves remember the model and effort
in the Desktop WebView by harness; failed ones do not add values. Neither group
validates a value: an unsupported model still fails at the harness.

## Shell and sidebar

The titlebar has the sidebar toggle, the product name, the workspace dropdown
when there are two or more [host workspaces](#host-workspaces), one search
field, the **?** (Help) menu, and the theme toggle. It has no settings gear and
no view switch. The content island shows only the open object's own tabs: there
is no server bar above it.

The search field filters the agent list in the sidebar as you type. It also
opens a result list with matching agents and matching tasks of every host in
the workspace. Tasks match by key or title, open or closed: the lookup sends
`GET /api/tasks?text=…&status_view=all&limit=8` to each host 250 ms after the
last key. A host that fails adds no results and shows no error. **Enter** opens
the first result. ⌘K or Ctrl+K focuses the field. On a compact screen the
field is at the top of the navigation drawer instead.

The sidebar has seven items:

| Item | Opens |
| --- | --- |
| **Home** | `/` (see [Home](#home)) |
| **Tasks** | `/tasks` |
| **Inbox** | `/inbox` |
| **Agents** | nothing: it opens and closes the agent list in place |
| **Library** | `/library/images`, with **Images**, **Workflows**, and **Sources** tabs |
| **Metrics** | `/metrics` (see [Metrics](#metrics)) |
| **Settings** | `/settings/hosts`, the first of the Settings pages |

Home, Tasks, and Inbox stay above Agents in visual and keyboard order.
Only the agent list scrolls. Library, Metrics, Settings, and the hosts line
stay at the bottom. Metrics has no count.

Settings has one flat list of seven pages. There is no index page:

| Page | Route | Content |
| --- | --- | --- |
| **Hosts** | `/settings/hosts` | the local and SSH hosts: **Add host**, **Edit**, **Remove**, **Update**, **Update all (N)** when hosts are behind, and the host workspaces |
| **Teams** | `/settings/teams` | create, edit, import, and export teams; `?team=<name>` opens one team |
| **Usage & budgets** | `/settings/usage` | the AI usage of the host and its budgets, as two sections |
| **Agent defaults** | `/settings/agent-defaults` | the Global Agent Shell Script, the Codex card, and Backup & data retention |
| **Integrations** | `/settings/integrations/:plugin?` | an **Installed plugins** tab and one tab for each plugin with settings, such as Telegram |
| **Maintenance** | `/settings/maintenance` | **Backup and restore**, the **Operations log**, and the **Support bundle**; an operation opens at `/settings/maintenance/operations/:id` |
| **Application** | `/app-settings` | the application settings; the list shows this page last, as a link |

Hosts reads the host registry of the app, so it opens when the selected host
does not answer. Every other page reads one host. The route host boundary
wraps its body, not the Settings list, so the list and Hosts stay usable when
a host is unreachable.

The Library has these routes:

| Route | Page |
| --- | --- |
| `/library` | redirects to `/library/images` |
| `/library/images` | the Images tab |
| `/library/images/:name` | the newest tag of the image, with its Versions |
| `/library/images/:name/:tag/*` | that tag: Overview, `template`, `skills`, `files` |
| `/library/workflows` | the Workflows tab |
| `/library/workflows/:name/:tag` | one workflow image, with its Versions |
| `/library/sources` | the Sources tab: one card per Store |
| `/library/sources/:name` | the card of one Store |

**Tasks** shows the number of tasks that need you, and **Inbox** shows the
number of your open letters. A task needs you when its `waiting_on` is
`customer` and it is not in its workflow's initial status
(`workflow_initial`), or when its `waiting_on` is `pause` (`needsYouTask` in
`ui/src/lib/needsYou.ts`). A task that waits on a script, or that is in the
initial customer status (for example `backlog`), never counts. The **Tasks**
count is the number of distinct task keys on the hosts that answered: a task
counts when `needsYouTask` selects it or when it has an open `task.question`
letter, and it counts once. One read serves the
two counts, Home, Inbox, and the agent states below: it reads each workspace host's active task list,
`GET /api/mail/unread`, and the Inbox box at the sidebar's poll interval (3
seconds, or 15 seconds while the agent state socket is live). A host that does
not answer adds nothing. When no host answers, the counts are hidden.

The agent list under **Agents** is open by default; the WebView remembers it in
`terminals:sidebar-agents:v1`. It starts with a **New agent** button and the
pinned agents. A row's context menu pins and unpins it, and the WebView
remembers the pinned set in `terminals:sidebar-pinned:v1`. A pinned agent
shows only in the pinned block. Then each host lists its expandable **Teams**
and its **Individual agents**. With one host in the workspace the list has no
host heading. With two or more, each host has a heading with its
reachability, an **Update** action when it runs an older daemon, and a `⋯`
menu. The menu has **Host settings**, which opens
`/settings/agent-defaults?host=<id>`, and **Maintenance**, which opens
`/settings/maintenance?host=<id>` with backups and the operations log. A
registered host also has **Edit host** and **Remove host**; the local daemon
has none. A host heading opens `/tasks?host=<id>`.

An agent row shows the agent's derived state (see
[Agent state](#agent-state)). The dot shows only whether the agent runs:
green while it runs, gray when it does not run, and red on error. The `needs
you` state does not change the dot. On the right, the row shows one pill: `needs you · n` in the accent color,
`working · 12 min` with a clock that moves each minute (or
`working · waiting for agent command` when the state has that reason), `error` in the danger
color with the reason in its tooltip, or a muted `off`. An idle row shows no
pill. The row has no other state, budget, or unread-letter badge; an open
question is in **Inbox** and its task is in **Tasks**.

The foot of the sidebar is one line about the workspace's hosts: **Local ·
ready**, **2 hosts · ready**, or **2 hosts · 1 unreachable**, with a dot when
a host can be updated. The line opens Settings → Hosts, which holds **Add
host**, **Update all (N)**, and the host workspaces. **Update all** asks you to
confirm the named hosts first. Then it runs the same host update on each of
them in turn. If a host fails, the page error line names it, and the other
hosts are still updated.

Host headings, team headings, and agent rows are themselves
pointer- and keyboard-accessible drag surfaces; no separate drag handle is
rendered. A drop reorders only like siblings, so it never changes team
membership. The daemon stores each host's team and agent order in the
versioned `sidebar_order_v1` value under `daemon_config`; missing or newly
created names retain their current stable order. The Desktop WebView stores
the cross-host order, including the implicit local host, in
`terminals:server-order:v1`. Failed daemon writes restore the previous order
and report the failure. Settings → Teams owns team creation and editing: arbitrary custom
members, per-member runtime fields, rename/lead and membership controls,
compose clipboard transfer, and portable archive
import/export. All requests retain the active explicit host, including raw
archive uploads and downloads.

## Routes and host scope

`/tasks`, `/inbox`, `/activity`, `/metrics`, `/metrics/compare`, the Library
pages, and the Settings pages other than Hosts show one host. They take an optional
`?host=<id>` (`local` is the local daemon). Without it, the page shows the
remembered active host while the current workspace holds it, otherwise the
first host of the workspace in sidebar order (`useWorkspaceRoute`). In an
empty workspace such a page shows the workspace's empty state instead; Settings
stays open so the workspace can be filled. A `?host=` that names another host selects it through
the route host boundary, which shows **Connecting to host…** or **Host
unavailable.** while it does. With two or more hosts in the workspace, the
page has a host selector, and a pick replaces `?host=`. In Tasks and Library,
the selector comes first in the top content row, before filters or tabs.
Tasks without `?host=` in such a workspace shows every host instead (see
"Tasks across hosts").
Both use `HostScopeSelect`, labeled **Host**, with a 28 px height,
16 px left padding, and 6 px between controls. Settings → Hosts and
Settings → Application have no selector. With one
host nothing about hosts is shown, and links that the UI builds carry
`?host=` only with two or more hosts. A desktop notification always names its
host.

The old URLs redirect, and keep the rest of their query:

| Old URL | New URL |
| --- | --- |
| `/servers/:hostId/mail` | `/inbox?host=:hostId` |
| `/servers/:hostId/tasks` | `/tasks?host=:hostId` |
| `/servers/:hostId/activity` | `/activity?host=:hostId` |
| `/servers/:hostId/images/*` | `/library/images/*?host=:hostId` |
| `/servers/:hostId/workflows/*` | `/library/workflows/*?host=:hostId` |
| `/servers/:hostId/stores/*` | `/library/sources/*?host=:hostId` |
| `/servers/:hostId/settings/*` | the `/settings/*` page in the next table, with `?host=:hostId` |
| `/` or `/agents/…` with `?view=all` | `/tasks` |

`legacyServerRedirect` in `ui/src/lib/navRoutes.ts` computes each target. A
Library redirect copies the rest of the path unchanged, so an old tag list
(`/servers/:hostId/images/:name`) opens the image page with its Versions.
`/images/*` redirects to `/library/images/*`.

`legacySettingsPath` maps an old Settings path to its page. It serves both
`/servers/:hostId/settings/*` and the older bare `/settings/*` paths, which
add no `?host=`:

| Old Settings path | Page |
| --- | --- |
| (none), the old General page | `/settings/agent-defaults` |
| `hosts`, `advanced/daemons`, `cli`, `appearance`, `advanced` | `/settings/hosts` |
| `advanced/groups` | `/settings/teams` |
| `advanced/usage`, `advanced/budgets` | `/settings/usage` |
| `operations`, `advanced/ops` | `/settings/maintenance` |
| `operations/:id` | `/settings/maintenance/operations/:id` |
| `advanced/plugins` | `/settings/integrations` |
| `integrations/:plugin` | `/settings/integrations/:plugin` |
| any other path | `/settings/hosts` |

`/hosts` and `/daemons` open `/settings/hosts`, `/groups` opens
`/settings/teams`, `/usage` and `/budgets` open `/settings/usage`, `/plugins`
opens `/settings/integrations`, and `/ops` opens `/settings/maintenance`.

Links inside the Library carry no `?host=`, because the route host is the
active host while a Library page is open. The image links of an agent's
**Settings** carry `?host=` when two or more hosts are registered.

## Home

Home is the first screen of a workspace that has agents. It shows what needs
the operator now and whether the agents are in order. The user is the operator
who runs AI agents on one or more hosts. The task is to open the application,
find the task or the letter that waits for an answer, see which agents run now
and how the day goes, then go to the right place. Success: the operator
understands in 5 seconds where an action is needed. At 1280 px all four
sections (Needs you, Running now, Today, Recent) are visible on the first
screen, and Needs you shows the most urgent items first, not every item. The
goal is also recorded in `ui/src/mockups/home/Home.stories.tsx`.

`/` is Home when the workspace has at least one agent
(`ui/src/pages/home/HomePage.tsx`, loaded on first open). It has a **New
agent** button and four sections:

- **Needs you (N)**: the tasks that need you on every workspace host, newest
  first, then your open letters. Home shows the 7 most urgent rows, with
  **Show all (N)** under them. The link opens Inbox when every row is a letter
  and Tasks otherwise. Letters from one sender about one task are one row of
  the newest letter, and its meta starts with `N letters`. The inbox read
  returns at most 100 letters, so when a host returned that many, N is a lower
  bound and reads `100+`. A question letter about a listed task is not shown
  again. The prefix `Answer on KEY:` or `Question on KEY:` of a letter subject
  moves to the meta line, so the subject starts the title. The meta of a task
  says `waiting for you` (or `paused`), and the age reads `12 min ago` or
  `2 h ago` for the last 24 hours and a date (`Nov 4`) before that. The rows
  are formatted in `ui/src/pages/home/needsYouModel.ts`. A task row opens the
  task drawer on its host, and a letter row opens `/inbox?letter=<id>`. The
  chevron button **Answer in place** before a task row expands the row into its
  [Needs you card](#needs-you-card), so you can answer without the drawer. With nothing to show it says **Nothing needs
  you.** When no host could be read, it shows the error and **Retry**.
- **Running now (N)**: the agents in state `running`, with the time since
  `current_iteration_started_at`. Each row opens the agent's Terminal. Home
  shows 8 rows. With more, **Show all (N)** shows the rest in place and
  **Show less** folds them again.
- **Today**: the Activity totals of the page host for the last 24 hours, with
  **History**, which opens the Activity table at `/activity`. The number of a
  tile sits at the bottom of the tile, so a label that wraps does not move it.
- **Recent**: eight agents, newest `last_iteration_at` first; agents that never
  ran follow in sidebar order. The meta is the time of the last iteration
  (`2 h ago`), or `not run yet`.

## First run

While every host of the workspace has zero agents, `/` shows the first-run
home (`ui/src/pages/terminals/FirstRunHome.tsx`) instead of Home. It has a
welcome line, the **Getting ready**
checklist, the inline **Run your first agent** card, and the line **Later:
connect another computer over SSH in Settings.** As soon as any host has an
agent, `/` shows Home. A dead agent route, an empty workspace other than
the default one, and a workspace with no host keep their own empty states.

The checklist shows the host selected in the card's **Run on**, which is the
first host by default. It reads `GET /api/onboarding` through
`useOnboardingStatus` and has three rows:

- the Tariboy catalog: connected, connecting, could not connect, or removed
  (add it again in Library → Sources);
- the starter image `basic`: ready (also when an image named `basic` already
  existed), building, or could not build;
- the coding tool: which harnesses the host found and which it did not, with
  their install hints. When no tool is found, the row is a warning.

The hook polls every 5 seconds while a row can still change by itself (the
catalog is pending, or the starter image is pending or building) and stops when
every row is final. A failed row shows one sentence, a **Details** disclosure
with the raw daemon error, and **Retry**, which calls
`POST /api/onboarding/retry` and starts polling again. A daemon without the
onboarding route (older than this release) gives no status, so the checklist is
hidden. The rules are pure functions in `ui/src/lib/onboarding/firstRun.ts`.

A missing coding tool is never a red banner. The daemon still counts "at least
one agent harness" among its missing tools, but the daemon banner removes that
entry: when it is the only missing tool there is no banner, and when other tools
are missing the banner names only those. A host added later shows its checklist
inside the New agent dialog, when it has no built image except `bare`, and on
its **Stores** page.

After create, the agent opens on **Terminal**. Above the terminal, one banner
line always says what the screen shows (see [Agent terminal](#agent-terminal)),
for example **Starting Claude Code in ~/code/my-app…** while the coding tool
starts, or **Claude Code did not start:** and the reason, with **Retry** (start
the agent and reconnect the terminal) and **Open settings**. Without a session,
the terminal says **No terminal session. Start the agent, or turn on
Interactive terminal in Settings → Autopilot.** Below 1200 px, the agent header
puts its buttons on their own row under the sentence.

## Onboarding

The onboarding tour explains the work process on the screen itself. Each step
dims the window, puts a ring around one element, and shows a card with a short
English text, a counter such as **4 of 12**, and **Skip tour**, **Back**, and
**Next** (**Done** on the last step). The arrow keys move between steps, and
Esc closes the tour. While the tour is open, clicks on the dimmed interface do
not pass. The tour shows where an action is, but it does not open dialogs or
create objects.

The steps go through the screen in this order: Welcome, **Agents**, the agent
workspace, the agent's **Settings** tab, the sidebar's **Tasks** item, the
sidebar's **Library** item (images), the Library's **Sources** tab, the hosts
line at the foot of the sidebar, **Add host** on Settings → Hosts, the
**Filters** menu of Tasks (queues), the Library's **Workflows** tab, and the
**?** (Help) button. The **Agents** step goes to `/` and highlights the **New
agent** button of Home, or **Start agent** on the first-run card; it never
highlights the sidebar's **New agent** button. A step with a `route` opens that
page through `navPath` in `ui/src/lib/navRoutes.ts`: `tasks` and `inbox` open
`/tasks` and `/inbox`, and the Library items open `/library/images`,
`/library/sources`, and `/library/workflows` on the active host, and
`settings` opens `/settings/hosts`. The agent steps open the first
agent of the sidebar. If the sidebar has no agent row when the tour starts, the
tour leaves out the agent steps, and the counter counts only the steps it shows
(**1 of 10**). Done, **Skip tour**, and Esc go back to the route where the tour
started. If the sidebar is hidden on a wide window, a
sidebar step shows it. On a phone width, the sidebar is a modal drawer that
takes focus from the card, so the tour closes the drawer, and the sidebar steps
show their card in the center. A step whose element is not on the screen, or
has no size, also shows the card in the center without a ring. The tour checks
for the element every 100 ms, so the ring follows the element after a route
change, a resize, or a scroll.

The agent workspace step says "Work, Terminal, Activity and Settings of one
agent: …". The agent settings step says "Settings sets the coding tool, model,
working folder, Autopilot and spending limit. Everything else is under
Advanced." Its ring is on the **Settings** tab link.

`ui/src/lib/onboarding/tour.ts` holds the steps and `TOUR_ANCHORS`, the
`data-tour` values. A component marks an element with
`data-tour={TOUR_ANCHORS.name}`, and a step names the same constant, so a step
cannot name an anchor that does not exist. `tour.test.ts` also checks that a
component uses each anchor that a step names. The steps whose element moved to
the sidebar shell carry `since: "0.101.0"` and `updated: true`, so What's new
shows them after that release. The version of the UI comes from
`scripts/release-version.txt`, which `scripts/set-version.sh` writes at release
time.

`onboarding:state:v1` stores the version whose tour the user finished or
skipped. The full tour never starts by itself. These rules apply at start:

- No version is stored: the UI stores the UI version, as if the tour were
  done, and nothing starts.
- The stored version is older than the UI version, and a step has a `since`
  value after the stored version, up to the UI version: **What's new** starts.
  It shows only those steps, with a **New** mark, or **Updated** for a step
  with `updated: true`, and a **Full changelog** link.
- Otherwise, the tour does not start, and the stored version moves to the UI
  version.

**Skip tour**, Esc, and **Done** store the UI version. **Take the tour** does
nothing while a red daemon banner (`data-daemon-banner="error"`) is on the
screen, and a toast says **The tour opens after the daemon error is fixed.**

Three one-line hints replace the automatic tour. Each is shown once per agent
until you dismiss it:

- **Terminal**: "Type what you want done. To hand work over and let the agent
  run on its own, give it a task."
- **Work**: "Tasks you create here are given to this agent."
- **Settings**: "Autopilot: choose whether the agent also runs every few
  minutes on its own. Everything else is optional."

A dismissal is stored under `onboarding:hint:v1:<host>:<agent>:<tab>`, where
`<tab>` is `console`, `work`, or `settings`. Dismissals that an older release
stored under `tasks` or `configuration` are not migrated, so those two hints
show once more. If the storage is blocked, a dismissed hint comes back after a
reload.

The **?** menu in the titlebar, and the **Help** card in Application settings,
have **Take the tour**, **What's new**, and **Changelog**. **What's new** from
the menu shows the steps whose `since` is the UI version. If no step has that
value, it opens the changelog. The **Changelog** window shows `CHANGELOG.md` of
this UI build: the versions on the left and the text of the selected version
on the right. It shows the changes of the running UI, not of a remote daemon.
If the file has no `## [VERSION] - DATE` headings, the window shows the whole
file. When **Full changelog** opens it, the versions after the stored version
have a **New** mark.

The Vite configurations allow the dev server to read the repository root
(`ui/vite.fsAllow.ts`), because the UI imports `CHANGELOG.md` and the version
file with `?raw`. The default deny list of Vite still applies.

## Activity

An agent's **Activity** tab and the host **Activity** page (`/activity`, opened
by **History** on Home) use one period bar with different periods. The host
page offers **Hour**, **Day** (the default), **Week**, and **Custom**. The
agent tab offers **Today** (from local midnight until now, the default),
**Week**, **Month** (30 days), and **Custom**; a URL with `hour` or `day`, such
as a link from the host page, still works there. Hour, Day, Week, and Month are
rolling windows that end now and move once a minute. Custom takes a start and
an optional end as local times; without an end it runs to now, and a missing
or reversed range shows an error in the period bar. The period and the selected
view live in the URL query (`?period=hour|day|today|week|month|custom`,
`?since=`/`?until=` for Custom, `?view=`), so a view is shareable and survives
a reload; a change replaces the history entry. The period bar shows the period
as `MM-DD HH:MM – MM-DD HH:MM` in local time, with the date at both ends, also
for an end dated today. When either end is not in the current year, both ends
show the year: `YYYY-MM-DD HH:MM`. The Metrics pages use the same period bar.

In labels an iteration is a **run**: the cards, the table headers, and the
views say **Runs**. API and URL names keep `iteration`.

Under the period bar, the host page has six cards that total the work on tasks
in the period: tasks, completed tasks, status changes, comments, runs, and
cost. The agent tab has four: **Tasks done**, **Runs**, **Cost**, and **Avg.
cost per task** (**—** when no task completed). They come from
one `GET /api/task-activity?since=&until=[&agent=]` response
(`ttasks activity`), polled every 10 seconds; a response for an older
period or host never replaces the current one. The daemon builds it from AI
requests tagged with a task and from task events in the window: per task the
iterations, requests, tokens, and cost, the comments, the outcomes an agent
declared, the workflow statuses the task entered, whether it completed, and the
first and last activity. With `agent` only that agent's requests and events
count; without it the response also breaks the period down per agent. AI
requests without a task do not appear here; they stay visible in the Runs log
and Usage. Tasks the caller cannot see, and tasks removed by maintenance, are
left out. One response lists at most 500 tasks, most recent first, and says so;
the totals still count every task.

The agent tab is one view for every user. Under the cards it shows:

- the per-task table: one row per task, newest activity first. The task key
  opens the task panel in place, over the Activity tab; the tab and the URL
  do not change;
- the cost chart for the period, from `getAgentUsage`;
- a **More** segment with four views:
  - **Runs log** (default): the iteration audit view, the same component as
    **Diagnostics → Full audit**, limited to runs that started in the period, with
    the tag filter below;
  - **Usage**: the agent's AI usage over the period; task and epic keys open
    the task panel in place;
  - **Status history**: only the status messages from the period;
  - **Metrics** (`?view=metrics`): the metrics of the agent's completed tasks
    in the period. [Metrics](#metrics) describes this view.

An old `?view=iterations`, `?view=usage`, or `?view=status` link opens the
matching More view, and an old `?iteration=` link opens the Runs log. The host
page has a
**Tasks** view with an Agents column, whose keys open
the task panel in place on that server, and an **Agents** view, whose names open
that agent's Activity tab with the same period. All its requests go to the
selected host.

The agent's Settings, Activity, and Diagnostics pages and the server Activity
page share one frame, `TabPage`: 16 px side and top padding, 24 px bottom
padding, and 16 px between blocks. Settings is a centered column of at
most `max-w-5xl`; the others use the full width. Mailbox, Work, and Terminal fill
the page without a frame.

The host Activity page has a **Metrics** link at the right end of its period
bar. It opens `/metrics` with the same `?host=`.

## Metrics

The sidebar's **Metrics** item opens `/metrics`, the metrics of one host. The
daemon computes the numbers as
[Metrics](/docs/architecture/metrics) describes. Activity counts the work in a
time window. Metrics counts the whole life of each task that completed in the
period, so the two pages show different numbers for the same words.

The page has these routes:

| Route | Screen |
| --- | --- |
| `/metrics` | the host summary with the **Agents** view |
| `/metrics?view=images` | the **Images** view |
| `/metrics?view=workflows` | the **Workflows** view |
| `/metrics/compare?kind=image&name=NAME&a=V1&b=V2` | two versions of one image |
| `/metrics/compare?kind=workflow&name=NAME&a=V1&b=V2` | two versions of one workflow |

Both routes take `?host=` as `/activity` does, and the period as
`?period=week|month|quarter|custom` with `?since=` and `?until=` for Custom.
Month is the default. `/metrics` also takes the filters `?agent=`,
`?image=NAME[:VERSION]`, and `?workflow=NAME[:VERSION]`. A change of the
period, a filter, the view, or a compared version replaces the history entry.

`/metrics` sends one `GET /api/metrics?since=&until=[&agent=][&image=][&workflow=]`
request for each host, period, and filter. `/metrics/compare` sends one
request with `image=NAME` or `workflow=NAME` and shows two slices of
`images[]` or `workflows[]`. There is no polling, because the request can take
seconds on a large database. The window ends at the time of the load, of
**Refresh**, or of a change of the period or a filter. **Refresh** shows
`Updating…` while it loads and `Updated HH:MM` after. During a reload the
previous numbers stay on the screen, dimmed. A new request cancels the
previous one with an `AbortSignal`, and a response for an older host, period,
or filter never replaces the current one.

`/metrics` shows the total cards, the **Quality** block, a segment with
**Agents**, **Images**, and **Workflows**, the table of the view, and **About
these numbers**. An agent name opens
`/agents/:hostId/:agent/activity?view=metrics` with the same window. An agent
that is not on the host any more has no link. The Images and Workflows tables
group the versions of one name, newest version first. **Compare versions** and
the `⇄` button of a version row open `/metrics/compare`. From `⇄`, B is the
version of the row and A is the nearest older version.

The **AI usage in this period** cards include **Without a task**: the cost of
the AI requests without a task (`usage_without_task.cost_usd`). Its second
line gives the part of **Cost**, for example `15% of cost`. If **Cost** is 0,
the card has no second line. The Agents, Images, and Workflows tables have the
column **Cost without task** after **Cost in period**. The comparison page has
the row **Cost without task** after **Cost in period**.

`/metrics/compare` shows the two versions side by side with the difference
B − A, the percentage of A, and the word `better`, `worse`, or `no change`.
An arrow before the word shows the sign of B − A: up for an increase, down
for a decrease, and a dash for zero. The word gives the color of the arrow and
the word: green for `better`, red for `worse`, gray for `no change`. A metric
without a better direction, such as **Tasks done**, has no arrow and no word.
**Swap** exchanges `a` and `b`. Without versions in the URL, B is the newest
version and A the version before it. If a version has fewer than 5 completed
tasks (`SMALL_SAMPLE_TASKS` in `lib/metricsFormat.ts`), the page warns that
the sample is small. The **Mixed tasks** block counts the done tasks that ran
on more than one version. A URL without `kind` or `name` opens `/metrics`.

The formatting functions, the error kinds, and the components in
`ui/src/components/metrics/` do not depend on the page. The agent view and
the task panel use them too.

### Agent metrics

**Activity → More → Metrics** of an agent (`?view=metrics`) sends one
`GET /api/metrics?agent=NAME&since=&until=` request for the period of the tab.
The view loads as its own chunk when you select it. The window of the tab
moves every minute, but the window of this view does not move by itself. It
ends at the time of the load, of a period change, or of **Refresh**. The view
shows the task cards of the `total` slice without the AI usage group, the
**Quality** block, and the **Images** and **Workflows** tables. **Open in
Metrics** opens `/metrics?host=&agent=NAME` with the same window. Week and
Month keep their names. Today and Custom go as a custom range. An empty
period shows `No completed tasks of this agent in this period.` For Today
and Week, it also shows **Show month**. An invalid custom range sends no
request, because the period bar of the tab already shows the error.

### Task metrics

`TaskDetailBody` has a **Metrics** section after the comments, in Tasks, in
the Work tab of an agent, and in a task that opens from a letter. The section
is closed by default. Its open state is the WebView localStorage record
`tasks:metrics-open:v1`. The section sends `GET /api/metrics/tasks/{key}`
only while it is open: when you open it, when a task opens with the section
open, and on its refresh button (`Refresh metrics`). The content loads as its
own chunk at the first open. After the load, the header shows a short line,
for example `$1.24 · 12 runs · 2 rework`.

The open section shows these parts:

1. The summary: lead time, cost, runs, tokens, rework rounds by outcome,
   rejected advances, questions to the customer, and the start and completion
   times. An open task shows `Not done yet` as its lead time. A task without
   a workflow shows `0` rework rounds and rejected advances with a hint.
2. **Time by status**: a bar of plain blocks and a list with the time and the
   share of each status, longest first. The current status shows
   `current, still counting`.
3. **Agents**: a table in its own horizontal scroller. The **Agent** column
   stays at the left edge.
4. **Versions**: the image and workflow versions of the task. If the task ran
   on two or more versions of one image or workflow, a
   **Compare these versions** link opens `/metrics/compare` for the quarter.
5. **Quality**.

A task that the daemon does not know shows
`Metrics are not available for this task.` An older daemon without the
metrics routes shows `This host runs an older daemon without metrics.`
Other errors show the error text with **Retry**. A refresh keeps the previous
numbers on the screen, dimmed, with `Updating…`. A response for another task
or host never replaces the current one.

## Iteration tags in Activity

The Runs log filters its iteration list by tag. The tag filter and the
selected iteration live in the URL query beside the period, and a filter change
replaces the history entry instead of adding one per keystroke. Matching is the
daemon's: an iteration matches any of the listed tags. Under **Diagnostics → Full
audit** the same list keeps its own started-at date filters, where both date
bounds are inclusive, and **Diagnostics → Raw usage** keeps its own window presets.

Each row shows its tags beside its status. The selected iteration has a tag
editor above its log that adds one tag or removes one, each saved as a complete
replacement of that iteration's tag set. Batch tagging over many iterations is a
CLI and API operation.

## Server Usage

The host-scoped **Settings → Usage & budgets** page loads current groups
from the route-selected daemon. Its selector offers **All groups**,
**Ungrouped**, and each current group. Choosing a value immediately reloads the
summary cards, daily series, group-aware aggregate table, and recent-request
table from one `/api/usage` response with the same filter; an older polling
response cannot replace a newer selection.

Under the page heading, the line `Cost per completed task, rework and lead time
are in Metrics.` links **Metrics** to `/metrics` with the same `?host=`.

Aggregate and recent-request rows display the group name saved with each AI
request, using **Ungrouped** for a null snapshot. A deleted historical group
can therefore remain visible by its saved name in the all-groups view without
being reintroduced into the selector. Group renames, deletions, and agent moves
do not relabel older rows. Agent-level Usage remains a separate historical view
without the server group selector. See [AI proxy and audit](/docs/architecture/ai-proxy#group-snapshots-and-usage)
for the persisted snapshot and shared-filter contract.

Selecting a team opens a host-scoped Team workspace with its current members;
each member opens the unchanged ordinary Agent workspace. Portable imports are
two-phase: upload renders compose and editable image-ref resolution, while a
separate confirmation starts the durable operation and displays persisted
per-item progress. The target daemon descriptor is captured at upload and
reused for confirmation, status, and retry even if the global host switcher
changes.

**Open folder in VS Code** in the agent header's `⋯` menu opens local paths as
local folders and SSH-host paths through VS Code Remote SSH in a new editor
window. The native Desktop host resolves the saved SSH alias and constructs the
editor URI; the WebView never supplies an alias. The menu shows the action only
for the local host and for SSH hosts whose alias resolves; HTTPS hosts do not
show it.

The Library's **Images** tab (`/library/images`) shows one row per image name:
the name, the version of the newest tag, the Store that built it, **Used by**,
the build time as a relative time (the full time is in its title), and **Run
agent**. **Used by** counts the distinct agents whose current or pending image
is any tag of that name. The UI computes it from `current_agents` and
`pending_agents` of `GET /api/images`, which the daemon reads from the same
agents table as the agent list. The rows are sorted by **Used by**, then by
name. **Show unused** is off by default, so names that no agent uses are hidden.
The image `bare` is never listed: the New agent dialog offers it as **Plain
terminal**. The search field filters by name. The pure model is
`ui/src/pages/images/libraryImages.ts`.

The **Add image** menu has **Build from directory** and **Import archive**,
which open the build form and the archive import in dialogs, and **Get from a
source**, which opens Sources. The build form owns validation, directory builds,
and transparent template inspection. Validation previews the exact ordered
resolved template, plugin names, hashes, warnings, and errors without creating
an artifact. The dialog scrolls, so the validation output stays reachable at
small window heights. **Close** dismisses the in-memory validation preview,
warnings, and diagnostics without changing build inputs or any built artifact.

An image page (`/library/images/:name`) shows the newest tag by parsed build
date with its **Overview**, **Template**, **Skills**, and **Files** tabs. The
tab links go to `/library/images/:name/:tag/…`. Below the Overview, a
**Versions** section lists the tags with version, digest, build date, Source,
Latest/Newest badges, current and pending agents, and the tag actions **Run
agent**, **Export**, **Upload to servers**, and **Remove**. It shows the newest
five tags and **Show all N**, and it marks the tag on screen. The Source cell
stays on one line and shows the full text in its title. The page shows the
original source CWD when provenance exists and reuses the same native VS Code
folder action for local and SSH paths.
The first card of the **Overview** is **Role**, with `From ROLE.md` on the
right. It shows the `role.text` of the manifest as Markdown. A text of 320px or
less is shown whole. A taller text folds to its first 240px with a fade and
**Show all**. **Show less** folds it again and scrolls back to the card's
heading when that heading is above the screen. Focus inside the folded text
unfolds it. The open state is not kept. Without `ROLE.md`, or with a file of
whitespace only, the card shows `This image has no ROLE.md.` The image `bare`
has no Role card. The other tabs and the header do not show the role.
Manifest, provenance, template, and file reads carry the same expected digest;
a changed mutable ref clears the old view and reloads once, then offers manual
refresh if it changes again. Directory builds and all detail requests capture
the explicit route target. An agent's **Settings** only selects an already built
image under **Advanced → Image** and links back to image detail. It shows the
image digest, a pending assignment, and any pending activation error.
**Copy digest**, **Cancel pending**, and **Retry** act immediately.
Ordinary agent status refreshes and image-build notifications (see
[Image change notifications](#image-change-notifications)) reload image data
without overwriting drafts. Responses from an older host, agent, or refresh
are ignored. Selection becomes active at the next iteration boundary.
Cancelling pending keeps automatic mutable-ref following enabled.
Runnable import previews expose the target name and tag. Keeping the artifact
ref is idempotent for the same digest and advances that tag for a different
digest; operators can still choose another target. The source archive remains
runnable-only.
For an exportable non-reserved built image, **Upload to servers** captures the
source target and offers all ready non-source hosts, with individual selection
or **All servers**. A remote source includes **This daemon (local)** exactly
once; a local source excludes itself. The UI exports one runnable archive into
the open dialog's browser memory, then previews and applies it against each
explicit destination target. It continues after destination failures;
same-digest results are **Already present**, while a different digest advances
the destination tag. A destination can still be retagged and retried without
another export. Closing the dialog drops the archive and progress. This
operation never switches the active host or the selected source route, and the
archive is neither a source backup nor persisted state.
Eligible and selected targets are snapshotted for the open transfer, so a
registry refresh cannot remove a requested destination's result. The source
archive has its own **Exporting** phase: controls and cancellation are disabled
until the one download completes, after which cancellation only skips
unstarted destinations.

The Library's **Sources** tab (`/library/sources`) registers Git URLs or local
absolute source directories as Stores on the route-selected daemon. It shows
one card per Store, and each card reads its own Store detail. The card header
has the name, the source, the number of images, and a `⋯` menu with
**Refresh** and **Remove store…**. The catalog table has the image, its source
version, one status sentence, and one button: **Built**, **Update available
(built → source)** with **Update**, **Not built** with **Build**, **Could not
read the built image** with **Details** and **Build**, or **The Store entry is
invalid** with **Details** and no button. The Store's workflows follow under
**Workflows**. The **Automatic builds** disclosure is below the tables.
`/library/sources/:name` shows one card. The daemon uses Stores to register
`tariboy` automatically. The page reads its name and source from
`GET /api/onboarding`. **Add tariboy Store** registers it with the same add
request and opens its card. The offer is shown only when no Store has that name or source, for
example after you removed it (`default_store.state` is `removed`). It is hidden
while the daemon still connects the catalog and on a daemon without the
onboarding route. The add form is folded under **Add another catalog**. When the
host's catalog or starter-image checklist row is not done, the page shows those
rows above the list, with **Details** and **Retry**. A Store build that fails
shows **Build failed:** and the operation's error in that image's row, with
**Open operation**. A new build of the image, or a reload, clears it. The card
reads the current disk-backed image
inventory, each source `image_version`, and the `image_version` read directly
from that image's `latest` manifest (`catalogRow` in
`ui/src/pages/stores/storeStatus.ts`). It shows **Update available** only for
a known version mismatch. A built image whose versions cannot be compared shows
**Built**. A source error removes the button, while missing or damaged latest
and equal versions keep the manual Build action. A successful
default versioned build reports publication of both the version tag and
`latest`, then reloads the detail to update its comparison. Build controls
become available when the build request finishes; a slow
follow-up inventory read does not keep the image labelled as building. An older
follow-up read cannot replace a newer build's result. Version comparison does
not detect changed bytes when the source keeps the same `image_version`.
The **Automatic builds** disclosure edits that Store's automatic
refresh-and-build policy: an interval in whole minutes and one checkbox per
image, saved together with **Save automatic builds** and reported back from the
daemon. An interval of `0` disables it. See
[Images → Automatic refresh and build](/docs/images#automatic-refresh-and-build)
for the daemon-side cycle.
The **Workflows** table of the card lists the Store's workflow sources, each source `workflow_version`,
and the version of that workflow's built `latest` tag on the same host. It shows
source errors (Build disabled), missing latest, update needed (highlighted), and
up to date; when the workflow image list cannot be read it shows "Comparison
unavailable" and keeps Build. **Build** sends the `STORE/NAME` selector to the
workflow-image build endpoint, reports the published version and tags, and
reloads the detail and the comparison. Workflow sources have no automatic builds.
Every request carries the explicit host target, including builds through the
existing image-build endpoint. Requests for a previous route cannot replace the
new Store view. Removal uses an in-app confirmation and preserves local sources
and built images; pending operations disable duplicate actions. See
[Images → Stores](/docs/images#stores-on-a-server) for paths and prerequisites.

The Library's **Workflows** tab (`/library/workflows`) shows one row per
workflow name with the version of its first tag (`latest` first) and the
queues bound to any digest of the name. **Add workflow** opens the build form
in a dialog, which builds a workflow image from a directory on the
route-selected daemon. The page of a tag (`/library/workflows/:name/:tag`)
shows its manifest, removes the tag after an in-app confirmation, and lists the
**Versions** of the name with version, build time, bound queues, and **Upload
to servers**, which copies that tag to other ready servers with the export and
import archive routes. Every request carries the explicit host target. See
[Workflow images → Desktop](/docs/workflow-images#desktop).
The first section under the page header is **Role**, before **Statuses**. It
works as the Role card of an image page, with the text in a bordered box. Its
empty line is `This workflow image has no ROLE.md.`

Both Role views and the form use `MarkdownContent` with its `role` variant
(`ui/src/components/role/`). The variant makes `h1` `text-lg`, `h2`
`text-base`, and `h3` to `h6` `text-sm`. It shows the alt text of an image in
italics and loads no image. A table keeps its words whole and scrolls inside
its box. Raw HTML is never rendered, because `rehype-raw` is not loaded. Links
open as in task Markdown.

The sidebar's **Library** item opens Images, with **Workflows** and **Sources**
as tabs of one Library header.
Settings discovers declarative pages from enabled plugins on that explicit
server and lists them under **Integrations**. One generic React renderer owns
the supported form controls and forwards actions through the daemon's existing
plugin bridge; plugin-provided executable UI, HTML, and styles are never loaded.
Password controls are write-only and status responses contain only the safe
projection selected by the plugin contract.

**Settings → Agent defaults** edits the selected host's **Global Agent Shell Script**;
an agent's **Settings** tab edits its **Agent Shell Script** in the
**Advanced → Environment** section. Both controls use the route's explicit
host target, retain an invalid draft and accessible Bash error after rejection, and keep drafts
only in React memory. The global editor keeps its own Save and Discard, which
stay unavailable until loading succeeds and while a save is pending, so saves
cannot overlap; the agent script is saved with the agent Settings page's single
Save. Edits made during a save remain an unsaved draft.

**Settings → Agent defaults** also carries **Backup & data retention** for the same
explicit host: the nightly switch and time, retention days, chat history days,
backups to keep,
compaction switch and threshold, the server-wide iteration retention defaults
(keep iterations per agent, keep days, max bytes; `0` is unlimited), **Save**,
and **Run now**. **Save** stores the maintenance settings and the iteration
defaults. The card shows the
last run's time, deleted counts, and size change; a failed save or run is
reported in place. See
[State model](/docs/architecture/state-model#nightly-backup-and-data-retention).

**Settings → Agent defaults** also carries a **Codex** card for the same explicit host:
a choice between **Yolo** (`--yolo`) and **Approve for me**
(`--approve-for-me`). Selecting a mode saves it to that host at once; a failed
load or save is reported in place and the previous mode stays selected. The
new mode applies from the host's next Codex iteration. See
[Iteration loop](/docs/architecture/iteration-loop).

**Settings → Maintenance** has three sections for the explicit host:
**Backup and restore**, the **Operations log**, and the **Support bundle**.
The **Operations log** lists the image and workflow builds of the host, newest
first, 50 per page, with **Previous** and **Next**. The columns are kind,
title, status, start time and duration. A row opens
`/settings/maintenance/operations/:id`, with the `?host=` of the page. Its
**← Maintenance** link goes back. That page shows the status, kind,
initiator, arguments, times, the result or the error code and message, and
the full log with **Download log**. When the log file is gone, the page shows
"Log unavailable". The list and the page of a running operation listen on
`/api/operations/ws`. On a hint they read the operation again, and the page
reads the log on from the last offset; a hint that arrives during a read
causes one more read after it. See
[Background operations](/docs/architecture#background-operations).

**Build** in Images, Workflows and a Store card does not wait for the
build. When the daemon accepts the build, a "Build started" toast offers
**Open operation**, a link to the operation page, with `?host=` when two or more hosts are registered. An argument error still
shows at once in place. While the page that started a build stays open, it
watches the socket: a succeeded build reloads its lists, and a failed or
interrupted build shows an error toast with the same link.

Activity loads a terminal iteration's proxy transcript once when that iteration
is selected. Running iterations may refresh from the timer or daemon events,
but share one in-flight request; changing the agent or iteration aborts that
request and stale results cannot replace the new selection.

Audit ZIPs are generated and streamed by the daemon. Desktop still uses an
authenticated `fetch` followed by `response.blob()` before saving, because a
plain WebView download cannot attach the bearer token required by a remote
daemon. The client therefore still needs memory proportional to the archive;
streaming directly to a file requires a separate authenticated Desktop/Rust
download API.

## API layer

`ui/src/lib/api/` is the only HTTP client of the Desktop UI. `@/lib/api`
resolves to its `index.ts`, which assembles the client and re-exports the
modules; it holds no requests of its own.

- `client.ts` owns the transport: JSON requests that unwrap the
  `{ok, result}` / `{ok, error}` envelope, raw requests for archives, uploads
  and text exports, and the single `ApiError` class (`status`, `code`,
  `message`, `details`). Every request uses `cache: "no-store"`, sends the
  host's bearer token, and passes the caller's `AbortSignal`. A JSON `GET`
  that gets no complete response in 30 seconds fails with `network_error`
  and the message `request timed out`, so a connection that never answers
  cannot stop a refresh loop. Writes and raw requests have no time limit.
- `lib/resume.ts` calls its listeners when the page becomes visible again or
  the browser comes back online. On that event the tasks, mail and agent
  state WebSockets and the agent event stream close and open again at once,
  and the shared query client rereads its active queries. A WebView can keep
  a socket open after its connection stopped, for example after an Android
  port forward dropped.
- `hosts.ts` owns server selection: the active host that the host switcher
  sets, the local daemon origin that Desktop sets at boot, and the
  `ApiTarget` type (`undefined` = the active host, `null` = the local daemon,
  a `Daemon` = that host).
- One module per domain: `agents`, `iterations`, `usage`, `daemon`,
  `harnesses`, `plugins`, `scripts`, `files`, `images`, `imageSources`,
  `groups`, `stores`, `mail`, `audit`, `tasks`, `workflows`, and `metrics`. Each
  module re-exports the types of its responses (see [API types](#api-types))
  and exports a factory that receives a transport bound to one host. Domain
  methods never take a target. `lib/tasks.ts` and `lib/audit.ts` keep only
  presentation helpers.
- `mail.ts` is the mailbox client: `list`, `show`, `send`, `reply`, `close`,
  `read`, `requeue`, `unread`, and `clear` (an agent's inbox). Each call takes
  an optional `as`, the principal it acts as; without it the daemon acts as
  the customer. `lib/letters.ts` holds `letterTaskKey(letter)`, the string
  `data.task_key` of a letter or `""`, apart from the client so the shell's
  eager modules can read a letter without loading it.

`createApi(target)` returns an `ApiClient`: the bound transport plus one
section per domain, such as `api.tasks.getTask(key)` or
`api.images.listImages()`. The target is fixed when the client is created:
`undefined` resolves to the active host once, and a later host switch never
redirects an existing client. A registered host without an endpoint (an SSH
tunnel that is reconnecting) yields a client whose `ready` is false; its
requests fail with `host_not_ready` and never fall back to the local daemon.

React code reads the client from context:

~~~tsx
const api = useApi()
const detail = await api.tasks.getTask(taskKey, signal)
~~~

`ApiProvider` fixes the server for the tree below it. `DaemonProvider`
provides the active host, `RouteHostBoundary` provides the route host, and
an agent workspace, a server pane, or a dialog with its own host picker mounts
a provider for that host. Components do not pass a target down to children.
`useApi()` outside a provider throws, and component tests render through
`@/test/queryRender` or the `apiWrapper` / `fakeApi` helpers in
`@/test/api.tsx`. An equal target keeps the same client across renders, so
effects and subscriptions that depend on `api` do not restart. A new endpoint
or token for the same host gives a new client without changing any tree key:
loaded data and unsaved drafts survive a reconnect, while requests and
subscriptions move to the new connection. A response from the previous client
never replaces data of the current one.

Code that works with several hosts at once creates one client per host with
`createApi(daemon)`: the all-hosts agent list, the all-servers task view, and
customer question notifications. A transfer between hosts (a task, an image,
a workflow image) holds one source client and one destination client for the
whole operation. The native host registry, SSH tunnels, and Keychain tokens
stay in `lib/daemons.ts` and `lib/desktop.ts`.

### API types

`ui/src/lib/api-types.generated.ts` holds the TypeScript types of every
response that `/api/openapi.json` describes. `npm run api-types` in `ui/`
generates it from the committed snapshot
`internal/core/commands/testdata/openapi.json`, and the `ui-api-types` step of
`make frontend-check` fails when the file is out of date. Do not edit it; see
[Go control plane and plugins](/docs/development#go-control-plane-and-plugins)
for the workflow after an API change.

Each schema is a top-level type with the Go type's name, such as `AgentRow`
or `TaskDetail`. The directory `ui/src/types/` holds the types. It has one
file for each domain, such as `agents.ts` and `tasks.ts`. A domain file
re-exports the types of that domain from the generated file and holds the
hand-written types listed below. `ui/src/types/index.ts` re-exports every
domain file with `export type * from "./<domain>"`.

Components, stories, fixtures and new code import types from `@/types`, or
from `@/types/<domain>`. A file in `ui/src/types/` has types only and no
runtime code, so a story can import a response type without loading the API
client. `ui/src/test/typesOnly.test.ts` fails when a file there compiles to
JavaScript. A domain module in `ui/src/lib/api/` re-exports the types of its
domain from `@/types/<domain>`, so older imports from `@/lib/api` still work.
The API client types (`ApiError`, `ApiClient`, `ApiTarget`, `Transport`) and
the narrowing functions stay in `ui/src/lib/api/`.

`Comment` and `Event` would shadow DOM globals, so `types/tasks.ts`
re-exports them as `TaskComment` and `TaskEvent`. Where the spec has a plain
string and the UI needs a union, the module narrows it at one place, such as
`taskPriority(task)`.

The types follow the spec exactly. A list that Go can return as `null` is
`T[] | null`, and an optional field is optional, so the code handles both.
Test data is a complete response, not a partial literal; the factories in
`ui/src/test/fixtures/apiFixtures.ts` fill the fields a test does not check.

These types stay hand-written. Each response type among them has a comment
that says why the spec does not cover it:

- Responses outside the command registry include the agent event stream
  (`AgentEvent`), the tasks WebSocket frame
  (`TaskEventHint`), the mail WebSocket frame (`MailHint`), the operations
  WebSocket frame (`OperationHint`), and team archive imports. Stores and
  Tasks serve image and workflow image imports respectively as raw routes.
- The transcript calls of `audit.ts`, which the spec describes only as
  objects.
- Request bodies and filters, such as `CreateAgentSpec` and `TaskFilters`, and
  types that the UI derives, such as `AgentPromptLayer`.

## Code splitting

The first download contains only the shell: the titlebar with the search
field, the sidebar navigation and agent list, the hosts line, the "needs you"
context, the providers, host selection, and the agent workspace frame.
Everything else loads with `React.lazy` when it first renders:

- the pages in `TerminalsRoutes` (Home, Tasks, Inbox, Activity, Metrics, the
  version comparison, Images, Workflows, Sources, and Settings), the host
  selector, and the nested image
  and settings routes of `routes.tsx`;
- `NeedsYouLive`, which reads the counts and rows of "needs you", the task
  lookup of the search field, and the workspace manager dialog;
- every agent workspace tab and the Goal task drawer in `AgentWorkspace`;
- the Needs you card (`tasks/NeedsYouCard.tsx`) in the Work tab and the
  Home and Inbox lists, because it brings the Markdown renderer;
- the TipTap editor (`tasks/TaskMarkdownEditor.tsx`): `MarkdownEditor` in
  `TaskMarkdown.tsx` is a lazy wrapper, so `MarkdownContent` never loads TipTap;
- the full role text of the New agent form (`role/RoleMarkdown.tsx`), so the
  form loads the Markdown renderer only after **Show role**;
- the file viewer of `FileBrowser`, with CodeMirror, its languages, and the
  highlighted preview;
- the onboarding tour overlay and the **Changelog** window with
  `CHANGELOG.md`. The shell keeps only the **?** menu, the steps, and the
  version check.

`components/LazyBoundary` wraps each place that renders a lazy component. It
sits inside the layout that stays mounted, so the titlebar, the sidebar,
and the settings navigation stay visible. While a chunk downloads,
the content area shows a `role="status"` text, **Loading…**. A later open uses
the loaded module. A navigation inside the router is a transition, so the
previous screen stays until the next one is ready. If a chunk fails to load,
for example after an update or when the server is unreachable, the boundary
shows **This screen failed to load.** and **Reloading discards unsaved input.**
with a **Reload** button. It never retries by itself. A new route path, tab,
or file clears the error.

`vite.desktop.config.ts` puts vendor libraries in named chunks with
`build.rolldownOptions.output.codeSplitting.groups`, the Vite 8 replacement for
`manualChunks`: `react` (React, React DOM, and the router), `codemirror`,
`tiptap` (TipTap and ProseMirror), `xterm`, and `markdown` (react-markdown,
remark, rehype, and highlight.js). One more group, `api`, holds the app's own
HTTP client (`src/lib/api/`, `lib/daemons.ts`, and `lib/storage.ts`): the shell
and most lazy screens share it, and without the group the bundler folds it into
the entry chunk once enough screens share it. Only `react` and `api` are part of
the first download; each other group loads with the first screen that needs it. Keep a group
narrow: if the shell imports one module of a group, the whole group becomes
part of the first download.

`npm run bundle:budget`, a step of `make frontend-check`, has three limits in
bytes before compression. The entry chunk is limited to 351,000 bytes. The
entry chunk plus its static imports is limited to 723,000 bytes. All JavaScript
chunks, lazily loaded ones included, are limited to 3,383,000 bytes. The step
fails when a size is over its limit. The budget does not measure CSS or the
start time on a device.

## Component boundaries

The public screen components keep their existing imports and properties.
Their internal modules separate form state, requests, and presentation:

- `terminals/create-agent` owns the single creation draft, source and image
  loading, request validation, and the Target, Identity, Runtime, Loop, and
  Lifecycle sections. Submission keeps creation separate from a retry of Start.
- `terminals/server-dialog` separates HTTPS and SSH forms from host-operation
  events and progress. The operation result remains separate from connectivity.
- `components/file-browser` separates the tree, toolbar, viewer, dialogs, and
  file actions. `FileBrowser` keeps the public API and source reset boundary.
- `agents/configuration` owns the configuration blocks. The existing draft and
  commit modules still own the single Save operation for the page.
- `mailbox` is one two-pane mailbox for Inbox and the agent's Mailbox: `Mailbox` holds
  the box switch and the panes, `MailboxList`, `MailboxLetter` and
  `MailboxCompose` render them, `ArchiveAll` is the Inbox's bulk archive
  button and its confirmation, `MailboxTaskAnswer` is the answer form of a
  task question, `mailboxModel` holds the pure readings, and
  `mailQueries` the query keys and the live refetch.
- Tasks separates local view state, panel sizing, query composition, and write
  actions. `TaskDetail` keeps one draft with its original revision. Its fields,
  relations, history, and dialogs render that state without another server cache.
- `components/tui-screen` separates the xterm lifecycle and sizing hook and the
  tmux scrollback hook from the toolbar, compose, and help markup. The input
  handler stays stable, so a render does not recreate the terminal.
- `lib/audit.ts` and `lib/auditCodex.ts` read an audit record through handler
  tables keyed by event kind, harness message type, and Codex item type.
  `components/audit` renders each row kind in its own small component and keeps
  the full log's filter and paging state in hooks.
- `pages/audit-log` separates the URL query and the polled iteration list from
  the list and tag editor markup.

## Shared helpers and styles

Helpers that more than one screen needs live in `ui/src/lib/`, and each name
is declared once:

- `lib/errors.ts` exports `errorText(error)`. It returns the message of any
  `Error`, `ApiError` included, and `String(error)` for other values. A plain
  error therefore shows `Failed to fetch`, without the class name.
- `lib/ids.ts` exports `idempotencyKey(prefix)`. It returns
  `crypto.randomUUID()`, or `prefix-<time>-<random>` when the WebView has no
  `randomUUID`.
- `lib/statusTone.ts` exports `flexibleStatusLabel(status)` for a flexible
  task status. `lib/tasks.ts` alone exports `taskStatusLabel(task)`, the label
  of any task.

Styles are Tailwind utilities on the element. The `@theme` block of
`ui/src/index.css` names the dense text sizes and the radii between the
`--radius` steps:

| Utility | Value |
| --- | --- |
| `text-nano`, `text-micro`, `text-tiny`, `text-caption`, `text-meta` | 9, 10, 10.5, 11, 11.5 px |
| `text-ui`, `text-body-sm`, `text-body`, `text-body-lg`, `text-title` | 12, 12.5, 13, 14, 15 px |
| `rounded-hair`, `rounded-xs`, `rounded-chip`, `rounded-sm`, `rounded-control` | 1.5, 2, 5, 6, 7 px |
| `rounded-md`, `rounded-panel`, `rounded-lg`, `rounded-card`, `rounded-xl` | 8, 9, 10, 12, 14 px |

The text sizes set only `font-size`, so the element keeps its line height.
Sizes, spacing, and ring widths use the 4 px spacing scale: `h-6.5` is 26 px.
`cn()` in `lib/utils.ts` tells tailwind-merge about the new names. Without
that, tailwind-merge reads `text-ui` as a color and drops the color class next
to it. When you add a text size or a radius to `@theme`, add it to `cn()` too.
`ui/src/lib/utils.test.ts` fails when the two lists differ.

`ui/src/test/arbitraryPxPolicy.test.ts` fails when production code under
`ui/src` or `ui/store` uses a class of the form `utility-[Npx]`. Composite
values, such as `grid-cols-[76px_minmax(0,1fr)]`, are allowed. The shadcn
primitives under `ui/src/components/ui/` are not checked, so they stay the same
as upstream. Story files are not checked: a story sizes its demo frame in
pixels. An inline `style` is only for a value that the code calculates at
run time, such as a column width or a CSS variable.

Text fields use the shared controls: `Input`, `Textarea` and `CommandInput`
under `ui/src/components/ui/`, `SearchInput` for a search field with an icon,
and `TaskMarkdownEditor` for task Markdown. These controls turn off spell
checking, autocorrection and autocapitalization in the browser, in Desktop and
in the Android shell, so WebKit does not change names, paths or identifiers.
The defaults are in `components/ui/input-assistance.ts`. To turn one on for a
single field, pass the prop, for example `<Input autoCorrect="on" />`.
`ui/src/test/textInputPolicy.test.ts` fails when production code outside
`components/ui` renders a `<textarea>`, an `<input>` of a type other than
`checkbox`, `radio` or `file`, or a `contentEditable` element.

A CSS file is only for a rule that utilities cannot express clearly:
pseudo-elements, a media query for one widget, or a rule that must override
another component. `ui/src/pages/tasks/tasks.css` lists the rules it keeps
and gives the reason for each at its top.

## Designer workflow in Storybook

A designer sees and changes the UI in Storybook, not in the app. The stories
live next to the components (`ui/src/components/**/*.stories.tsx`,
`ui/src/pages/**/*.stories.tsx`) and in the mockups
(`ui/src/mockups/**/*.stories.tsx`). Shared values are in `ui/src/fixtures/`
(`agents.ts`, `tasks.ts`, `images.ts`, `operations.ts`, `metrics.ts`,
`activity.ts`, and the fixed clock `time.ts`). The decorators are in `ui/src/storybook/decorators.tsx`.
`npx tsc -b` compiles the stories with the app, so a change of the props of a
view component breaks the stories that use it until they compile.
[Development](/docs/development#storybook) tells how to run Storybook and why
it never reaches a daemon.

### Style rules

- Character. Tariboy UI is shadcn/ui on Tailwind v4, with achromatic metal
  neutrals (hue 250, chroma at most .008), one blue accent, and Geist Variable.
  A design reads as a control surface for dense operator tooling (agent
  consoles, task trees, image and host tables), not as a marketing page.
- Colors are always semantic tokens, never hex and never a Tailwind color
  scale. So light and dark both work. `viewLintPolicy.test.ts` enforces it.
  - Surfaces: `bg-background`, `bg-card`, `bg-popover`, `bg-muted`,
    `bg-accent`, `bg-secondary`.
  - Text: `text-foreground`, `text-muted-foreground`, `text-card-foreground`,
    `text-primary-foreground`.
  - Emphasis: `bg-primary` with `text-primary-foreground`.
  - Danger: `text-destructive`, `bg-destructive/10`.
  - Lines: `border border-border`, `border-t`, `border-b`, `border-input`.
  - Focus: `ring-ring/50`, `focus-visible:border-ring`.
- CSS custom properties are for inline styles and for what utilities do not
  cover: `--background`, `--foreground`, `--card`, `--popover`, `--primary`,
  `--secondary`, `--muted`, `--accent`, `--destructive`, `--border`,
  `--input`, `--ring`, `--radius`, each with a `-foreground` partner where it
  carries text, plus `--sidebar*` and `--chart-1` to `--chart-5`.
- `--background` is a window-wide gradient. `background-color` and
  `color-mix()` drop a gradient value. In an inline `background-color` and in
  `color-mix(…, var(--background-base))`, use `--background-base`.
  `bg-background` resolves to it. Only the window itself paints
  `--background`.
- Status is a system, not a color choice. `--status-running` is in progress.
  `--status-failed` is failed or out of budget. `--primary` is waiting on the
  customer. `--status-queued`, `--status-done` and `--status-stopped` are
  quiet text. A fill is only for what is alive and what needs a person:
  `text-status-running` with `bg-status-running/13`, `text-status-failed` with
  `bg-status-failed/12`, `text-primary` with `bg-primary/12`. Open, done and
  cancelled get `text-muted-foreground` and no fill.
- Elevation has two levels, never three. `--raise` is for a selected row and
  the active segment of a segmented control. `--lift` is for the content
  island and menus. The island is `bg-card`, `rounded-[var(--panel-radius)]`
  and `shadow-[var(--lift)]`, and it sits on a `--background` chrome without
  borders.
- Typography. Body is `text-sm`. Secondary meta is `text-xs`. Headings are
  `text-base` or `text-lg` with `font-medium` or `font-semibold`. Task keys,
  image refs, digests, paths and terminal output are `font-mono`. Identifiers,
  durations and timestamps are `font-mono` with `tabular-nums`, so they line
  up down a column.
- Controls, spacing and radius. Buttons are `h-8` (`h-7` for sm, `h-6` for
  xs). Inputs are `h-8`. Spacing is `gap-1`, `gap-2`, `gap-3`, `p-3` and
  `p-4`. Radius comes from `--radius: 0.625rem` through `rounded-md`,
  `rounded-lg` and `rounded-xl`. Console surfaces are denser: rows 30px,
  buttons 24, 26 and 28px, pills 17, 19 and 20px, radii 5, 6, 7, 8, 9, 12 and
  14px.
- Icons are `lucide-react`: 16px at the default control size, 14px at sm.
  Never use emoji.
- Dark mode is the class `.dark` on an ancestor (`<html>` in the app).
  `ThemeProvider` sets it, and `ThemeToggle` is the titlebar control.
  Storybook has a theme switch in its toolbar.
- Content is realistic product content: agents `builder`, `reviewer`,
  `packager`, `docs-bot`; images `worker:v1`, `bare:latest`; hosts
  `This daemon (local)` and `build-01`; task keys such as `TB-142`.
- Where the truth is. The tokens are in `ui/src/index.css`. The API of a
  component is its props type in its source file.
- Storybook compiles `src/index.css` with Tailwind over the same `src`
  sources, so every utility works in a story. An inline style with
  `var(--token)` is only for what utilities do not cover.

An idiomatic example:

```jsx
<Card size="sm">
  <CardHeader>
    <CardTitle>worker:v2</CardTitle>
    <CardDescription>Built 2026-09-11 · sha256:9ac71e3f52</CardDescription>
    <CardAction>
      <Badge variant="secondary">Pending</Badge>
    </CardAction>
  </CardHeader>
  <CardContent>
    <div className="flex items-center justify-between gap-2 text-sm">
      <span className="font-mono text-muted-foreground">builder</span>
      <div className="flex gap-2">
        <Button size="sm" variant="outline">
          Export
        </Button>
        <Button size="sm" variant="destructive">
          Remove
        </Button>
      </div>
    </div>
  </CardContent>
</Card>
```

### Work rules

- Work only in the designer paths: the view files, the stories, the mockups
  under `ui/src/mockups/`, the fixtures, `ui/src/index.css` and the primitives
  in `ui/src/components/ui/`.
- Never import `@/lib/api` or `@tanstack/react-query`, and never call `fetch`,
  in view files, stories, mockups and fixtures. `npm run lint` enforces this.
  The other designer paths have no data access to forbid.
- Take types from `@/types`. A view takes the narrowest type it needs:
  `Pick<…>` or its own `XProps`.
- A component without a view file: copy its markup into a local view part
  `ui/src/mockups/<page>/<Name>.view.tsx` (or
  `ui/src/mockups/<component>/<Name>.view.tsx`), change it there, show it in
  the mockup story, and ask in `handoff.md` to split the component. Do not edit
  the container.
- A change of a token or a primitive variant lists every affected story in
  `## Tokens and styles` of the handoff. Check those stories in both themes.
- See a story. Run
  `cd ui && npm run story:shot -- <story-id> <light|dark> <width>`. The command
  builds `storybook-static` when there is no build, when a file the build
  reads is newer than it, or with `--rebuild` (it prints the reason on
  stderr), serves it on a loopback port, and writes a PNG of
  `iframe.html?id=<story-id>&viewMode=story&globals=theme:<theme>`. It prints
  the path of the PNG, `ui/.story-shots/<story-id>.<theme>.<width>.png`. Check
  each changed story in `light` and `dark`, at the smallest supported width
  (360 px) and at 1024 px. The story id is the title and the story name in
  kebab case, joined by `--`: `mockups-home--width-360` (Storybook puts a hyphen before the digits of the
  export name `Width360`). All ids are in
  `storybook-static/index.json`.
- Build stories from the fixture factories:
  `agentRow({ name: "builder", state: "running" })`. Take dates from `NOW` and
  `minutesAgo()` in `ui/src/fixtures/time.ts`. `NOW` is a string, so a
  component with a `now` prop of type `Date` gets `new Date(NOW)`. A mockup
  story uses `parameters: { layout: "fullscreen" }` and one story for each
  supported width (`Width360`, `Width390`, `Width820`, `Width1024`,
  `Width1180`) with `withWidth(width)`.
- Put `handoff.md` next to its mockup. A page change has
  `ui/src/mockups/<page>/handoff.md` next to `<Page>.stories.tsx`
  (`title: "Mockups/<Page>"`). A change of one component without a page mockup
  has `ui/src/mockups/<component>/handoff.md` next to
  `<Component>.stories.tsx` (`title: "Mockups/<Component>"`).
- Hand off a change:
  1. Work in a branch `designer/<task>-<topic>` of your own worktree.
  2. Before you hand off, run `make designer-check`. After
     `scripts/npm-ci-locked.sh ui` (about 30 seconds in a new worktree), it
     takes the host check slot and runs six steps: the type check, oxlint on
     the files changed against `origin/main` (uncommitted files included),
     `ui-fmt-check` (oxfmt), one Vitest run of `viewLintPolicy.test.ts`,
     `storybookSafety.test.ts`, `storyNetwork.test.tsx`,
     `arbitraryPxPolicy.test.ts` and `textInputPolicy.test.ts`, Knip
     (`ui-dead-code`) and `build-storybook`. It fails if one step failed. It
     does not run `ui-api-types`, `ui-lint`, the rest of `ui-test`,
     `ui-branding`, `ui-bundle-budget` and `docs`: the developer's pull request
     runs them.
  3. Run `git rebase origin/main` and `git push origin <branch>`. Report the
     branch on your own TARIDESIGN task in a comment that mentions the PM. The
     developer opens the pull request.
  4. When `make frontend-check` fails in the developer's pull request on a
     designer file, the developer fixes a mechanical error (the format) in that
     pull request and says so on the developer's own task. For any other
     error, the developer reports it to the PM on the developer's own task, and
     the PM orders the fix from the designer.
- Propose a new prop in `handoff.md`. Do not add it to a container.

### Roles

Each path has one owner. A designer change touches only the designer column.
A developer change that breaks a story fixes the story in the same commit.

| Paths | Designer | Developer |
| --- | --- | --- |
| `ui/src/index.css`, `ui/src/components/ui/*.tsx` | Owns colors, radii, density, shadows and the `cva()` variants | Changes only accessibility and behavior, after agreement with the designer |
| `ui/src/**/*.view.tsx` | Owns markup and styles. Proposes a new prop in `handoff.md` | Owns the props type. Connects the view to data in a container |
| Other `ui/src/components/**/*.tsx` and `ui/src/pages/**/*.tsx` | Does not change them. Copies the markup into a local view part of a mockup | Owns data hooks, `@/lib/api`, react-query, router hooks, state and handlers |
| `ui/src/mockups/<name>/` | Builds the mockup stories and the local view parts | Moves the change into the real component or page |
| `ui/src/**/*.stories.tsx` | Writes and changes them | Changes a story only when a props change breaks it, and tells the designer on the task of the change |
| `ui/src/fixtures/<domain>.ts` | Writes and changes them | Keeps them typed against `@/types` |
| `ui/src/mockups/<name>/handoff.md` | Writes it | Reads it, answers the open questions, and implements it |
| `ui/src/types/` | Reads it | Owns it |
| `ui/.storybook/`, `ui/src/storybook/`, `ui/vite.storybook.config.ts`, `ui/scripts/story-shot.mjs` | Proposes a new decorator | Owns the configuration and the decorators |

A view file is a file named `*.view.tsx`. A container is every other file
under `ui/src/components/` and `ui/src/pages/`. `viewLintPolicy.test.ts` and
`npm run lint` keep data access out of view files.

The developer follows these rules:

- Own the props type of every view file. A change of a props type changes the
  stories in the same commit, and `npx tsc -b` fails until they compile.
- Keep data hooks, `@/lib/api`, react-query, router hooks, state and handlers
  in containers and pages. A view takes props and callbacks and returns JSX.
- Import types from `@/types` in new code.
- Move a component to the view layer one component at a time. Split data and
  markup, rename the markup file to `*.view.tsx`, and add or move its story.
- Change the primitives in `ui/src/components/ui/` only for accessibility and
  behavior, and tell the designer.
- To implement a handoff, open the pull request from the designer's branch.
  Write the answer to each open question under it in `handoff.md`, add the
  first line `Implemented in #<PR>`, and keep the final type in the view file.
  If the handoff asks to split a component, split it and move the local view
  part of the mockup into the new view file.
- When a props change breaks a story, fix the story in the same commit and
  tell the designer on the task of the change.
- Keep the Storybook setup and its checks (`ui-storybook`,
  `make designer-check`) green.

After the implementation, the mockup stays while it compiles. The developer
deletes the mockup directory, `handoff.md` included, when the story of the real
page or component shows the same states. Git history keeps the handoff.

### Fixtures

- A fixture file `ui/src/fixtures/<domain>.ts` is typed with `@/types` and is
  a complete response value, as the rule in [API types](#api-types) says.
- Each file exports a factory `<entity>(over: Partial<T> = {}): T` with
  complete defaults, such as `agentRow`, `taskItem`, `imageSummary`,
  `operation` and `metricsReport`. A story writes only the fields that matter.
- Each domain also exports a set of edge states: `empty`, `one`, `many` (50
  items) and `longText` (long names and texts, for truncation and wrapping),
  such as `agentRows.many` and `taskItems.longText`. The exception is
  `activity.ts`: it exports one factory of totals, `taskActivityTotals`, not a
  list, so it has no set.
- A fixture of a shape that only the UI uses takes the type of the prop of its
  view, as `agents.ts` does with `HomeAgentLink`.
- All dates come from `NOW` in `ui/src/fixtures/time.ts`, or from `minutesAgo()`
  and `hoursAgo()`, which count back from it. A story passes `NOW` as `now` to
  a component that takes one, so "5 min ago" is the same on each run and in
  each screenshot.
- A value that only one story uses stays in that story file.
- `ui/src/test/fixtures/apiFixtures.ts` re-exports the factories that stories
  use, so tests keep their imports. A fixture never imports that file, because
  it is test code.

### Handoff format

A `handoff.md` has these sections, in this order. It is in the language of the
designer's request, and the interface texts in it are in English.

1. `# Handoff: <page or component>`, then one line with the date, the key of
   the design task and the story ids, such as `mockups-home--width-1024`.
2. `## What changed`: each visible change with the story that shows it.
3. `## New props`: a table with the columns Component, Prop, Type, Meaning and
   Source of data. The type uses `@/types` names or a narrow type such as
   `Pick<AgentRow, "name" | "state">`. The source names the API call or the
   state, or says "unknown". The designer only proposes a prop. The developer
   owns the final type.
4. `## Changed and removed props`: the same table for a prop whose type or
   meaning changes, and for a removed prop.
5. `## States`: each state with its story id (empty, loading, error, long
   text, many items).
6. `## Behavior`: what happens on click, keyboard, hover and focus. Name a
   change of behavior as a change.
7. `## Texts`: every interface text that the stories do not show, such as API
   errors, toasts, `aria-label` values and tooltips.
8. `## Accessibility`: labels, focus order, focus return after a dialog
   closes, how an error is announced, and the contrast of new token pairs.
9. `## Layout at widths`: the layout at each supported width, at least at 360
   px, each with the story or the `story:shot` width that shows it.
10. `## Screenshots`: a table of the shots that show the change, with the
    columns Story id, Theme and Width. The PNG files are not in git. The
    developer repeats each shot with `npm run story:shot`.
11. `## Tokens and styles`: new or changed tokens in `ui/src/index.css` and
    changed `cva()` variants. List every affected story.
12. `## Acceptance criteria`: numbered criteria that the developer and the
    reviewer check one by one.
13. `## Open questions`: questions for the developer.

The reference mockup is `ui/src/mockups/home/Home.stories.tsx`.

### Safety

Storybook never reaches a daemon, so a story is safe to open.

- Storybook reads `ui/vite.storybook.config.ts`, which has no `/api` proxy.
- A story that needs a host registry sets `parameters.tariboy = { daemon: true }`.
  The `withDaemon` decorator then uses one host on `http://storybook.invalid`,
  a name that never resolves.
- Never import `CustomerQuestionNotifications` in a story or a mockup. It
  opens a tasks WebSocket. `storybookSafety.test.ts` fails on it.
- `storyNetwork.test.tsx` fails when a story requests any URL outside
  `storybook.invalid`.

[Development](/docs/development#storybook) describes the four layers and the
tests that pin them.

### Component notes

- `Tooltip` needs `TooltipProvider`. The global decorator gives it, so a story
  does not add its own.
- A component that reads `useParams()` needs a matched route. Set
  `parameters: { tariboy: { route: { path, pattern } } }` on the story.
  `MemoryRouter` is global, so other components need nothing.
- `AgentNameContext` and `AgentStatusContext` come from their source modules.
  A story that needs them wraps its content in the provider.
- Radix `open` and `defaultOpen` render overlay content in the story.
  `defaultOpen` works on Dialog, AlertDialog, Sheet, DropdownMenu and
  Collapsible. `ContextMenu` has no `open`: open it with a real `contextmenu`
  event from a mount effect.
- Overlays need real content behind them, or the backdrop covers an empty
  canvas.
- Small components need a size. Input and Textarea need a labelled field
  320 to 460px wide. Badge needs a flex row. A vertical `Separator` needs an
  explicit height. `ScrollArea` needs a fixed height with content that
  overflows.
- `Switch` uses `defaultChecked`. `checked` without `onCheckedChange` makes
  Radix warn.
- `CommandList` is `max-h-64`: keep a palette to about 5 items. `CommandEmpty`
  renders with `shouldFilter={false}`.
- Many components that look self-fetching have injection seams.
  `ShellScriptEditor` takes `load` and `save`. `FileBrowser` takes a
  `FileBrowserApi`. `TuiScreen` takes a `controller`. `PathAutocomplete` is
  controlled. Read the props type first. Two seams are missing. They are
  requests to the developer, not changes of the design: `UpdateBanner` needs an
  exported context or a snapshot prop, and `IterationAuditLog` needs an
  optional `events` prop.
- A component that takes its color from data needs that data, or the story
  shows the wrong color. `.agent-header` reads `--agent-hue`, and without it
  the strip is pink.
- `Button variant="destructive"` is soft (`bg-destructive/10
  text-destructive`) on purpose.
- Drive a state that has no prop through the DOM. `.click()` opens Radix
  Dialog, AlertDialog, Sheet and Collapsible. Radix `Select` needs a
  `pointerdown` PointerEvent. Inputs take the native value setter and a
  bubbling `input` event.
- Three components cannot have a meaningful static story. `UpdateBanner` renders
  only after a Tauri update snapshot. `CustomerQuestionNotifications` is
  headless, and it never goes into a story because it opens a tasks websocket.
  `IterationAuditLog` shows only "No events." without a daemon.
- A page story without a daemon shows the genuine empty or error state. That
  is real content, not a placeholder.
- `Separator`, `SheetFooter`, `AlertDialogMedia`, `DropdownMenuLabel`,
  `DropdownMenuSeparator` and `AlertDialogContent size="sm"` are not used in
  the app. Their stories are plausible compositions. Re-ground them when real
  usage appears.
- Typing into a field that your own click revealed needs two timer ticks
  (about 120 ms for the click, 260 ms for the typing).
- A host without an emoji font shows emoji in component source (the
  `ProxyCallRow` markers) as empty boxes in a `story:shot` screenshot. This is
  a screenshot artifact, not a bug of the component.
- Open product findings, not changed by this work: `FileBrowser` uses `prose`
  classes without `@tailwindcss/typography`, and the `--agent-hue` fallback of
  `.agent-header` is pink, not neutral.

## WebView storage

`ui/src/lib/storage.ts` owns all access to `localStorage` and `sessionStorage`
in the Desktop UI and the Store UI. It declares every key in one registry with
its area, name, version, parser, and fallback value. Other modules call
`readKey`, `writeKey`, and `removeKey` with a key from that registry. The unit
test `ui/src/test/webStoragePolicy.test.ts` fails when production code under
`ui/src` or `ui/store` uses `localStorage`, `sessionStorage`, or
`window.dispatchEvent` directly. It scans the sources because the lint policy
has no rule for it. Tests and fixtures still seed raw values,
so they detect a change of a stored format.

Storage access is best effort. A missing value, a value the parser rejects,
broken JSON, and storage that throws (blocked, private mode) all read as the
fallback value. A failed write returns `false` and does not throw, so the
interface keeps its state in memory until a reload. A read that finds a bad
value does not delete it; the next write replaces it. Values are never logged,
because some of them are tokens.

Key names did not change when the registry was added, so saved state survives
upgrades. A new key uses the form `<area>:<purpose>:v<N>`, and the registry
test requires a versioned name to end with its version. When a format changes
incompatibly, the key gets a new name with the next version. The old name
stays in the registry only so it can be read once, like `terminals:workspace:v1`.
A key that nothing reads any more leaves the registry; its old value stays in
the WebView unread. This is the case for `terminals:sidebar-tab:v1` (the former
Servers and Agents tabs), `app:ui-mode:v1` (the former interface mode), and
the session key `tasks:all-view:v1` (the former
All tasks view).

| Key | Area | Owner | Value | Fallback |
| --- | --- | --- | --- | --- |
| `tariboy-theme` | local | theme provider | `light`, `dark`, or `system` | `system` |
| `app:workspaces:v2` | local | host workspaces | JSON workspaces with their host lists, active workspace | Default only |
| `app:workspaces:v1` | local | host workspaces (legacy, read once) | JSON workspaces, host map, active workspace | none |
| `desktop:updates:auto-download:v1` | local | Desktop updates | `true` or `false` | `true` |
| `onboarding:state:v1` | local | onboarding tour | release version whose tour was finished or skipped | empty: first run, stores the UI version |
| `onboarding:hint:v1:<host>:<agent>:<tab>` | local | first-visit hints | `dismissed` | empty: the hint shows |
| `tariboy:runtime-presets:v1` | local | create-agent presets | JSON saved models and efforts per harness | none |
| `tariboy_daemons` | local | browser host registry | JSON host metadata list | empty |
| `tariboy_active_daemon` | local | host registry | selected host ID | none |
| `tariboy_daemons_rejected_cleartext` | local | Desktop host migration | JSON cleartext hosts not imported | none |
| `tariboy_daemon_token_<id>` | session | browser host registry | host token (browser mode only; Desktop uses the Keychain) | empty |
| `tariboy:team-import` | local | Settings → Teams | JSON pending team import ID and host | none |
| `terminals:server-order:v1` | local | sidebar | JSON host order | registry order |
| `terminals:sidebar:v1` | local | sidebar | JSON width and hidden state | 268px, shown |
| `terminals:workspace:v1` | local | sidebar (legacy, read once) | JSON record of the removed canvas | none |
| `terminals:sidebar-agents:v1` | local | sidebar | `open` or `closed` (the agent list under Agents) | `open` |
| `terminals:sidebar-pinned:v1` | local | sidebar | JSON pinned agents | none |
| `tui:draft:<agent>:<section>` | local | inject modal | draft text | empty |
| `tasks:columns:v1` | local | task tables | JSON column order and widths | default layout |
| `tasks:workspace:v1` | local | task detail panel | JSON detail width | half the window |
| `tasks:new-task-queue:v1` | local | new task form, Work tab composer | JSON last queue per server | none |
| `tasks:new-task-queue-by-agent:v1` | local | Work tab composer | JSON last queue per server and agent | `TASK` |
| `tasks:queue-filter:v1` | session | task queue filter | queue prefix | none |
| `tasks:metrics-open:v1` | local | task Metrics section | `open` or `closed` | `closed` |
| `tasks:details-open:v1` | local | Details block of the task header, for every task | `open` or `closed` | `closed` |
| `tasks:workflow-open:v1` | local | Workflow block of the task header, for every task | `open` or `closed` | `open` |
| `tariboy_store_token` | session | Store UI | Store bearer token | none |

### Image change notifications

`ui/src/lib/imageEvents.ts` connects image builds to the image lists in the
same window. A build from a directory or from a Store calls
`notifyImagesChanged()` when its operation succeeds. **Built images** and the agent configuration sources
subscribe with `subscribeImagesChanged()` and reload the images of their
current host. A failing subscriber does not stop the others. Builds outside
this window, for example from the CLI, do not notify the lists.

## Server data in Tasks

TanStack Query v5 owns the server data for Tasks. One QueryClient serves the
application, and each component test uses an isolated client. The migrated
read owners are TasksWorkspace, the agent's Work tab, TaskDrawer,
NeedsYouCard, and WorkflowPanel. TaskDetail
keeps form drafts and uses a mutation for relation writes.

A query key identifies one response. Its prefix is
the server identity, followed by the Tasks resource and its parameters.
List keys include the agent scope, text, status view, assignee, and waiting
principal. Queue filtering remains local. History keys distinguish the
workspace's latest 200 events from the drawer's first 200 events.

Queries read the server from the surrounding `ApiProvider`; a client for
the local daemon has the identity `local`. Server identity is independent of its endpoint. A new SSH port cancels old
reads and refreshes active queries without changing their keys or form state.
An unavailable endpoint disables background reads. Credentials never appear
in query keys, logs, or persistent storage. Credential changes clear that
server's old data, and removing a host removes its cached queries.

The cache holds data only in memory. Inactive queries expire after five
minutes. Data is stale immediately, so reopening a view refreshes it in the
background. Automatic retries, window-focus refresh, and browser reconnect
refresh are disabled. The host connection adapter controls reconnect reads.
When the page becomes visible again or the browser comes back online, the
client rereads all active queries once (see [API layer](#api-layer)).
Network failures retain a loaded snapshot. A 401 or 403 response clears the
server's cached data and shows the access error.

HTTP responses remain authoritative. The task socket opens after HTTP supplies
its starting sequence. The event adapter combines a burst into one refresh
cycle per server and query client, including one notification read. Multiple
subscribers deduplicate the same event sequence. An event during a cycle requests a
trailing cycle. Socket frames never replace task records.

Writes cancel competing reads before and after the operation. They then
invalidate the same server's task queries, so lists, details, history,
notifications, and workflows refresh together. An optimistic tree move restores
the previous rows on failure and reads the server again. A rejected save keeps
its draft, including after a revision conflict. Writes do not retry or queue
for an offline host. WorkflowPanel owns workflow-action refreshes; its parent
does not start a second cycle. A successful notification-read write cancels
intervening inbox reads before updating the read marker. It marks the inbox
stale for the next socket, manual, or mount refresh.

For another Tasks reader, reuse its typed query options:

~~~tsx
const api = useApi()
const detail = useApiQuery(taskQueries.detail(api, taskKey))
~~~

Keep selection, drafts, expansion, sizing, and focus in the component.
Pass the query's AbortSignal through every paginated read. The shared layer
discards cancelled results. New resources need keys for every response parameter.

Terminals, the aggregate task list, the attention coordinator, and
standalone queue forms retain their existing loaders. Their migration belongs
to separate work. The drawer opened from those screens already shares the
Tasks queries. Specialized workflow actions and log readers retain their own
state.

Tasks uses one workspace at `/tasks`. It shows every task visible on its
host. An agent's Work tab has its own layout and does not use this workspace
(see [Work tab](#work-tab)). The tree fills
the full width of the island and is expandable, ordered at every
depth by priority, manual position, and
task key, with inline creation and same-queue drag reparenting. Before/after
drag reordering stays within the task's P0-P3 priority bucket, while dropping
inside a task reparents it without changing priority. Compact priority markers
appear in the tree; on a task the viewer can edit, clicking the marker opens a
P0-P3 menu that saves only the new priority with the row's revision, without
opening the task. A revision conflict reloads the tree and shows the error.
Read-only (`context` or `respond`) tasks keep a plain marker. A click anywhere on
a row selects its task, except on the row's own controls: the priority marker and
its menu, the expand chevron, the drag grip, and the add-child button. From the
keyboard, the title button selects the task. Selecting a task opens its detail in a right-side sheet over
the still-mounted tree, with priority, other task fields, comments, mentions,
and answer waits. The sheet starts at half the viewport width. Its keyboard- and
pointer-accessible left separator resizes it, and the pixel width persists in
`tasks:workspace:v1`. Back, Close, Escape, or a backdrop click dismisses the
sheet while preserving the tree's expansion and scroll position. Dismissal
protects unsaved task, comment, and relation drafts with the confirmation
“Are you sure you want to close this task? Unsaved changes will be discarded.”
Task Detail also offers the `wait_customer` status, labeled "Waiting for you"
(`flexibleStatusLabel` gives this label everywhere), and an editable `Pull
request` field. Both use the existing optimistic revision and explicit-host
request path.
The sheet is one `--card` island with its own scroll. One sticky block
(`TaskDetailSticky`) holds what the customer reads and changes most, in this
order:

1. The identity header (`TaskDetailHeader`): the `Subtask of` line, the key,
   and one title of at most two lines. The pencil edits the title in that same
   place. Save task appears only while task fields are dirty and saves them
   explicitly.
2. The **Details** block. Closed, it is one row of chips (`TaskDetailChips`):
   the status, the priority, the assignee, the budget with what is spent, the
   saved pull request as a link, and the update time. A chip is a native
   select or an input sized to its value (`ChipSelect`), so a parameter
   changes in place and joins the draft, as a field does. The status of a
   workflow task is a pill, not a select. Open, the block adds author,
   customer, queue, group, blocked, parent (a button from
   `TaskDetailParent.tsx` when `detail.parent` is set), the `Pull request` and
   `Manual block reason` fields (`TaskDetailProperties`), and the
   dependencies. The content stays mounted while the block is closed, so an
   unsaved field is not lost.
3. For a workflow task, the **Workflow** block (`WorkflowControls`). Open, it
   shows the status graph (`WorkflowStepper`), the workflow version with the
   status, owner and holder, and the labeled operator actions with the form an
   action opens. Closed, it is one row (`WorkflowSummary`): the current status
   with its number among the steps and whose turn it is; the status opens the
   block.
4. For a workflow task, `TaskDecisionPanel`: the pause with its ways out, or
   the outcomes of a customer status with a message and links to the artifacts
   to read. The first outcome of the manifest is the primary button. The
   section is empty while the task waits for nobody. It shows whether the two
   blocks are open or not.

The chevron at the left of a block (`SectionToggle`) opens and closes it. Each
choice is one for every task, not for one: `useStoredOpen` keeps it in the
WebView localStorage records `tasks:details-open:v1` (closed by default) and
`tasks:workflow-open:v1` (open by default). The sticky block has a height
limit and its own vertical scroll on short screens. It needs no fixed header
offset.

An initial customer status offers its start outcome. A completed task offers
no transitions, and a flexible task has no Workflow block. Outcome message is
separate from the existing comment form, which still answers questions and
posts comments. The decision reuses the existing advance, request polling,
pause, retry, and confirmation operations.

`TaskDetailBody` renders these parts below the sticky block:

1. For a workflow task, the workflow problem in full (`WorkflowProblem`, with
   retry and the run log), then the artifacts (`WorkflowArtifacts`) with
   editing and history, filtered by the step selected in the Workflow block.
   A View link of the decision scrolls to and focuses the matching artifact,
   and clears the step filter when the filter hides it. Missing values stay
   visible.
2. The description (`TaskDescription`). It reads as rendered Markdown.
   **Edit description** opens the editor, **Cancel editing** returns to the
   saved text, and a save closes the editor. A task with no description starts
   in the editor, and an unsaved change keeps the editor open.
3. Subtasks (`TaskSubtasksSection`): the `children` and `hidden_children` of
   the `tasks.get` response, with the row status from `TaskStatusView`, the
   component the tree's Status column also uses. The panel passes the state
   of `taskQueries.detail`, so a failed reread shows
   `Could not load subtasks.` with **Retry** (`refetch`) in place of the list.
4. The comments and their existing answer controls.
5. Metrics, collapsed by default (see [Task metrics](#task-metrics)).
6. For a workflow task, **Workflow log**, collapsed: the script runs with
   their logs and the status visits.
7. History, collapsed by default.

The header's `Subtask of` line (`TaskParentLine`), the Parent field, and the
Subtasks rows open another task in the same sheet through `onOpenTask`.
`useTaskDetailClose` routes that request through the draft confirmation that
guards closing. The Tasks page sets `openLinked` in `useTasksWorkspaceView`,
and `TaskDrawer` keeps its own current key. A panel opened this way focuses
its title heading. A `404` or `403` read of a linked task shows
`taskReadErrorText` in the loading sheet, and the drawer stays open for it.

The assignee of a flexible task is a select of "Unassigned", "me" (the
customer principal), and each agent as `agent:<name>`. A current assignee
outside that list shows as a disabled option. The UI has no field for a typed
principal. Other statuses speak through the status pill alone. The sheet opens as soon as a task is
chosen, in Tasks or from a letter, showing the task key and a loading line until
the task and its history arrive; refreshing the task already open keeps the
loaded panel in place. History rows read as time, kind, a
one-line `key value · key value` payload summary and actor; the panel never
prints a raw JSON payload.
The sheet is a modal `Dialog` at `z-[60]`, so every floating primitive that can
open from inside it — dropdown menu, select, context menu, tooltip, and the
alert dialog that confirms an action — stacks at `z-[70]`; at the old `z-50`
they opened under the sheet's overlay and took no click.
The detail sheet's own keyboard- and pointer-accessible separator is the only
one the workspace has. Arrow keys move it, Shift increases the step, Home and
double-click restore its default, and the clamped width persists in the
versioned WebView localStorage record `tasks:workspace:v1`. Route changes and
app reloads restore that record; a record written before the task rail was
removed still reads, its rail width ignored. A task opened from a letter uses
the same sheet, separator, and stored width, clamped to the window instead of
the workspace, so a resize in either place carries over to the other.

A task with a workflow (`workflow_digest` set, or `workflow_name` as a
fallback, tested by `isWorkflowTask`) is presented by category; the daemon's
`status_view` (Active, Done, All) selects by category too, and a flexible
task's category equals its status. `TaskRow` takes its tone from `task.category` and its
label from `taskStatusLabel(task)`: the workflow status ID, humanised, in a
clipped pill whose title is the ID, then the task's `workflow_step` as `k/n`
(hidden on a phone), plus a `waiting_on` marker (`customer`, `script`, or a
danger `paused` whose title is the pause reason). A `workflow_attention` of
kind `failed`, `script_failed`, or `rejected` replaces the `customer`/`script`
marker with a problem mark whose title is the message; the pause pill
outranks it, and `idle` earns no mark. The row needs no request of its own:
both objects come with the task JSON. `TaskDetail`
compares `status` only with `category` for its dirty check and tone, and sends
no `status` or `assignee` on Save for a workflow task. Its assignee is
`WorkflowAssignee`: in an open, unpaused pool status of the shared workflow
query it is a select chip of that pool's members (`listAgentPools` through
`taskQueries.pools`) that calls `reassignTaskWorkflow` on change and then
`onTaskChanged`; otherwise it is a text chip. `TaskDetail` hides **Move to
another server…** for one, and neither its banner nor a comment chip asks for
a comment on the workflow's own (`system:workflow`) wait. In place of the status
select it renders the Workflow block of the header. `TaskDetail` calls
`useWorkflowPanel` once and gives its state to the Workflow block, the
decision, the problem, the artifacts and the log, so they agree on the
selected step and the open form. They all read the shared workflow query. A task revision, an event sequence, or a completed write marks
that query stale. A workflow event therefore refreshes the view even when the
task revision stays the same. `useWorkflowAdvance` and `useFollowRequest`
continue to submit and follow outcomes. `WorkflowProblem` supplies retry and
run logs, and the existing pause controls supply resume and cancel.

`WorkflowPanel` composes the same parts in one column for an owner that has
no sticky header.
The stepper uses `stepMarks`
in `workflowGraph.ts` and the statuses from the workflow view. Artifact reads,
writes, history, and logs keep their existing API methods. Run watch now,
Return to agent, Upgrade, Move to status, and Cancel task keep their existing
eligibility rules and request paths. The move and upgrade forms live in
`WorkflowMoveForms.tsx`. `stepMarks`, `returnTargets`, and `defaultReturnTarget`
read `runVisits`, the visits of the task's current workflow digest. Outcomes, the problem block, and the return form follow
a transition request through `useFollowRequest` in `workflowShared.ts`
(`getTransitionRequest` once a second until the request settles or
`wait_seconds` passes). Destructive actions confirm through
the controlled alert dialog of `useWorkflowConfirm`; `workflowShared.ts` also holds
`errorText` and `useMounted`. Messages and logs render as React text;
artifact values render through `MarkdownContent`, or as React text when an
artifact is switched to **Text**. Every call uses the client of the surrounding
`ApiProvider`. After a drawer action `TasksWorkspace` reloads the tree as well as
the detail, so the row agrees with the drawer before the socket reports the
change. Queue settings are `QueueSettingsDialog`: a large `Dialog` (full
screen on a phone) with the queue list on the left and the selected queue in
tabs on the right. `QueueSettingsDetail.tsx` renders the selected queue and
the new-queue form; `queueSettingsModel.ts` holds the pure readings: a list
row's summary and warning, the tabs, the form requests, and how a refused bind
reads. When it opens it reads each queue's binding
(`getQueueWorkflow`), the bound manifest (`getWorkflowImage` by digest), and
its pools (`listAgentPools`), so each list row can show the workflow and a dot
for a required pool without agents; a queue that fails to load shows an error
with **Retry** instead of a guess. `listTaskPrincipals` supplies the agent
suggestions. The dialog keeps the pools as the one source the tabs share. The
**Workflow** tab, `QueueWorkflowSettings` (`getQueueWorkflow`,
`setQueueWorkflow`, `clearQueueWorkflow`, `listWorkflowImages`,
`getWorkflowImage`), shows the binding, with the tag it follows when it has
one, and `WorkflowStatusMap`: the statuses of
the bound image, or of the image chosen in the select before **Bind**, with
their owners and outcomes; a pool chip opens the **Pools** tab. A refused bind
lists the empty pools, which shrink as pools gain agents, or the missing
secrets, each with a button to its tab (**Open Environment** for secrets). The **Pools** tab, `QueuePools`
(`rebindAgentPool`), lists the required pools, the pools a refused bind named,
and the queue's pools as rows of
agent chips and saves a row's full list with its revision; a
`revision_conflict` reloads the queue. The Workflow and Pools tabs stay mounted
while hidden, so a refusal and unsaved pool edits survive a tab switch; closing
the dialog drops them. The **Environment** tab, `QueueEnvironment`, holds two blocks. **Env**
(`listQueueEnv`, `setQueueEnv`, `removeQueueEnv`) lists plain env vars with
their values. **Secrets**, `QueueSecrets` (`listQueueSecrets`,
`setQueueSecret`, `removeQueueSecret`), lists keys only: the value lives in a
password input until it is sent and is never read back. A key is one kind or
the other, so setting a key of the other block asks first, and a change in
either block reloads both. A name a refused bind reported counts as set by
either block. For a bound queue, the dialog passes the loaded definition, and
`workflowEnvHints` reads its `env` keys and `requires_secrets` as suggested
names. Both blocks set a key through `KeyValueForm`: its key input gets a
`<datalist>` of them, and a chip shows for each name neither block holds. A chip fills the
key and focuses the value; an **Env** chip shows the Workflowfile default on
hover. The **Sources** tab of a
bound queue, `QueueSources` (`listQueueSources`, `getQueueSourceRunLog`) lists the sources of
the workflow with their schedule, failures in a row, and newest 20 runs; it
loads once and on **Reload**, without polling. Its run rows and the task's
`WorkflowRuns` share `RunRow`, which reads a log only on **Log**, renders it as
text, and offers **Refresh** while the run is going. A flexible task renders
exactly as before. The browser suite covers the path against an isolated daemon.

One toolbar sits above the table, in one row that does not
wrap (`data-toolbar`, `role="toolbar"`, label **Task filters**). It carries the
host selector when the workspace has two or more hosts, the search
field (it gives up width first), the `Active | Done | All` segment (**Done**
is the `closed` status view), a **Filters** menu, refresh, and **New task**. The **Filters** button shows how many filters
are on. Its menu holds **Queue**, **Assignee** (**Anyone**, **My tasks**, or one
agent from the principals list, sent as the daemon's `assignee` filter),
**Waiting for me** (the daemon's `waiting_for` filter; it combines with an
assignee), and **Columns**. **Queue** lists `All queues` and every queue
with the number of tasks it contributes to the current list, and
`Manage queues…` under a separator opens the queue settings dialog: the queue
list with **New queue**, and the selected queue in **General** (the existing
`PATCH`), **Workflow**, **Pools**, **Environment**, and, for a bound queue,
**Sources** tabs. The queue
filter is applied in the client so that menu can count from the load the tree
already performs. `filterTasksByQueue` in `lib/taskTree.ts` keeps each task of
the queue with its whole subtree from every queue, and `buildTaskForest`
receives the full list too, so a root whose parent is filtered out links to it
(`parentLink`). A child whose loaded parent is in another queue carries
`crossQueue`, and its Key cell shows `QueueMarker`; `status_view`, the text search, `assignee` and
`waiting_for` stay daemon-side. The **New task** form preselects the queue
selected in the filter. When `All queues` is selected, it preselects the queue
of the last root task created from a form on that server, or the first queue
when that queue no longer exists. After a root task is created, its queue is
saved in `localStorage` under `tasks:new-task-queue:v1`, a JSON object from
server (`local` for the local daemon, otherwise the Desktop server id) to queue
prefix. The composer of an agent's Work tab also writes this record, and it
keeps a second record for each agent (see [Work tab](#work-tab)). A child
task, a cancelled form, or a failed create saves nothing. Each record survives a
restart, stays on one device, and is ignored when it is unreadable.

The table header and its rows read one column layout, so a column cannot
drift from its heading. By default `Pri` comes first in every table, then
`Key`, 168px holding the tree indents, the chevron and the key, which truncates
rather than wrapping; `Task` takes the rest. The table adds `Agent`. Its badge
is green while the assignee is an agent in state `running` on the row's host,
and grey otherwise: a stopped or failed agent and a person stay grey. The
console page builds the set of running agents from the sidebar's agent poll
(`runningAgentsByHost` in `pages/tasks/runningAgents.ts`, passed through
`RunningAgentsContext`), so the color lags the agent by at most one poll, and a
host that stops answering keeps its last known colors. There is no
`Queue` column: the key prefix already names the queue. The header is sticky.
The drag grip lives in the row's left padding and appears on hover.

The column order and widths are the user's. Every column
except `Task` has its own width, from 40px to 480px (`Key` from 96px, `Pri`
from 24px); `Task` can move but always takes the rest of the row, so very wide
columns on a narrow screen squeeze it. The layout is the versioned WebView
localStorage record `tasks:columns:v1`, written on every change and read once
per page load, so it survives a reload or an app restart on that device; it is
not synced between devices. An unreadable record, an unknown column or an
out-of-range width falls back to the default for that part, and when storage
is unavailable changes last until the next reload.

- **Width:** the edge after each header cell is a `separator`. A mouse or a
  finger drags it (Pointer Events with capture, `touch-action: none`, a 16px
  target on a coarse pointer); arrows step 8px, Shift+arrows 32px, and Home or
  a double click restores the default.
- **Order:** a header label is a drag grip in its own drag context, apart from
  the row drags. A mouse starts after 5px, a finger after a 250ms press, so a
  swipe still scrolls; Space or Enter starts a keyboard move.
- **Columns menu:** **Filters → Columns** lists the table's columns with one-tap `Narrow`/`Widen` (16px) and left/right moves,
  and `Reset columns`. It is the touch path on a phone or tablet and stays
  open between steps.

Task descriptions and comments use the MIT-licensed Tiptap OSS visual editor
with an explicit Markdown source mode. Headings, bold, italic, strikethrough,
links, lists, checklists, code, and tables are supported. Unsupported blocks
remain visible and editable as literal code blocks in rich mode; the
Markdown source stays available as an explicit manual mode. A `Rich text |
Markdown` segment selects the mode, and in Task Detail it sits on the section's
own label row beside `Send files` rather than inside the editor.
Empty numbered-list items remain editable in rich text, including immediately
after Enter adds a new item; they do not add an extra visible paragraph.
Blank lines typed at the end of the text stay in the rich editor for further
typing but are left out of the emitted Markdown, because a trailing empty
paragraph has no Markdown form and would otherwise be written as an `&nbsp;`
entity and shown back as a literal code block.
The comment form appears before newest-first comments and after oldest-first comments.
Saved content renders through `react-markdown` and `remark-gfm`, without raw
HTML execution. Markdown strings remain the API and persistence contract;
editor documents are not stored. Each saved comment exposes a copy action on
hover or keyboard focus that writes its original Markdown string to the
clipboard. Long text and links wrap within the task
panel, while wide tables and code blocks scroll inside their own Markdown
block. In Desktop, absolute `http://` and `https://` links in descriptions and
comments open through the native system-browser command instead of navigating
the WebView; relative links and ordinary browser builds keep normal anchor
behavior. Vite's `build.license` generates bundled
JavaScript dependency license texts and copyright notices in
`desktop/dist/THIRD-PARTY-LICENSES.md` on each Desktop build; this generated
asset is packaged with the app and is not committed.
The comment form defaults its **Ask an agent** selector to the task assignee,
while typed mentions, explicit questions, and answer-wait semantics remain
daemon-owned. Beside **Send comment**, a secondary **Reply Ok to the question**
action includes the selected mention and posts `Ok` without changing the
selection. It is hidden
as soon as the comment contains text.

### Mailbox

Mail is the only messaging surface. There are two mailbox pages, **Inbox** and
the agent's **Mailbox**, and both render one component, `pages/mailbox/Mailbox.tsx`. It shows one principal's
mailbox: a segmented **Inbox** / **Sent** / **Archive** switch, where Inbox
carries the open letter count from `GET /api/mail/unread`, and **Compose**.
The list is on the left and the selected letter on the right. Below the
`DRAWER_QUERY` breakpoint only one pane shows: the list, or the letter with a
**Back** button. A row shows the sender (the recipient in Sent), the subject
with tags for a kind other than `message`, a notice, and a dead letter
(`dead · <reason>`), a one-line preview, the time, and a dot while the letter is
unread. The letter shows From, To, Received and its state (open, answered,
archived with its note, dead), a line naming the letter it replies to (read
with `mail.show`), and the body as Markdown through the task pipeline, with no
raw HTML. Sent and Archive load more pages with **Load more**.

In the customer's Inbox with open letters the toolbar also shows **Archive
all** (`ArchiveAll`). It asks for a confirmation, then calls
`POST /api/mail/close-all`. The daemon closes every open letter of the
customer in one transaction, also the ones past the loaded page, and the toast
shows the number it closed. On an error the dialog stays open.

Opening an unread Inbox letter marks it read. In the customer's mailbox a read
notice, like a request, stays in the Inbox until **Reply** or **Archive**. In
an agent's mailbox the daemon closes a read notice, so it moves to Archive and
stays open in the right pane; a request stays in the Inbox until **Reply** or
**Archive**. A letter with a string `data.task_key`
shows a **Task** field: the key, the title and the status, for example
`DEV-1 · Ship the release · review`. The field reads the task with the task
drawer's detail query (`taskQueries.detail`), so the title and the status are
the current ones. Until the task loads, or when it does not load, the field
shows the key and `data.task_title`, without a status. Such a letter also
shows **Open** with the task key, which opens the task drawer (`TaskDrawer`) over the
mailbox: the route does not change, the letter stays selected, and closing the
drawer returns to it. The daemon refuses a mail reply to a `task.question`
letter, so such a letter shows no **Reply**. In the customer's mailbox, an open
question shows an answer form under its body (`MailboxTaskAnswer`). The form
has the controls of the task comment form: the **Rich text** / **Markdown**
switch, the editor and **Send files**. It has no **Ask** choice.
**Send answer** posts the text as the customer's comment on the task in
`data.task_key`. The comment resolves the customer's wait, and right after
the comment is stored the daemon closes the letter with `task-comment:<id>`
(see [Task notifications](/docs/architecture/messaging#task-notifications)). The form keeps
one idempotency key for a draft until the comment is posted. A failure keeps
the text and the key, so a retry does not post the comment twice. After the
comment is posted, the mailbox refetches, the task queries refetch, and the
right pane shows the letter as the daemon closed it. The draft lives only while
the letter is selected. Two open questions show **Answer on the task** instead
of the form, which opens the task drawer. The first is a question in an agent's
mailbox, because a comment by the customer does not answer for the agent. The
second is a question from `system:workflow`, because only a status outcome
closes it.
**Compose** opens a dialog
with the recipient, the subject, the text and a **No reply needed** switch: off
sends a request, on sends a notice.

The customer can send an instant letter, which reaches the agent's running
iteration after its current tool call. The form shows a **Deliver to the
current iteration** switch, with a one-line hint under it, only when the
customer writes to an agent: **Compose** to an `agent:*` recipient, in Inbox
and in **Agent → Mailbox**, and **Reply** in Inbox to a letter from `agent:*`.
A reply to `plugin:*` or `system:*` and a reply in **Agent → Mailbox**, which
the operator writes as the agent, have no switch. In a new letter the switch is
under **No reply needed**. In a reply it is under the text. The switch is off
in each new dialog, and `mail.send` or `mail.reply` carries its value as
`instant`. The UI does not check who may send an instant letter. The daemon
refuses one with `instant_not_allowed` or `instant_recipient`, and the toast
shows its message. While the switch is on, a counter `N / 8,000` is under the
text. It counts the trimmed text in Unicode code points, the unit of the
daemon's limit. Over 8,000 the counter changes color and a warning line
appears in a polite live region, so a screen reader announces it once. **Send**
stays enabled. An instant letter has an `instant` tag first in its row in every
box. Its card has a **Delivery** field after **State** that reads
`instant_state`, for example `Instant · delivered to iteration <id> at <time>`.
An empty or unknown state reads `Instant`. A change of `instant_state` sends an
`/api/mail/ws` hint, so the open card updates without a reload.

Every write shows a toast with the daemon's
message on failure and refetches; nothing changes optimistically. The lists
refetch on every `/api/mail/ws` hint for the mailbox's principal (every hint for
the customer) and on every reconnect, through `useMailSocket` in
`hooks/useMailSocket.ts`.

**Inbox** (`/inbox`, `ui/src/pages/mailbox/InboxPage.tsx`) starts with
**Needs you**: the same rows as Home, from every workspace host, with the host
name on each row when there are two or more hosts. Below it is the customer's
mailbox of the page host: no `as` is sent, so the daemon acts as the customer.
The recipient picker lists the host's agents. `?letter=<id>` opens that letter
(`GET /api/mail/<id>`). With two or more hosts the mailbox toolbar has the host
selector; letters of several hosts are not merged into one list. The sidebar's
**Inbox** item carries the customer's open letter count of every workspace
host.

**Agent → Mailbox** (`/agents/:hostId/:agent/mailbox`) is not a tab.
**Diagnostics** and **Settings → Advanced → Other views** link to it.
It has links to **Diagnostics** and **Back to Work** for the same host and agent. It is
that agent's mailbox, read with `as=agent:<name>`, so the operator replies on
the agent's behalf. **Compose** writes from the customer to that agent; the
recipient is fixed. The toolbar shows `batch N · inbox K/M`: N is the agent's
`messages_batch` (letters per iteration), K its open inbox (`messages_pending`)
and M its cap (`messages_max_queue`). A letter over the cap is dead on arrival
and shows in Archive with its tag and **Requeue**. **Clear inbox** opens a
destructive confirmation; confirming posts `/api/agents/<name>/mail/clear`,
which deletes the agent's open letters, and reports how many.
The same action is in **Settings → Advanced → Mail**. The agent header
shows **Inbox full: K / M** when the inbox is at its cap. Settings names the
two fields
**Mail: letters per iteration** and **Mail: maximum open inbox**.

The sidebar mounts one `/api/mail/ws` socket per server. Its frames are
refetch hints, never authority: a hint reloads the typed HTTP response, and a
reconnect reloads unconditionally because the socket replays nothing. A frame
names the letter: `{id, from, to, kind, ts}`. The sidebar refetches its agents
on a hint, so it changes as a letter lands rather than on the next poll.

Beside it, the sidebar mounts one `/api/agent-states/ws` socket per host. Its
frames `{agent, type, ts}` say that an iteration event or a state change
(start, stop, status line, halt, idle stop) happened for
that agent. The sidebar refetches its agents at most once a second
on these hints, and the agent header refetches its status on a hint for its own
agent. While every host's state socket is open, the sidebar polls every 15
seconds and the agent header every 15 seconds as a fallback. A host without the
socket (an older daemon) keeps the 3-second polls. The daemon banner probes
`/api/daemon/status` every 10 seconds.

An agent's **Scripts** view exposes **Exec** for any completed definition —
including a recurring one that stopped after publishing its result — and for an
active recurring definition with no pending or running attempt. Exec queues the
stored command through the ordinary script worker; a recurring definition
resumes its fixed post-completion delay from there while its runs stay quiet.

The Tasks workspace has no inbox of its own: the questions are letters, and
the workspace renders them as one indicator. It reads the customer's Inbox
(`GET /api/mail?box=inbox`) and keeps the `task.question` letters. A small red
indicator on a task row identifies an unread question for that task, and
opening that task marks those letters read, which is the only thing that clears
the indicator in the UI. The unfiltered **Active** view, without a search, also
lists a closed task that still has such an unread question (in an agent's
workspace, one asked by that agent), read by its key, so the question can be
opened and cleared; it leaves the view once read.

A route-independent coordinator watches every configured host. Its source is
`GET /api/mail/unread` for the customer: the open letters counted by sender and
kind. The `task.question` rows from an `agent:` sender are the questions
waiting for the customer's answer, and the coordinator uses them for native
notifications. Reading a question does not close it; the answer recorded on
the task closes the letter. Customer-authored questions do not count. The
**Work** tab badge does not come from this coordinator: it counts the agent's
`needs you` items (see [Agent state](#agent-state)).

Each host watcher treats typed HTTP task and mail responses as
authoritative. The resumable task WebSocket and the mail WebSocket (a
`task.question` hint) supply refresh hints, and the task socket sequence
progress; a hint triggers an HTTP refetch and never mutates attention by
itself. The counts carry no letter ids, so the watcher also reads the
customer's Inbox for the baseline, and again only when an agent's question
count rises. Initial host discovery and recovery both establish a silent
baseline: current questions populate the in-app indicators, but do not replay
native notifications. Observed letter IDs and per-host snapshots exist only in
React memory for the current Desktop session. They are not written to Web
Storage or persisted by the daemon, and current-session ID tracking deduplicates
repeated hints and snapshots.

For a newly observed unread agent question after the baseline, the
coordinator asks the native bridge to show one notification with only
`host_id`, `notification_id` (the letter id), and `task_key` in its activation
payload. Native permission
denial, unsupported notification delivery, and send failures are fallbacks:
they do not alter the authoritative HTTP snapshot or remove in-app attention.
Activation uses the original explicit host, marks the exact letter read,
refreshes that host, and navigates to
`/tasks?host=<hostId>&task=<key>` (the packaged hash route is
`#/tasks?host=<hostId>&task=<key>`), where the task detail is selected. A
failed read does not block that navigation, and an unresolved remote host is
never replaced with local authority.

Task changes arrive over the resumable `/api/tasks/ws?after=<sequence>` socket.
Hints trigger typed HTTP refetches; they never replace authoritative task
responses. A surface opens the socket only once it knows the host's current
sequence, read from the authoritative HTTP snapshot it already loads, so it
never asks the daemon to replay the whole task log. Remote targets map HTTP(S) to WS(S) and put the existing bearer
token in the WebSocket query because browser sockets cannot set an
Authorization header.

Queue settings expose explicit pool membership, edited with the revisioned
pool route, the workflow binding with the statuses of the image, and queue
secrets. The UI does not edit a workflow definition, and it does not infer
phases from title prefixes or assignee. Operator history remains available after completion. See
[Task workflows](/docs/task-workflows).

### Agent workspace

#### Agent state

The sidebar row and the agent header show one derived
state. `deriveAgentState` in `ui/src/lib/agentState.ts` computes it in the UI.
The first state that matches wins:

| State | When |
| --- | --- |
| `error` | the agent state is `error` or `failed`, it has a `halt_reason` whose `halt_kind` is not `idle_limit`, it has an `error_reason`, or a budget is exhausted. The state carries the reason. |
| `needs you · n` | n is more than 0 (see below) |
| `working` | the agent state is `running`; the elapsed time starts at `current_iteration_started_at`. The state carries the `state_reason`, such as `waiting for agent command`, when the agent has one. |
| `off` | the agent is disabled |
| `idle` | any other case |

n counts the agent's tasks (assignee `agent:<name>`) that `needsYouTask`
selects, plus the open `task.question` letters from `agent:<name>` about a task
that is not already counted. One task counts once. A task that waits on a
script, or that is in the initial customer status (for example `backlog`),
never counts. An `idle_limit` halt is the loop stopping as configured, so it is
not an error; the header shows its reason in muted text.

The `needs you` state also records whether the agent state is `running`. The
pill shows the state; the dot of the sidebar row and of the agent header
(`agentDotTone`) shows only whether the agent runs: red for `error`, green for
`working` and for `needs you` while the agent runs, and gray in every other
case.

The data comes from the shared "needs you" read (`NeedsYouLive` and
`useNeedsYou`) that also serves the sidebar counts and Home: each host's active
tasks and the user's inbox, polled at the sidebar interval. The state adds no
request per agent and no API change. A host that does not answer gives its
agents no `needs you` pill.

#### Agent header

The header has three lines on every tab:

1. The state dot, the agent name, and the buttons **[primary]**,
   **Stop** or **Start**, and `⋯`.
2. One sentence about the state:
   - needs you: "Waiting for you: \<status, or 'a question'\> for \<KEY\>
     (\<age\>)", or "Waiting for you: n things" when n is more than 1;
   - working: "Working on \<Goal KEY\> since \<HH:MM\> · run \<n\>", or
     "Working since \<HH:MM\>" without a Goal task, followed by
     " · \<state_reason\>" when the agent has one;
   - idle: "Idle. Give it a task.";
   - off: "Off. Start to let it work on tasks.";
   - error: the reason, in red.
3. In muted text: `harness · model · effort` (only the values that the harness
   reports), the folder, cut from the left so its last names stay readable,
   and "$x today" when the agent has budget limits or spent money today.

**Inbox full: n / max** and the reason of an `idle_limit` halt show under the
sentence when they apply.

The primary button depends on the state:

| State | Primary button | Action |
| --- | --- | --- |
| needs you | **Answer** | opens `…/work?answer=<first KEY>`, which scrolls to that task's Needs you card and focuses it |
| working, idle | **Give task** | opens `…/work?give=1`, which focuses the composer |
| off | **Start** | starts the agent; the header then shows no second **Start** button |
| error | **Restart** | restarts the agent |

The second button is **Stop** when the agent is on and **Start** when it is
off. The `⋯` menu (**More agent actions**) has these items:

- **Run once…**: the manual iteration dialog (see
  [Agent terminal](#agent-terminal)). It shows only when the agent is on and
  its image is not `bare:latest`.
- **Force-stop current run**: stops the current iteration or session after a
  confirmation dialog.
- **Open folder in VS Code**: only for the local host and for SSH hosts whose
  alias resolves.
- **Clone**: opens the New agent dialog with this agent as the clone source.
- **Pin** or **Unpin**: the same pin as the sidebar.
- **Settings**: opens the agent's Settings tab.
- **Diagnostics**: opens `…/advanced`, starting with **Prompt**.

The header has no state pill, host label, image chip, Goal link, working
directory row, or budget line. Daily, weekly, and monthly limits are in **Settings →
Spending limit**. The hourly limit is under **Advanced**.
Below 1200 px the sentence and the muted line wrap, and the buttons take a row
of their own.

#### Tabs and routes

The agent workspace has four tabs; there is no server row above them:

| Tab | Route | Content |
| --- | --- | --- |
| **Work** (default) | `/agents/:hostId/:agent/work` | see [Work tab](#work-tab) |
| **Terminal** | `/agents/:hostId/:agent/console` | the live terminal |
| **Activity** | `/agents/:hostId/:agent/activity` | see [Activity](#activity) |
| **Settings** | `/agents/:hostId/:agent/settings` | the agent configuration page (component `AgentConfigurationTab`), headed **Settings** |

The **Work** tab carries a badge with n of the `needs you` state, labeled "n
waiting for you". **Settings → Advanced → Other views** links to **Open
mailbox**, **Prompt preview**, **Context**, **Files**, **Scripts**, **Full
audit**, **Raw usage**, and **Raw settings**. These open `…/mailbox` or
`…/advanced?view=…`. These routes are not tabs. There is no Autopilot tab.

**⋯ → Diagnostics** opens the same `…/advanced` route from every agent tab.
The page has the title **Diagnostics** and offers **Prompt**, **Context**,
**Files**, **Scripts**, **Full audit**, **Raw usage**, **Raw settings**, and **Mailbox**.
**Mailbox** opens the existing `…/mailbox` route. **Back to Work** returns to
`…/work` for the same host and agent, including when a direct link opened the page.
Existing `…/advanced?view=…` links keep their selected view.
Opening Diagnostics or Mailbox does not run a script, send a letter, or clear an inbox.

These routes redirect:

| Route | Opens |
| --- | --- |
| `…/tasks` | `…/work`, with the same query (`?task=`) |
| `…/configuration` | `…/settings`, with the same query (`?view=`) |
| an unknown tab, for example `…/autopilot` | `…/work` |
| `/agents/:hostId/:agent` | `…/work` |
| `/terminals/:hostId/:agent` | `…/work` |
| `/agent/:name/settings` | `…/settings` |
| `/agent/:name` | `…/work` |
| `/agent/:name/logs`, `/agent/:name/usage` | `…/activity` |
| any other `/agent/:name/<tail>` | `…/advanced?view=<tail>` |

A legacy `/agent/:name` route opens the agent on the active host.

Agent routes include the explicit host id, and a `?host=` on
a page names its host; both fail closed rather than silently falling back to
local.

#### Work tab

The Work tab (`ui/src/pages/agents/work/AgentWorkTab.tsx`) has its own layout.
It does not use the Tasks workspace, so it has no `Active | Done | All`
segment, no **Filters** or **Queue** menu, no **My tasks** or **Waiting for
me**, no agent chip, no **Columns**, no refresh button, and no tree or table
columns. Top down, it shows:

1. The composer (`TaskComposer.tsx`), one line with the placeholder "Give
   \<agent\> a task…", a **Give** button, and **Details**.
2. **Needs you (n)**: one Needs you card for each item of the agent's
   `needs you` state, the same items that the tab badge and the header count.
   Each button opens the existing task drawer on the agent's explicit host.
3. **In progress (n)**.
4. **Queued (n)**.
5. **Done (n)**, with **Search completed tasks…** and the **Last 7 days / All time** period selector.

The composer works like this:

- Enter, or **Give**, creates a task with the typed title and priority P2.
  Each create sends an idempotency key, so a retry after a lost response does
  not make a second task.
- The queue is the one remembered for this agent in
  `tasks:new-task-queue-by-agent:v1` (a JSON object from server to agent name
  to queue prefix) while that queue exists, else `TASK`. A create saves the
  queue in that record and in `tasks:new-task-queue:v1`.
- **Details** reveals the queue, the priority, and a description editor.
- For a flexible queue, the request sets the assignee to `agent:<name>`.
- For a queue bound to a workflow, the request has no assignee, because the
  daemon refuses one (`workflow_managed`). The composer shows the note
  "Dispatched by the \<name\> workflow; a pool member takes it". After the
  create it shows the line "\<KEY\> dispatched by the \<name\> workflow",
  which opens the task drawer.
- When the agent is off, the button reads **Start & give**. It creates the
  task and then starts the agent. If the start fails, the task stays and the
  composer shows the error.
- When the agent's Goal setting is off, the composer shows "Goal is off: this
  agent does not pick up tasks. Turn it on in Settings", with a link to
  Settings. The create still works.

The rows come from `listTasks` with `assignee=agent:<name>`, one read with
`status_view=active` and one with `status_view=closed`, through the shared task
queries (`useAgentWork.ts`). The task event stream keeps them fresh. A task
listed in Needs you is not repeated in the other sections. Queued
holds the active tasks in the `open` category and the tasks in their
workflow's initial status (`workflow_initial`). In progress holds the other
active tasks. Done defaults to closed tasks from the last seven days. **All time**
shows every closed task in the same rows and selects the same period for row costs.
The search box filters Done locally by key and title. Changing the period keeps the query.
An empty result names the selected period and distinguishes no tasks from no search matches.
The search and period controls have the same height. Their group wraps below the heading
on a narrow panel, with the search taking the remaining space beside the period.

A row shows the key, the title, the status in words (`statusWords` in
`workModel.ts`), the age, and the cost from the task activity report when it
is known. The status words are "Not started" for a task in the initial
status, "Waiting for you", "Paused", or "Waiting on a check" by `waiting_on`,
else the workflow status humanised or the flexible label. A Queued row of a
task in its workflow's initial status has one button per item of its
`workflow_outcomes`. The first outcome whose target is not terminal comes
first, as the primary button. An outcome named `start` reads **Start**, and
the others read "\<outcome\> → \<status\>". A button sends the advance
through `useWorkflowAdvance`.

A row click opens the task drawer. The key and title of a Needs you card form
one button that opens the same drawer. The card's answer fields, outcomes, and
links work independently. Opening the drawer sends no answer or outcome.
Closing it restores focus to the opening button and keeps the card's draft.
The tab reads these query parameters:

| Query | Effect |
| --- | --- |
| `?task=KEY` | opens that task in the drawer |
| `?answer=KEY` | scrolls to that task's Needs you card and focuses it |
| `?give=1` | focuses the composer |

#### Needs you card

`NeedsYouCard` (`ui/src/pages/tasks/NeedsYouCard.tsx`) serves the Work tab and
the Needs you lists on Home and Inbox when a task row is expanded. They load
it lazily. Work supplies the optional action that opens the drawer from the
key and title. The drawer uses
`TaskDecisionPanel` plus the existing comment form. The card shows:

- the key, the title, the status in words, and the age;
- the open question, as Markdown: an unresolved wait that addresses the
  customer and does not come from `system:workflow`;
- for a customer status of a workflow, the sentence "\<agent\> waits for your
  decision in \<status\>.", then the artifacts to review. These are the
  artifacts that the step into the status required, then the artifacts that
  its outcomes require, each with its latest value. Each artifact is
  collapsible, the first one is open, and the value renders as Markdown;
- one **Message** box;
- for a customer status, one button per outcome, labeled "\<outcome\> → \<next
  status\>". A button whose outcome misses an artifact is disabled, and its
  title names the artifact. The advance carries the message and `from`, and
  goes through the `useWorkflowAdvance` hook, the same path as the Outcomes
  block of the workflow panel;
- for an open question, **Send answer** and **Reply Ok to the question**. Both
  post a customer comment, which resolves the wait. **Reply Ok to the
  question** shows only while the message box is empty. **Dismiss question**
  calls `POST /api/tasks/{key}/waits/dismiss` (`tasks.waits.dismiss`): it
  closes the question without a comment;
- for a paused task, the pause reason with **Continue**, **Release holder**
  (pool status only), and **Cancel task**.

### Host workspaces

A workspace is a named, independent list of registered hosts in one app
window. Settings → Hosts has a **Manage workspaces…** button. When there are
two or more workspaces, the titlebar shows the current one after the product
name; its menu lists them with their host counts and a check on the current
one, followed by **New workspace…** and **Manage workspaces…**. Below 640 CSS
pixels the titlebar shows the menu's icon only.
Choosing a workspace narrows the agent list, the hosts line, the search, the
Tasks and Inbox counts, Home, and the host of Tasks, Inbox, Activity, Metrics,
Library and Settings to that workspace's hosts, so an empty
workspace shows no agents. The page stays open after the pick. When its
`?host=` names a host outside the picked workspace, the page drops its query,
which also named a task or a letter of that host, and shows a host of the
workspace. An agent or a team on a host outside the picked workspace closes
and Home opens. Home, Tasks and Inbox
of an empty workspace show `<name> has no agents yet` with a **Manage
workspaces** button. A link that names its host, such as a desktop
notification, still opens that host when the current workspace does not hold
it. Polling continues for
every host, so the manager can show each host as ready or offline, and agents
on hosts outside the current workspace keep running: a workspace filters the
window, it does not isolate hosts. Agents and tasks live on their daemon, so a
host in two workspaces shows the same agents and tasks in both.

**Default** is built in and cannot be renamed or deleted. A host may belong to
several workspaces. A host that no workspace lists, such as the local daemon or
a host registered before workspaces existed, is in Default. **Add host** puts
the new host in the current workspace only, for SSH and HTTPS alike; adding the
same alias or URL again makes a second host entry. The manager dialog creates a
workspace (Enter or **Create workspace**; blank names are ignored) and selects
it, and renames a custom workspace as its name is typed without ever saving a
blank one. **Add to…** and a click on a target workspace add a host there and
keep it in the current one. **Remove** takes a host out of the selected
workspace only; a host left in no workspace returns to Default, so the manager
offers no **Remove** for a host that only Default holds. **Delete workspace**
asks inline; its hosts in no other workspace return to Default, and deleting
the current workspace switches to Default. **Remove host** in a host's menu
removes the host from the app and so from every workspace.

The state is the WebView localStorage record `app:workspaces:v2`:
`{version: 2, workspaces: [{id, name, hosts: [hostId]}], active}`, where the
first entry is Default. When it is missing, the version 1 record
`app:workspaces:v1` (`{version: 1, workspaces: [{id, name}], hostWorkspace:
{hostId: workspaceId}, active}`) is read once: each host keeps its one
workspace, and a host without an entry stays in Default. The version 1 record
is left in place. The state is local to one app installation and is not stored
by any daemon, because hosts are the set of daemons rather than something one
daemon owns. Malformed or unavailable storage falls back to Default only;
unavailable storage keeps changes until the window closes.

### Tasks across hosts

In a workspace with two or more hosts, `/tasks` without `?host=` shows the
tasks of every host of the workspace (`AllHostsTasks`), and the Host selector
reads **All hosts**, its first item. A pick of a host adds `?host=` and shows
that host alone; a pick of **All hosts** drops `?host=` and `?task=`. A link
that names its host, such as a sidebar host heading or a desktop notification,
still opens that host. With one host, `/tasks` shows that host as before. An
old `?view=all` URL opens `/tasks`.

The toolbar is the one-host toolbar. The search, the status, and the queue,
assignee and **Waiting for me** filters apply to every host. The Queue menu
lists the queues of every host with their summed counts, and the Assignee
menu lists the agents of every host; **My tasks** and **Waiting for me** name
each host's own customer. **Manage queues…** is not offered, because queues
belong to one host. Below one table header, each host's rows form a group
under the host's name and row count, in sidebar order. Each group reads its
host's daemon below its own `ApiProvider` (`HostTasksSection`, which reuses
the one-host data and actions), so trees, drag and drop, priority changes,
child tasks, unread question marks and live updates stay within the host. A
group without rows is hidden. A host the sidebar cannot reach shows
`unavailable` and is not asked; a host whose read fails shows the error under
its name. When every group has loaded and none has a row, the table reads
**No tasks match this view.** A row opens the task drawer on the task's host.
**New task** shows a **Task host** selector before the queue; the queue list
is the picked host's, starting with the queue filter or that host's remembered
queue. No host is marked current in the sidebar while every host is shown.

### Switching agents and reconnects

Selecting another agent in the sidebar while an agent workspace is open keeps
the tab that is currently open and shows the new agent in it, so the same view
answers the same question about the next agent. An unknown tab still falls back
to Work, and a selected task in the `?task=` query is dropped because it belongs
to the agent being left. A sidebar agent selected from any other page opens on
Work. A freshly created agent opens on Terminal. Start and Stop are in the
agent header. The empty Terminal panel also has a **Start** button.

When a known explicit server route temporarily loses its tunnel or its
authoritative aggregate refresh fails, the Desktop retains its last successful
server and agent snapshot in React memory rather than flashing the whole pane
to an error. The live host badge and a local status message identify the
unavailable/reconnecting state; that host's agent controls and cached sidebar
agent rows are read-only until a successful refresh for the same host replaces
the snapshot atomically. Cached data is never persisted or used as an API
target, other server navigation remains available, and a missing host still
fails closed rather than falling back to local authority.

A reconnect never remounts a server page. An SSH host loses its endpoint while
its tunnel reconnects and comes back on a new local port. Neither change is
part of a page's identity: Tasks, Workflows, Stores, the Settings pages and an agent's Settings tab
keep their loaded data, the open task, filters, scroll position and every
unsaved draft. The route boundary keeps one tree shape and only dims the page
and makes it inert under a single status line. A host object keeps its
identity until one of its fields changes, so the sidebar poll does not
restart page loads.

While the host has no endpoint, background loads are skipped rather than
failed. When the new endpoint arrives, each page re-reads once in place:
the task list, the open task, the agent header, the agent's Settings and Mailbox. A
background read that cannot reach the host (`host_not_ready`,
`network_error`) keeps the last data and shows no toast, because the host
header in the left panel already reports the host as offline with its error.
An explicit action such as **Save**, **Create** or **Send**
still reports its failure. Its draft stays in the form, ready to send again
once the host is back. Drafts live in tab memory only and are not queued for
later delivery.

The agent's Settings tab has four groups in order:

- **Model**: coding tool, model, and effort.
- **Working folder**: the current path and **Change…**, available while the
  agent is stopped. The editor includes **Create directory if missing**.
- **Autopilot**: **Only when given tasks or messages**, or **Also every** with
  an interval in minutes. **Stop a run after** sets the soft timeout in
  minutes, with `0` for no limit. **Interactive terminal** is here too.
- **Spending limit**: **Day**, **Week**, and **Month** USD limits, with the daemon's current
  spend beside each. `0` means no limit.

**Advanced** starts collapsed. It contains **Image**, **Schedule and
timeouts**, **Goal**, **Mail**, **Hour budget (USD)**,
**Environment**, **Retention and cleanup**, and **Other views**.
Schedule and timeouts holds the schedule builder, hard timeout in seconds,
timeout and error policies, idle limit, and AI inactivity timeout.
Its next scheduled start comes from the daemon and follows Save changes.
A saved schedule can start runs even when Autopilot has no timer interval.

Below Advanced, **About** names the image and host. The image links to the
Library. **Danger** contains **Delete agent**. Start, Stop, and Restart stay
in the agent header and apply immediately.

**Search settings…** filters whole sections by their static titles and field descriptions, without regard to letter case.
Every query word must occur in one section. Field values, including secrets, never enter the search.
Matching Advanced sections and the working folder editor open temporarily.
Clearing the query restores the full form and the previous disclosure state. Whitespace alone does not filter.
No matches shows a message and **Clear search**. Hidden sections and editors stay mounted, so their drafts remain.
Search and disclosure changes save nothing. The sticky **Save changes** row stays available for hidden edits.

**Schedule** is a builder for the agent's `RRULE` (see
[Schedule](/docs/architecture/iteration-loop#schedule)). You select a mode and fill
in its fields: **None** (no schedule), **Every N minutes / hours**, **Daily**
(one time), **Weekly** (days and one time), **Monthly** (a day of the month or
the last day, and one time), **Once** (a date and a time), or **Custom RRULE**
(a text field for any rule). The builder shows a one-line summary and the rule
it sends. Times are in the time zone of the daemon host, not of the browser.
When the page loads a saved rule, the builder selects the mode that builds
exactly that rule. If no mode does, for example a rule with two times or with
`UNTIL`, it selects **Custom RRULE** and shows the rule unchanged. A rule you
do not edit is not marked **Changed**. When you select another mode, the
builder drops the saved `DTSTART`, and the daemon starts the new rule at the
current minute.

Every editable field belongs to one page-wide draft. A field is dirty when
its normalized draft differs from the value last loaded. The field shows
**Changed**. A sticky header at the top lists the unsaved count and groups,
with **Reset** and **Save changes** while edits exist. The Advanced disclosure
also counts its unsaved edits. Closing it keeps those drafts.
**Reset** drops every draft. **Save changes** first validates every changed
field in the browser and sends nothing while any is invalid. It opens
Advanced or the folder editor when needed, clears a blocking search, and focuses the field.
Then it sends only changed fields through the existing per-field endpoints.
Requests run serially in the existing order, with harness before model and effort.
The four budget limits and the two retention limits each save as one request.
It stops at the first failure without
sending the fields after it: acknowledged fields adopt the daemon's canonical
values after a reload, while the failed field (with the server's reason beside
it) and the ones never attempted stay dirty drafts, so the next Save sends only
them. There is no batch endpoint, so a Save is not atomic. Harness and
Interactive are saved with the page like every other field; they take effect the
next time the agent starts and never restart it. **Create directory if
missing** is saved with the working directory as one request: when it is on,
Save sends the path with `create: true`, and the daemon makes a missing
directory before it validates the path. After a successful Save the switch is
off again.

For a stopped agent, the working directory is edited with the selected host's
directory autocomplete. Saving changes the CWD used by the next launch; it does
not move files or start, stop, or restart the agent. Active agents show the
current CWD read-only until they are stopped. Remote agent reads, directory
suggestions, and saves all use the host identified by the agent route rather
than whichever daemon was previously active. Refreshing live agent, image or
host status does not replace an unsaved draft; the draft is discarded only when
the agent or the host changes. The agent image is a draft field too; **Copy
digest**, **Cancel pending** and **Retry** of a failed pending assignment stay
immediate actions in an actions row that says they are not part of Save.

Model and effort use the same grouped suggestions as agent creation, for the
agent's host and the selected harness.

**Advanced → Schedule and timeouts** exposes the positive **AI inactivity
timeout** in seconds,
defaulting to 1800 (30 minutes) per agent. When a running iteration exceeds it without an
attributed AI-proxy request, the daemon reports `state=error`, which the agent header
shows. The controls remain enabled because this
signal does not stop the loop or iteration; the next request restores
`state=running`. Ordinary creation starts at 1800 seconds, while Clone preserves
the source agent's configured value.

The **Advanced → Mail** section uses that same draft contract for the
positive whole-number `messages_batch` and `messages_max_queue` fields.
New-agent drafts use a maximum queue of 100, while Clone keeps the source
agent's configured value.

Settings also renders the daemon-authoritative per-agent USD budget
projection. The daily, weekly, and monthly fields are in **Spending limit**. The hourly
field is under **Advanced → Hour budget (USD)**.
Each pairs current spend with an editable limit, where zero means unlimited.
All four limits save in one request against the explicit agent-route host.
Older daemons that omit the projection show neither budget section.
The agent state uses the same projection: an
exhausted period makes the state `error`, with the reason **Out of budget:**
and the exhausted periods. The header's "$x today" also comes from it. The
browser never recomputes spend. Older daemons simply omit the additive
projection.

The workspace header also consumes daemon-authoritative message status. When
`messages_queue_full` is true it displays
**Inbox full: pending / limit** in destructive styling; it never
recomputes queue state in the browser. The normal status refresh
removes the indicator after processing or clearing lowers the queue.

When the daemon reports a halt reason for the agent, the header shows it on
every tab, so a loop that stopped before any iteration existed (a failed image
activation, for example) is visible. A halt whose `halt_kind` is not
`idle_limit` makes the state `error`, and the reason is the header sentence in
red. An `idle_limit` halt is not an error: its reason is a muted line under the
sentence. Without a halt, an `error_reason` from the daemon is the error
reason. The reason shows whether or not the agent is started, because a
stop-policy, idle-limit, or launch-failure reason matters exactly when the loop
is off.

The common agent list can be hidden and restored throughout the hierarchy. On macOS the
main Tauri window retains native traffic lights under an overlay titlebar, and
the sidebar icon is immediately after their reserved area in the global
toolbar, followed by the product name. The search field, the **?** menu, and
the theme icon are the other titlebar controls. Empty toolbar space is draggable, while daemon status banners remain
below the titlebar so they never cover the native controls. The shared
persisted sidebar state drives both that control and the server/agent shell. Its
width and hidden state persist in the WebView localStorage record
`terminals:sidebar:v1`; the first read after upgrading adopts the sidebar saved by
the removed terminal canvas under `terminals:workspace:v1`. The 72px gap kept
for the traffic lights exists only in the Desktop app.

### Compact screens

Below 1024 CSS pixels (Tailwind's `lg`) the window is compact: phones and
most tablets. Below 768 CSS pixels (Tailwind's `md`, the `DRAWER_QUERY` of
`useMediaQuery`) the agent list takes no room beside the island. The
titlebar's sidebar toggle becomes a **Open menu** button that opens the same
sidebar as a drawer (**Navigation**) from the left, at most 85% of the width.
The titlebar search field is hidden there, and the drawer has its own
**Search agents** field at the top. The drawer opens
without focus in **Search agents**, so a phone does not raise its keyboard;
the first Tab moves focus into it. From 768 to 1023 CSS pixels the agent list
stays a column, and the titlebar's **Hide agents** / **Show agents** toggle
collapses it as on a wide window, saved in `terminals:sidebar:v1`. Picking an
item, an agent, a host or a team, **New agent**, **Add host…**, editing a host
or cloning an agent closes it, and so do a tap
outside, Escape, and any route change, Back included: the drawer belongs to the
history entry it opened on. A window that grows past 768 CSS pixels drops it, so
it does not come back when the tablet turns again. It has no resize handle and
is never stored:
the wide layout's width and hidden state in `terminals:sidebar:v1` stay as
they were.

Other compact rules:

- The agent header wraps instead of overflowing. The folder in the muted line
  is cut from the left with the full path in its tooltip, and the primary /
  Start or Stop / `⋯` buttons take a row of their own under the sentence, so
  they never cover it.
- The agent tabs and the Settings navigation scroll
  sideways with no visible bar, and the current tab scrolls into view. The
  Settings navigation is a strip above the page instead of a column.
- Below 640 CSS pixels (`sm`) the
  task table shows only `Key`, `Task` and `Status` at fixed widths, and the
  Columns menu, the column move grips and the resize handles are hidden. The
  saved column
  layout `tasks:columns:v1` is not changed; priority stays in the task's
  detail. The 96px `Key` column indents the tree 6px per level, for 3 levels
  at most, so a queue marker and the start of the key stay visible at any
  depth. Wider screens keep 20px per level, for 6 levels at most. The
  `in KEY` text of a parent link is visually hidden, but a screen reader still
  reads it.
- Dialogs keep a 16px margin on each side, and two-column dialogs and editors
  (the workspace manager, the image source editor) stack.

`ui/tests/responsive.pw.ts` checks these at 360×800, 390×844, 820×1180,
1024×700 and 1180×820 against an isolated daemon: no visible element may end
past the right edge of the window unless it is inside its own horizontal
scroller, the header controls must not cover the agent's details, and the
agent list must be a drawer exactly when the window is compact. At 1024 CSS
pixels and wider, every toolbar marked `data-toolbar` on Tasks, Inbox, and
the Library must keep its children on one row, and the sections of Home must
not overlap. Toolbars move secondary controls into a menu instead of
wrapping.

**Send files**, Attach, and terminal file drops all upload through the selected
server's streaming `PUT /api/files/raw` endpoint, with a 1 GiB per-file limit.
The browser sends each `File` as the raw request body instead of building a
base64/JSON copy. Uploads have no agent destination: files live in the server's
shared files directory and the returned absolute paths are inserted into the
corresponding draft or reported when no terminal is available. Terminal retains
its explicit host target.

### Agent terminal

The agent Terminal tab mounts xterm.js and opens
`GET /api/agents/{name}/terminal`. Binary WebSocket frames carry PTY bytes;
text frames carry resize messages. A host or agent route change tears down the
old socket and dials the newly selected target without stopping the tmux
session.

The header owns the agent's work status. Terminal does not repeat Working,
Idle, Off, or Starting. An interactive agent can keep a usable terminal while
idle, disabled, or waiting for the customer. Opening the tab only attaches a
client. It never starts the agent.

Before session presence is known, the panel says "Checking session…" and hides
the terminal surface and toolbar. The mounted terminal still receives bytes
and measures its size. A WebSocket open event does not prove session presence.
The first nonempty binary frame confirms the stream and reveals the terminal.
Bytes that arrive before the terminal mounts wait in memory until it attaches.
An open stream without bytes remains in the neutral checking state.

Confirmed absence shows "No terminal session. Start the agent, or turn on
Interactive terminal in Settings → Autopilot." The workspace remembers this
result across tab switches in memory, separately for each host and agent.
A successful Start, Restart, or Run once, or a new iteration identifier, resets
that result. Reloading the application also starts a new session check.
Transport errors keep the last confirmed screen and show "Connection lost.
Reconnecting…" while the client retries. They never establish absence.

A non-interactive agent shows "No interactive terminal. Enable it in Settings
→ Autopilot." with the Settings link, file drop target, and **Send files**.
It does not open a terminal socket.

The toolbar under the terminal has **Send files**, **Compose**,
**Scrollback**, a **Keys** toggle, and the `?` help. **Keys** (with
`aria-expanded`) shows or hides the hotkeys **Esc**, **Enter**, **Ctrl-C**,
**↑**, and **↓**. Keys starts expanded in the Android build and collapsed in
other builds. The help text starts with: "Terminal is for working with the
agent by hand. For work it should carry out on its own, give it a task in
Work; it runs it when it is on." It also explains that direct terminal input
is not recorded in a task.

In the Terminal tab, explicit `http://` and `https://` text in terminal
output opens in the operator's default browser on **Command-click** (the `Meta`
modifier); this is a Desktop capability and does nothing in a plain browser.
The Android app has no Command key, so there a tap on the link opens it. An
ordinary click never opens anything and keeps xterm's own focus, selection and
mouse behaviour untouched. Nothing else is actionable: file paths, `file://`,
`javascript:`, `data:`, custom schemes, protocol-relative and bare-host text are
not even rendered as links, and the URL is parsed and its scheme re-checked
natively before anything is launched — the terminal matcher and the WebView are
not the authorization boundary. A link that cannot be opened reports a fixed
message that never contains the terminal line.

The Terminal tab toolbar exposes **Scrollback**. It sends tmux's own
copy-mode entry sequence (prefix `C-b`, then `[`) over the existing byte socket, and the toolbar then shows a persistent
**Viewing scrollback** status, **Page back** / **Page forward** controls, and an
**Exit scrollback** button. Live keystrokes are paused while tmux is in
copy-mode; press `q` in the focused terminal or use **Exit scrollback** to
return to live output. Every control is a labelled button reachable by keyboard.
Because the browser has no authoritative tmux mode event, the status describes
the state Tariboy *requested*, not a verified tmux mode, and it is cleared
whenever `q` is typed in the terminal, **Exit scrollback** is used, the socket
closes, the terminal identity changes, the session becomes absent, or the tile
unmounts — leaving copy-mode any other way still strands the status, notably via
`Escape`, which cancels under tmux's default emacs table (including from the
toolbar's own **Esc** hotkey) but only clears the selection under `copy-mode-vi`,
so the browser cannot infer it. Entering and leaving scrollback are both
announced through a status region that stays in the DOM either way — a live
region that unmounts announces nothing — and leaving via **Exit scrollback**
returns keyboard focus to the **Scrollback** control, while leaving with `q`
keeps focus in the terminal. tmux mouse reporting stays off, so wheel and drag input continue to
belong to the inner harness TUI.

What Scrollback browses is the tmux **pane history**, not xterm scrollback, and
it is bounded: the shim sets each managed session's `history-limit` to 10,000
lines (tmux's own default is 2,000), so older output is discarded by tmux and
cannot be recovered from the browser. Nothing about the history is persisted by
the UI.

The agent header's `⋯` menu has **Run once…**, only while the agent is enabled
and not `bare:latest`, for interactive and non-interactive agents alike. It
opens the **Run once** dialog, whose optional, memory-only one-shot text is
sent to the route-selected host and affects only the newly requested iteration.
Run once does not start the agent or persist the draft. A successful request closes
the dialog and, when the Terminal tab shows an interactive terminal, reconnects its
startup handling; a rejected request keeps the dialog and the draft for retry.

**Settings → Danger → Delete agent** opens an in-app confirmation dialog.
It names the agent and warns that its durable data is also removed. Confirm sends the
existing `force=true` and `purge=true` request. While that request is pending,
the dialog cannot be dismissed or submitted again. The workspace returns home
only after success; on failure it keeps the dialog open, restores its controls,
and reports the error so the operator can retry. **Force-stop current run** in
the `⋯` menu is a separate action. It asks for confirmation in an in-app
dialog, stops only the current iteration or session, and does not delete the
agent or its durable data.

An agent's **Advanced → Retention and cleanup** section edits its override of
the server-wide iteration defaults with the page Save: each field shows
`0 = server default (N)`, and the block lists the effective limits and that
pruned iterations are archived with their database rows first.

Secrets in **Advanced → Environment** are write-only. The section lists key names
only. Removing a key and adding a key and value are page drafts applied by
Save: a removal is shown as **Will be removed** until then, and a new value
lives only in tab memory, is sent in a POST body and never in a URL, is never
rendered, and is cleared once the daemon acknowledges it.

**Preview cleanup** and **Prune now** stay immediate actions outside Save.
The in-app retention prune is guarded by a confirmation dialog that names
the operation as permanently destructive and bounds it to the current
retention policy. Confirming dismisses the dialog and issues the real,
non-dry-run prune; while it is in flight the destructive action is disabled
and cannot be issued twice. A failure is reported beside that action inside
the bounded destructive section, not in the dialog, so the operator can
read it and retry. Previewing what the policy would remove stays a
separate, unconfirmed action.

Terminal connection outcomes are intentionally distinct:

- `4404` is retried for a five-second startup grace because the agent engine and
  shim socket can become ready shortly after Start returns;
- `1000/eof` means the attached PTY ended and stops immediately;
- abnormal transport closes retry with capped exponential delay while the view
  remains mounted.

The Desktop SSH host dialog also keeps transport connectivity separate from
the result of the current provision or update operation. It maps native phases
into six ordered user-facing steps and retains a failed update result even if
rollback restores a healthy old tunnel. Native stdout and stderr events are
bounded diagnostic output, not lifecycle results; only an explicit error event
or a failed host runtime state terminates the operation. Raw process output is
collapsed under **Technical details**, while the main flow renders one
actionable error and one primary next action.

`DaemonProvider` also exposes `daemon_status.app_version` to both host-list
surfaces. Their compact Update action is derived only from a confirmed mismatch
between that bundle version and the non-empty persisted/runtime remote daemon
version. Unknown versions fail closed without an update indicator; the host
editor retains its explicit manual update action.

See [Development](/docs/development#react-ui) for source and generated-artifact
verification.
