import { defineConfig } from "vitest/config";

export default defineConfig({
  resolve: {
    tsconfigPaths: true,
    alias: {
      "@tariboy/ui-sdk": new URL("./libs/ui-sdk/src/index.ts", import.meta.url)
        .pathname,
    },
  },
  test: {
    environment: "jsdom",
    include: ["{ui,libs/*,modules/*/ui}/**/*.test.{ts,tsx}"],
  },
});
