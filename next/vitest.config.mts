import { defineConfig } from "vitest/config";

export default defineConfig({
  resolve: { tsconfigPaths: true },
  test: {
    environment: "jsdom",
    include: ["{ui,libs/*,modules/*/ui}/**/*.test.{ts,tsx}"],
  },
});
