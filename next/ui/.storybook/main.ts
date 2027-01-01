import type { StorybookConfig } from "@storybook/react-vite";
export default {
  stories: [
    "../stories/**/*.stories.tsx",
    "../features/**/*.stories.tsx",
    "../../modules/*/ui/stories/**/*.stories.tsx",
  ],
  framework: "@storybook/react-vite",
  addons: ["@storybook/addon-a11y"],
  viteFinal(config) {
    config.resolve ??= {};
    config.resolve.tsconfigPaths = true;
    config.resolve.alias = {
      ...config.resolve.alias,
      "@tariboy/ui-sdk": new URL(
        "../../libs/ui-sdk/src/index.ts",
        import.meta.url,
      ).pathname,
    };
    return config;
  },
  core: { disableTelemetry: true },
} satisfies StorybookConfig;
