import type { StorybookConfig } from "@storybook/react-vite";
export default {
  stories: ["../stories/**/*.stories.tsx", "../features/**/*.stories.tsx"],
  framework: "@storybook/react-vite",
  addons: ["@storybook/addon-a11y"],
  viteFinal(config) {
    config.resolve ??= {};
    config.resolve.tsconfigPaths = true;
    return config;
  },
  core: { disableTelemetry: true },
} satisfies StorybookConfig;
