import type { Preview } from "@storybook/react-vite";
import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "@tariboy/design-system/styles.css";
import "../stories/catalog.css";

export default {
  initialGlobals: {
    a11y: { manual: new URLSearchParams(location.search).has("audit") },
  },
  decorators: [
    (Story) => (
      <div className="tariboy">
        <Story />
      </div>
    ),
  ],
  parameters: {
    layout: "fullscreen",
    options: {
      storySort: {
        order: [
          "Overview",
          "Foundations",
          "Components",
          "Forms",
          "Patterns",
          "Mockup",
        ],
      },
    },
  },
} satisfies Preview;
