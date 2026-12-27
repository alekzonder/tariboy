import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./e2e",
  testMatch: ["threads.spec.ts", "agents.spec.ts", "library.spec.ts"],
  outputDir: "./.tmp/results",
  workers: 1,
  webServer: {
    command: "node e2e/serve.mjs",
    wait: {
      stdout: new RegExp(
        String.raw`Threads preview (?<threads_origin>http://127\.0\.0\.1:\d+)`,
      ),
    },
    reuseExistingServer: false,
  },
});
