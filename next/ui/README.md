# Tariboy web UI

Run the following commands from `next/ui` with Node.js 24 and npm. Install dependencies with `npm ci`. Start each preview in its own terminal.

| Command                   | Result                                                                                                                     |
| ------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `npm run storybook`       | [Design system](http://127.0.0.1:6006/?path=/story/overview--library) with individual controls, forms and workspace states |
| `npm run mockup`          | [Interactive Next.js mockup](http://127.0.0.1:32781/)                                                                      |
| `npm run build:storybook` | Static catalog under `storybook-static/`                                                                                   |
| `npm run build:mockup`    | Next.js build under `mockup/.next/`                                                                                        |
| `npm run start:mockup`    | Serve the built mockup on port 32781 after stopping its development server                                                 |

All screens use in-memory examples. Reload to reset the workspace. Neither preview requires a running daemon.

## Structure

- `design-system/` owns React UI, interaction behavior and CSS. Components receive values and callbacks. Keep mock data, timers, Next.js imports and application state outside this directory.
- `mockup/` is a separate Next.js project with fixtures, simulated actions, its own App Router entry and browser checks. The top-level `app/` is reserved for the future application.
- `stories/` and `.storybook/` contain component examples, form scenarios, the catalog and its checks. The overview reads Storybook's own index to link to the examples.
- `mockup/concepts/` holds screenshots and the two mockup test scripts.

## Using the design system

Load the Golos Text and JetBrains Mono variable fonts and `design-system/styles.css` once, following `mockup/app/layout.tsx`. Apply the `tariboy` class to the root element. Provide the Tariboy mark at `/icon.svg` when using the workspace shell. Import components from `design-system/index.ts`.

```tsx
import { Button, Field, TextInput } from "./design-system";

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

Use the custom properties in `design-system/tokens.css` for colors, spacing, typography, shapes, elevation, layout and motion. Override a property on a descendant of the root to change a specific region. The Foundations stories display computed token values. Use SettingsForm for grouped fields, Panel for a dialog and Sheet for side settings.

Give every exported component a dedicated Storybook title ending in the component name, such as `Components/TextInput`. Capture relevant states in separate named stories. Reuse mockup flows for full forms and actions.

## Checks

Install Chromium with `npx playwright install chromium` if needed. Run `npm run typecheck` and both builds. With the respective previews running, use the following browser checks.

- `npm run check:storybook` compares component exports with the catalog, opens each story, checks for horizontal overflow at 320 px, runs automated axe checks and exercises controls and keyboard interactions. Set `STORYBOOK_URL` to test a locally served static build.
- `npm run check:mockup` exercises threads, agents, configuration and images and refreshes the screenshots under `mockup/concepts/`. Inspect the screenshots and changed files before committing.
