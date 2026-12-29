# Tariboy web UI

Run commands from `next/` with Node.js 24 and npm. One `npm ci` installs the UI, design system, TypeScript clients and shared tools from `package-lock.json`. Make runs it automatically when dependencies are missing or a manifest changes. Start each preview in its own terminal.

| Command                           | Result                                                                                                                     |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `make ui-dev`                     | [Threads](http://127.0.0.1:32782/w/default/threads) with hot reload. Set `UI_PORT` to change the loopback port             |
| `make ui-playground`              | [Workbench with fixtures](http://127.0.0.1:32781/playground?scenario=multiple-servers)                                     |
| `make ui-build`                   | Static application in `ui/out/`                                                                                            |
| `make ui-storybook`               | [Design system](http://127.0.0.1:6006/?path=/story/overview--library) with individual controls, forms and workspace states |
| `make ui-mockup`                  | [Interactive Next.js mockup](http://127.0.0.1:32783/)                                                                      |
| `npm run build:storybook -w ./ui` | Static catalog under `ui/storybook-static/`                                                                                |
| `npm run build:mockup -w ./ui`    | Next.js build under `ui/mockup/.next/`                                                                                     |
| `npm run start:mockup -w ./ui`    | Serve the built mockup on port 32783 after stopping its development server                                                 |

The application opens Threads. External web links in replies open in a new browser tab. No daemon is required for an empty workspace. The mockup and Storybook use in-memory examples. Reload to reset them.

For direct links, serve `ui/out/index.html` at `/` and under `/w/`. Preserve the path in the browser so the client can restore the screen. Keep missing assets and service routes separate from this fallback.

## Loading states

Open [Patterns / Loading](http://127.0.0.1:6006/?path=/story/patterns-loading--try-it). Pause at a phase, change the draft or model, then resume to check the transition. The delay only affects these stories.

Use `Skeleton` with a descriptive label for unknown rows and `Choice placeholder` for unknown values. Keep results visible during refresh within the same workspace and profile. Validate actions against the current response. Set `busy` on the affected `Choice`, `Button`, `IconButton` or `SendButton`. Keep the action name stable. `Spinner` is decorative and needs an adjacent status or a named control. Use explicit messages and recovery actions for failures.

## Playground

Run `make ui-playground` and open [Threads](http://127.0.0.1:32781/playground?scenario=studio&view=preview). The real Workbench and Threads screens use in-memory RPC clients. No daemon, model or stored server credentials are needed. Both servers start with the same thread ID. Use **Disconnect B** to leave Studio A available, then **Reconnect B** to continue with the same profile and draft. Reset returns to the initial list, discards workspace changes and drafts, and cancels pending fixture replies. **Hide controls** gives more room to the Workbench.

Choose a scenario in the panel or change the `scenario` parameter in the entry link. Thread links keep the selected scenario. Back and Forward restore the scenario in the address. Switching scenarios or reloading starts with fresh fixtures, so only seeded threads survive a reload.

Open [Threads preview](http://127.0.0.1:32781/playground?scenario=studio&view=preview) to try the shipping layout with fixture data. Select a recent project or use **Open directory**, then press Enter to create a thread and send your first message. With an empty composer, the arrow creates a session without sending. The preview remembers the last thread address per scenario in this tab. **Reset** starts over at **New thread**.

Use **Playground** in the top bar and switch **View** between **Current** and **Threads preview** to compare the same conversation. Both views use the same in-memory server data. The harness choices and replies are simulated.

In the preview, open **Thread settings** beside the conversation title or **Workspace settings** beside the workspace name. Thread settings open in a dialog. Workspace settings open on a dedicated page. Filter the model menu or any list with six or more choices, move with the arrow keys, press Enter to select or Escape to dismiss. In **Project conversations**, send a follow-up while the reply is running. The composer shows Stop until you type a message, then switches to Send. Other scenarios can still simulate a busy session.

Try [100 threads in preview](http://127.0.0.1:32781/playground?scenario=hundred-threads&view=preview). **Newer** and **Older** page through 20 conversations at a time across the connected workspace servers. The open conversation and pending approvals stay subscribed. Search also returns up to 20 matches outside the loaded list. Opening a result takes you to its page. Both the fixture and daemon implement the same paged RPC. Only the comparison view uses the original full list.

| Scenario                              | Try it                                                                                                                                        |
| ------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `empty-workspace`                     | Add a server in Workspace settings. Even added addresses use fixtures.                                                                        |
| `empty-list`                          | Create a thread on B with directory `/work`. Send a message for streamed text, a tool call and a Markdown reply, or cancel during generation. |
| `hundred-threads`                     | Filter for `Checklist 50` to see one result per server.                                                                                       |
| `connection-loss`, `incompatible-api` | Inspect the error for B while opening threads on A.                                                                                           |
| `permission-request`                  | Send a message to pause for permission. Try a busy follow-up or cancel the turn.                                                              |
| `multiple-permissions`                | Open the same thread ID on A and B. Review two requests per server, disconnect B or inspect a failed build in Operations.                     |
| `send-error`                          | Send to see an explicit refusal. Edit or dismiss the failed message.                                                                          |
| `lost-reply`                          | Send on B, type the next draft, then disconnect and reconnect B. The replayed prompt confirms delivery.                                       |
| `reading-position`                    | On B, scroll up and expand Review history. Send to simulate a gap, then use New activity to resume following the reply.                       |

## Workbench

Press Ctrl+K or Cmd+K, or use **Search**. Open a recent resource, run a command, or search active and archived threads by manual or native title. Arrow keys move between results, Enter selects and Escape closes the dialog and restores focus. A failed search source leaves the others available. Thread searches send your query to the connected compatible servers in this workspace. The first 20 results in each group are shown, ordered by activity for active threads and archive time for archived threads.

Use **Copy link** on a resource to share the current screen. Links use local workspace and server IDs. If the workspace is missing but the server is known, choose an available workspace. Unknown servers stay disconnected. The sidebar shows active work, interruptions and permission requests.

Open the bell to see **Needs attention** and **Recent**. Only pending requests count toward the badge. Choose **Review** or open a request from the list to visit its thread. Dismissing a notification leaves the request pending. **Recent** keeps up to 20 events in this tab, including confirmed permission decisions and archive changes. Reloading, switching workspaces or changing server profiles clears the list.

Notifications appear below the header on the right, newest first. Up to three appear at once, or one on narrow screens. They stay for four seconds, or eight seconds with an action such as **Undo**. Hovering, focusing a notification or opening the bell pauses the timer.

Open **Settings** at the bottom of the sidebar to go straight to **Interface**. Choose which panels to show and move, collapse or hide available sections. To resize a panel in Threads, drag its inside edge or focus the divider and use Left and Right. Home and End take it to the smallest and largest available sizes. Widths apply to this browser. Section order, visibility and desktop panel toggles are saved for the workspace. On narrow screens the Sidebar and Inspector open one at a time above the current screen. An Inspector with no applicable sections has no toggle. The [Workbench playground](http://127.0.0.1:32781/playground?scenario=workbench) adds a pending review, a delayed result and an unavailable Archive source. Open the thread on B to arrange the Inspector sections. Playground keeps layout changes in memory until reset.

## Threads

Threads opens the most recent conversation in this tab for the current workspace and verified server identity. On first use, choose a recent project or select **Open directory**, choose a server and enter the absolute directory on that server. Only installed session harnesses appear. The server checks the folder and reports model, effort and permission choices. You can type a model ID outside the suggestions. If the harness reports a fixed list of efforts for a model, choose from that list or use the harness default. On first use, **Ask for approval** is selected when supported. Otherwise choose a mode explicitly. **Default** uses the harness’s own policy.

Both **New thread** forms remember the last harness and each harness’s model, effort and permissions as soon as you accept a choice. Press Enter to accept typed text or Escape to cancel the edit. Clear a model or effort to use the harness default. Leaving without creating a thread, a failed creation and sending a message all preserve these choices.

**Full access carries over to other projects.** Before creating a thread, review **Permissions** and select a different policy there if needed. If the saved mode is unavailable, you must choose a supported one. To check your choices, leave the form without creating a thread, reload and open another directory on the same server.

The browser stores these settings in IndexedDB separately from message drafts and terminal settings. Workspaces share choices for the same UI origin, server registration, address, installation and account. Without a verified identity or persistent storage, choices stay in memory. Signing out or losing access clears them for that profile. Forgetting a server or changing its address clears them for the old registration and address across accounts.

Press Enter to create a thread and send your first message. With an empty composer, **Create empty thread** registers a thread without sending a prompt. During a response the same button cancels the turn until you start typing a follow-up. **Newer** and **Older** move through 20 threads at a time without closing the current conversation. If a server goes offline, the others stay available.

**Reconnecting…** means the last visible data for that server may be out of date. You can read cached conversations and edit drafts in this tab. The workspace retries after one second, doubling the delay up to 30 seconds. **Retry now** skips the wait. The workspace verifies the installation and account before restoring subscriptions. Wait for fresh thread data before sending, cancelling a turn or answering a permission request. Reloading clears the in-memory cache.

In an open thread, Enter sends and Shift+Enter adds a line. You can type the next message while the first is sending. A follow-up during generation goes directly to the harness. A busy session can refuse it. Use **Retry** after an explicit refusal or **Edit** with an empty composer. If delivery is unknown, reconnect or reopen the thread. A matching live or replayed prompt confirms delivery. Each send, including **Retry**, gets a new request ID. The daemon does not deduplicate sends. If the event is no longer available, check the thread before deciding whether to resend. No message is retried automatically.

Select a directory and use **Attach files**, drop files or paste a screenshot. The selection stays local until you send. Review the destination, open an image to preview it or remove a file with its × button. Send up to eight files, 25 MiB each and 50 MiB combined, with or without a message. After a reload, choose missing files again or clear the selection. Only the count persists with your draft.

The first send creates the thread before uploading. You can cancel an upload and keep editing. If the turn changes during upload, review the message before sending again. If live updates stop, an upload in progress can finish. After **Files uploaded. Review and send.**, check your text and press Send again once the conversation syncs. The open composer can reuse the same uploaded files until they expire. On upload failure, **Retry upload and send** repeats the transfer and sends the message. The harness gets absolute paths on the selected server and may need permission to read them. Expand a file name in history to copy its path. Deleting the thread also deletes its attachments. Servers older than Core 1.9 support text only.

The conversation shows progress below the latest message, from upload and sending through cancellation or completion. **Thinking** changes to **Generating** as the reply arrives or **Running tool** during a tool call. Scroll up until the status leaves the screen to see it below the composer. Scroll back to see it in the conversation again. Permission requests show **Waiting for permission** without a spinner.

**Cancel turn** targets the displayed request. Leaving the thread closes live output and lets generation continue. Answer a pending request here, in the CLI or in the TUI. While you read earlier messages, **New activity** returns to the latest output. This tab remembers your reading position and expanded tools until it evicts older conversations (about 4 MiB per connection). Returning resumes the saved live cursor. The UI also refreshes available native history after a gap. It warns when output might be missing or the harness supplies no stable message IDs. Opening an unloaded session reads supported history without starting a run.

**Permissions** come from the open conversation. The attention center watches pending requests even for threads on other pages. Review each action and its scope individually. Only options offered by the harness are available. When details are unavailable, check the harness before granting access. Use the compact request above the composer to jump to a card outside the visible conversation. A request resolved elsewhere disappears without implying approval. An unconfirmed reply triggers a fresh read and is never resent automatically. Offline servers cannot accept decisions.

Use **Thread settings** beside the title or **Command palette** to rename, edit, unload or delete the current thread. A pending rename previews the new title and rolls back on failure. Click the model and effort in the composer to change them for the next turn. **Unload and apply** releases a loaded idle session before saving. A bound session keeps its harness and directory. Saving sends just changed fields. Switching harness or model rechecks the requested policy and requires a new choice if it is unavailable. **Confirm deletion** removes the thread registration and, after server confirmation, its draft for this profile. Project files and native history stay on the server.

Open **Settings**, choose a workspace and a server, then open **Operations**. Change servers using **Settings for** to compare operations. The command palette also opens Operations with its own server selector. Select an operation to follow its status and see up to 40 recent log entries, including progress when reported. For failed actions, expand **Error details** to find the server and any public code, hint and request ID. Keep paths, logs and diagnostic information private.

The UI keeps unsent drafts separate by UI origin, registered server and address, installation, account and thread. Trusted code on the same origin can access this data. The browser stores them in IndexedDB after `daemon.identity` confirms the installation and account on login or reconnect. They survive a reload, a daemon restart with the same base and eviction of conversation history. A new edit takes precedence over a delayed restore. Sending clears the saved draft immediately. Delivery status and sent text stay in this tab while awaiting confirmation.

If the browser asks for confirmation while a draft is saving, stay on the page to let it finish. Forcing a reload or closing the tab can discard the last edit. Without a confirmed identity or available storage, drafts stay in memory. Workspace settings warns if the browser cannot save or remove drafts. On a shared device, clear site data if cleanup fails.

The **Library**, **All agents** and **Needs you** lists expand to 1680 px of content. In Storybook, use **Agents / Workspace / Wide All Agents** to check long image digests alongside short tags.

## Library

Install Library on the UI Host and enable Library API 1.1 on the target server with Core API 1.13 or later. Reload the tab and open **Library**. This API version is separate from the distribution version. Search across sources or choose one Source, a harness home, the working directory or local images. Use **Copy to My Library** to edit a private copy. See the [operator guide](../docs/docs/modules/ui.mdx#library) for publishing and MCP approval.

Type `$` at the cursor in a new conversation, personal thread or agent message. Use `$s/`, `$p/` and `$m/` to narrow results. A prompt replaces the token and leaves the rest of the draft intact. Use the arrow keys and Enter to select a resource, or Escape to close suggestions. Removing the last mention cancels its pending addition. **Skills** and **MCP** manage the current composition. The browser stores pending selections alongside drafts under the verified server identity. Fresh agents keep manual drafts across automatic runs. The server verifies connected mentions again when sending. A draft grants no execution rights. Sending a resource change keeps the draft until confirmation. After a failed attempt, check the thread, dismiss the warning and review the draft before sending again.

In Storybook, open **Agents / Library** and try **New Thread Suggestions**, **Thread Suggestions**, **Agent Suggestions** and **Image From Thread**. They exercise production components on in-memory data. To verify the real API with isolated state after building Core, the UI and Library modules and installing Chromium, run `npx --no-install playwright test -c ui/host.playwright.config.ts library.spec.ts`. The test uses a local OpenCode fixture, an uploaded text file and a local image build. It never publishes an image.

## Agents

Use [Agents](../docs/docs/modules/ui.mdx#agents) below personal Threads to create a session agent from an image already on the selected server. **All agents** and **Needs you** use the workspace activity feed. The open agent follows its active or latest thread until you select an older conversation. While any iteration is running, the workspace rechecks activity after five seconds without an update so a missed notification cannot hide the final reply. Check the server name when two agents share a name. Drafts are scoped to the connected profile and agent before the first run, then to the conversation.

In Storybook, open **Agents / Settings** to try creation and model selection. **Agents / Thread** shows the first task, active and idle conversations, and previous threads. Select the thread title to switch conversations, or **Actions** → **Run history** to inspect a run and its logs. On wide screens the inspector sits beside the same Thread and Composer used for personal conversations. On narrow screens switch between **Thread** and **History**. Both lists remember their pages independently and show six entries per page. Session agents support attachments from Core API 1.17. A draft left at the end of a Fresh run requires an explicit destination before sending. These examples do not run harnesses or persist changes.

After building Core, the UI and Library modules and installing Chromium, run `npx --no-install playwright test -c ui/playwright.config.ts -g Agents`. The test builds a local image on a private daemon, creates an agent with the Codex fixture, answers two approvals per run, drops the first run’s completion notifications, verifies that the reply appears and checks the latest thread after switching from history to a personal thread and back. No provider account is needed.

## Daemon settings

Use **Settings for** to pick a workspace or server. The Configuration links scroll to a group of fields. **Ctrl+K** or **Cmd+K** searches field names, descriptions and YAML keys. **All settings** includes other servers. Edit a result directly or use its arrow to open the field. **Escape** in the search box restores the previous position.

Daemon settings require Core API 1.12 and [permission on the daemon host](../docs/docs/security-controls.mdx#daemon-settings). **Review changes** compares all edits for one server. Drafts are held in memory per connected profile until you save, discard, sign out or reload the browser. **Save changes** updates the YAML file. Command flags and environment variables still take precedence. Clear both price fields to restore automatic pricing.

If the server denies access, **Copy access request** copies a message for the host administrator. **Check access** reads the settings again after the administrator grants permission. Losing operator access clears the cached settings, log entries and draft for that profile. Search counts only results it can display.

Use **Fix errors** to jump to the first invalid field. A rejected save keeps the draft open for correction. If the file changed or the outcome is uncertain, **Refresh settings** reads the current values before another attempt. Review the differences before saving. A failed log refresh leaves the previous entries available for filtering while access remains valid.

Open **Daemon** to apply the saved recording level with **Reload config** or to **Restart** the runtime with all saved settings. After changing access, address or allowed origins, you may need to update **Connection** or restore access on the host. **Logs** shows the last 64 sanitized records. Refresh the list before filtering by severity or text.

## Workspaces and servers

On first use, the browser creates Default. The UI Host can seed it with one server through `GET /ui/config` and an optional `default_server` containing `name`, `url` and `mode`. A development preview can omit that file.

Use **Settings → New workspace** to create a workspace. The gear beside the workspace selector opens the current workspace directly. **Back to threads** returns to the original conversation, even after visiting a different workspace. If that conversation is no longer in the workspace, the button opens Threads.

Use **Add server** to connect and include a server in the current workspace. In **Edit membership**, check an existing server to include it in more than one workspace. Open a server row to edit its connection, sign in, reconnect or forget it. Renaming a server preserves its links. Unchecking a server only changes membership. Deleting a workspace keeps all servers. Forgetting a server removes it from all workspaces in this browser. Neither action deletes data on the daemon.

- **Local** uses anonymous HTTP on loopback. On an isolated daemon, allow the exact origin of your preview, for example `http://127.0.0.1:32782`.
- **Secure** requires an HTTPS UI origin, an HTTPS server, your browser's client certificate and your own username and password. If cross-origin preflight fails, check [browser access](../docs/docs/security-controls.mdx#browser-access). Sign out before leaving a shared device.
- **Reconnect** restores reads. Check server state before repeating an interrupted command. A missing reply can mean the command succeeded.

Workspace membership, the active workspace and server addresses are stored per UI Host in this browser. Screens are remembered while the tab is open. Credentials, RPC data and recent directories stay in memory. Signing out or losing access clears drafts for the last verified profile, even if a reconnect could not confirm the identity. Saving a server removal or address change discards drafts for that registration’s old address across accounts. Temporary edits in a stale tab leave saved drafts intact. Switching workspaces never changes the source of UI code.

Switching workspaces saves only the selection. If another tab changed the saved list, the settings panel warns you that edits in this tab are temporary. Reload to see the current list before editing again.

## Structure

- `libs/design-system/` owns React UI, interaction behavior and CSS. Components receive values and callbacks. Keep mock data, timers, Next.js imports and application state outside this directory.
- `ui/app/` starts the Next.js application. `ui/runtime/` owns module activation and browser history. `ui/workbench/` renders the active screen and contributions to the sidebar, toolbar and Inspector.
- `ui/features/threads/` registers the built-in screens through `@tariboy/ui-sdk`. Use `npm pack -w @tariboy/ui-sdk` to build a standalone package with React 19, `@tariboy/client` and `@tariboy/http-client` as peer dependencies.
- `ui/playground/` runs a separate Vite entry with the application provider and generated clients over a local transport.
- `ui/mockup/` is a separate Next.js project with fixtures, simulated actions, its own App Router entry and browser checks.
- `ui/stories/` and `ui/.storybook/` contain component examples, form scenarios, the catalog and its checks. The overview reads Storybook's own index to link to the examples.
- `ui/mockup/concepts/` holds screenshots and the two mockup test scripts.

## Data hooks

Bind a generated client operation to the connection supplied by the UI SDK.

```ts
import type { RpcClient } from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import { useWorkspaceWatch } from "@tariboy/ui-sdk";

const threadPage = {
  method: "core.thread.page",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.page,
};

export function useThreads() {
  return useWorkspaceWatch(threadPage, { limit: 20 });
}
```

- `useWorkspaceWatch` returns `data` rows with `serverId` and `value`, `errors` with `serverId` and `error`, `isLoading` and `isPartial`. `staleServerIds` identifies servers contributing cached values while updates are interrupted. Keep the server ID when opening a resource. For a single target use `useWatch(operation, params, { serverId })` or `useQuery(operation, params, { serverId })`. Both expose `data`, `error`, `isLoading` and an optional `stale` flag. Data and a transport error can coexist. Disable actions based on stale data until the target refreshes, including keyboard shortcuts. Equal watches share a subscription and need no extra read. Each connection uses one of its 16 watch slots to monitor installed modules.
- `useServers()` lists workspace members. Pass `{ api, version }` for compatible targets. Compatibility reflects the last successful discovery during reconnection. Check one with `useApiAvailable({ serverId, api, version })`. Read `useConnection(serverId).status` for connectivity and `useRpcClient(serverId)` for the scoped RPC interface. RPC calls are blocked during disconnection. The runtime never replays writes.
- `useMutation(operation, { serverId, strategy })` exposes an async `mutate(params)`, `isPending`, `data` and `error`. The default `confirmed` strategy waits for the response. `pending` exposes pending input for a progress indicator. `optimistic` exposes a temporary input overlay that disappears on settlement. Apply it over server data without changing the shared snapshot. Handle rejected promises at the action.
- `diagnosticFields(data)` returns only public message, code, hint and request ID strings from an RPC error payload or operation diagnostic.
- `usePreference(key, initial, { scope })` returns a value and setter scoped to the current module. Use `device` and `workspace` for nonsensitive JSON preferences. Use `{ scope: "server", serverId }` for profile-specific values. Add `draft: true` to persist a string draft in IndexedDB. An empty string removes the saved entry.

For isolated scenarios, pass `createWorkspaces({ servers, client, apis })` to the provider's `workspaces` prop. Supply a function returning an RPC client for each server ID. The optional `apis(id)` returns a map of API versions. This mode skips UI Host configuration and persistent storage.

## Screen and widget registration

Use `defineModule({id, activate})`. Inside `activate`, call `ctx.screens.register` with a local ID, path, scope and component. For example, the `tasks` module can register a server screen with ID `item` and path `items/:id`. Open it with `useNavigation().open("tasks.item", {serverId, params: {id}})` or render `<Link screen="tasks.item" serverId={serverId} params={{id}}>View item</Link>`. Set `target` to `"new"` for a new tab. Workspace screens omit the server ID. Routes with fewer parameters take priority. Within one module and scope, changing only a parameter name does not make a route distinct. Read the current screen, parameters, resource and selection through `useWorkspaceContext()`.

Use `ctx.slots.register(name, {id, component, order, when})` to add widgets. Hosts render `sidebar.navigation`, `sidebar.sections`, `settings.server`, `workspace.toolbar` and `context.sections`. Register a server-scoped screen with a path starting with `settings/` and a link in `settings.server` to add an item below Management. Use the current server ID for the link. The comparison view in Playground keeps Operations in its original sidebar. Modules can mount their own slots with `<Slot name="tasks.details" />`. Widgets render only when their slot is mounted and their optional `when` predicate passes. If a nested slot repeats an ancestor, that branch stops at the repeated slot. Lower order comes first, then the qualified ID. Each registration returns a cleanup function. Deactivating a module removes all its entries and calls the optional cleanup returned by `activate`.

SDK 0.2.0 adds typed slots. Register a widget through `ctx.slots.register` and
read the matching context with `useSlotContext` inside that widget.
`sidebar.links` carries the current directory. `composer.suggestions` supplies
the draft, target and setter. To handle keyboard or submission events, call
`connect` in a layout effect and return its cleanup. Keep callbacks current
and reconnect when the selection, blocking state or active option changes.
The host owns the pending selection and forwards keyboard events until
a widget consumes them. Use `ContextSlot` with `thread.fields`,
`agent.settings` or `image.agents` to embed the host forms and usage list.
See `modules/library/ui/src` for a complete extension.

## Building a UI module

Use Node.js 24 and Vite 8.4.5 in the module project. From `next/`, run `npm pack -w @tariboy/core-client -w @tariboy/ui-build -w @tariboy/ui-sdk -w @tariboy/design-system -w @tariboy/client -w @tariboy/http-client` to obtain the local packages. Install those archives with React 19 and React DOM 19 in your project.

```ts
// vite.config.ts
import { defineModuleBuild } from "@tariboy/ui-build";

export default defineModuleBuild();
```

Default-export a `defineModule(...)` result from `src/index.tsx`. Run `npx --no-install vite build` to produce `dist/index.js` and, if you imported CSS, `dist/styles.css`. The ESM entry exports `create(shared)`. It uses React, the JSX runtime, React DOM, the UI SDK, the design system and the client transport supplied by the workbench. Use those public package imports directly. Generated API clients and module-specific dependencies are bundled with your module.

See [UI Host](../docs/docs/modules/ui.mdx) for the catalog and [build instructions](../docs/docs/development.mdx) for packaging. The host checks SDK compatibility before importing each entry from its own origin. Workspace changes reuse eligible registrations. The module’s server list is limited to targets satisfying all required APIs. Use `useApiAvailable` to conditionally render optional actions and return a cleanup function from `activate` for any resources created outside React.

Run `make ui-e2e` to check the production export with a separately packed counter and the Echo UI against three isolated daemons. To rerun just the latter after the builds, use `npx --no-install playwright test -c ui/host.playwright.config.ts ui/e2e/ui-modules.spec.ts`.

## Commands, search and attention

Register contributions inside `activate(ctx)`. Each registration returns a disposer and uses the module namespace. Widgets may provide a readable `title` for Layout settings. A widget or command can test `context.apiAvailable?.({api, version, serverId})` in its `when` predicate. Omitting the server ID checks for any compatible target.

- `ctx.commands.register({id, title, execute, when, icon})` calls `execute(context, navigation, notifications)`. The optional icon also puts the command on the toolbar. Use this invocation’s `notifications.toast({type: "success", message: "Link copied", display: "toast"})` for asynchronous confirmations. The workbench ignores stale completions after dismissal, a later command, context changes or removal. Use `ctx.notifications.toast` for module messages outside a command. The workbench suppresses these unscoped messages while a stale command from the same module is still pending.
- A notification takes a `type` (`"success"`, `"info"` or `"error"`) and a short `message`. By default it appears as a toast and in **Recent**. Set `display: "toast"` for transient feedback or `display: "recent"` for history only. Use `detail` for context in the history and `action(dismiss)` to render a control in the toast. Keep prompts, arguments and credentials out of both text fields.
- `ctx.search.register({id, title, search})` receives `search(query, {signal, workspace, servers, cached})`. Return an array or promise of `{title, resource}` results. Read a current watch snapshot with `cached(operation, params, serverId)`. Respect the abort signal when searching asynchronously.
- `ctx.attention.register({id, source: usePending})` mounts one React hook in the module context. Return the current array of `{id, title, resource}` items. Use stable IDs for individual requests and remove items when they disappear from the watched data. Keep prompts, arguments and credentials out of titles.
- A resource is `{serverId, type, id}` where `type` is the qualified ID of a server screen with a single `:id` parameter, such as `core.thread`. Recent resources are kept in memory per workspace and cleared for a server when its profile ends.

## Using the design system

Load the Golos Text and JetBrains Mono variable fonts and `@tariboy/design-system/styles.css` once, following `ui/mockup/app/layout.tsx`. Apply the `tariboy` class to the root element. The package supplies the Tariboy mark and expects React 19 and React DOM 19 from the application. Use `npm pack -w @tariboy/design-system` to build a standalone tarball.

```tsx
import { Button, Field, TextInput } from "@tariboy/design-system";

export function NameForm() {
  return (
    <form>
      <Field label="Name">
        <TextInput name="name" required />
      </Field>
      <Button variant="action" type="submit">
        Create agent
      </Button>
    </form>
  );
}
```

Use the custom properties in `@tariboy/design-system/tokens.css` for colors, spacing, typography, shapes, elevation, layout and motion. Override a property on a descendant of the root to change a specific region. The Foundations stories display computed token values. Use SettingsForm for grouped fields, Panel for a dialog and Sheet for side settings.

Give every exported component a dedicated Storybook title ending in the component name, such as `Components/TextInput`. Capture relevant states in separate named stories. Reuse mockup flows for full forms and actions.

## Checks

- `make ui-check` runs the import boundary tests and scan, Vitest, TypeScript, Prettier and ESLint. Use `make ui-test` to rerun only the tests. Features and module UIs consume public packages. Keep private runtime, workbench and other features' internals out of their imports.
- `make ui-e2e` builds Core and the static UI, checks the export for fixture code, tests an independently built UI module and runs Chromium in Playground and against temporary local daemons with fake OpenCode and Codex. Stop any running Playground before this check. To run just the fixture suite, use `npx --no-install playwright test -c ui/playground/playwright.config.ts`. Install Chromium as described below first. The desktop and 320 px screenshots in `ui/thread-screenshots/` contain only test data.
- `make clients-check` verifies generated clients and runs the TypeScript transport tests independently.
- Install Chromium with `npx playwright install chromium --only-shell` before browser checks. Run `make ui-visual-check` to build Storybook, serve it on a temporary loopback port and audit every story. It checks component coverage, horizontal overflow at 320 px, axe rules and keyboard interactions. To check a running preview, set `STORYBOOK_URL` and run `npm run check:storybook -w ./ui`.
- With the mockup running, `npm run check:mockup -w ./ui` exercises threads, agents, configuration and images and refreshes the screenshots under `ui/mockup/concepts/`. Inspect the screenshots and changed files before committing.
