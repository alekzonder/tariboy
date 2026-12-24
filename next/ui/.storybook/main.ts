import type { StorybookConfig } from "@storybook/react-vite";
export default {
  stories: ["../stories/**/*.stories.tsx"],
  framework: "@storybook/react-vite",
  addons: ["@storybook/addon-a11y"],
  staticDirs: ["../mockup/public"],
  core: { disableTelemetry: true },
} satisfies StorybookConfig;
