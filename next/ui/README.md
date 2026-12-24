# Tariboy web UI

Run commands from `next/` with Node.js 24 and npm. One `npm ci` installs the UI, design system, TypeScript clients and shared tools from `package-lock.json`. Make runs it automatically when dependencies are missing or a manifest changes. Start each preview in its own terminal.

| Command                           | Result                                                                                                                     |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `make ui-dev`                     | [Threads](http://127.0.0.1:32782/w/default/threads) with hot reload. Set `UI_PORT` to change the loopback port             |
| `make ui-build`                   | Static application in `ui/out/`                                                                                            |
| `make ui-storybook`               | [Design system](http://127.0.0.1:6006/?path=/story/overview--library) with individual controls, forms and workspace states |
| `make ui-mockup`                  | [Interactive Next.js mockup](http://127.0.0.1:32781/)                                                                      |
| `npm run build:storybook -w ./ui` | Static catalog under `ui/storybook-static/`                                                                                |
| `npm run build:mockup -w ./ui`    | Next.js build under `ui/mockup/.next/`                                                                                     |
| `npm run start:mockup -w ./ui`    | Serve the built mockup on port 32781 after stopping its development server                                                 |

The application opens Threads in an empty workspace. No daemon is required. The mockup and Storybook use in-memory examples. Reload to reset them.

For direct links, serve `ui/out/index.html` at `/` and under `/w/`. Preserve the path in the browser so the client can restore the screen. Keep missing assets and service routes separate from this fallback.

## Structure

- `libs/design-system/` owns React UI, interaction behavior and CSS. Components receive values and callbacks. Keep mock data, timers, Next.js imports and application state outside this directory.
- `ui/app/` starts the Next.js application. `ui/runtime/` owns module activation and browser history. `ui/workbench/` renders the active screen and contributions to the sidebar, toolbar and Inspector.
- `ui/features/threads/` registers the built-in screens through `@tariboy/ui-sdk`. Use `npm pack -w @tariboy/ui-sdk` to build a standalone package with React 19 as a peer dependency.
- `ui/mockup/` is a separate Next.js project with fixtures, simulated actions, its own App Router entry and browser checks.
- `ui/stories/` and `ui/.storybook/` contain component examples, form scenarios, the catalog and its checks. The overview reads Storybook's own index to link to the examples.
- `ui/mockup/concepts/` holds screenshots and the two mockup test scripts.

## Screen and widget registration

Use `defineModule({id, activate})`. Inside `activate`, call `ctx.screens.register` with a local ID, path, scope and component. For example, the `tasks` module can register a server screen with ID `item` and path `items/:id`. Open it with `useNavigation().open("tasks.item", {serverId, params: {id}})` or render `<Link screen="tasks.item" serverId={serverId} params={{id}}>View item</Link>`. Set `target` to `"new"` for a new tab. Workspace screens omit the server ID. Routes with fewer parameters take priority. Within one module and scope, changing only a parameter name does not make a route distinct. Read the current screen, parameters, resource and selection through `useWorkspaceContext()`.

Use `ctx.slots.register(name, {id, component, order, when})` to add widgets. Hosts render `sidebar.navigation`, `sidebar.sections`, `workspace.toolbar` and `context.sections`. Modules can mount their own slots with `<Slot name="tasks.details" />`. Widgets render only when their slot is mounted and their optional `when` predicate passes. If a nested slot repeats an ancestor, that branch stops at the repeated slot. Lower order comes first, then the qualified ID. Each registration returns a cleanup function. Deactivating a module removes all its entries and calls the optional cleanup returned by `activate`.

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
- `make clients-check` verifies generated clients and runs the TypeScript transport tests independently.
- Install Chromium with `npx playwright install chromium --only-shell` before browser checks. Run `make ui-visual-check` to build Storybook, serve it on a temporary loopback port and audit every story. It checks component coverage, horizontal overflow at 320 px, axe rules and keyboard interactions. To check a running preview, set `STORYBOOK_URL` and run `npm run check:storybook -w ./ui`.
- With the mockup running, `npm run check:mockup -w ./ui` exercises threads, agents, configuration and images and refreshes the screenshots under `ui/mockup/concepts/`. Inspect the screenshots and changed files before committing.
