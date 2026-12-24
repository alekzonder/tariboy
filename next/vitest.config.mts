import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    environment: "jsdom",
    include: ["{ui,libs/*,modules/*/ui}/**/*.test.{ts,tsx}"],
  },
});
