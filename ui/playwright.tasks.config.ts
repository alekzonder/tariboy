import { defineConfig } from "playwright/test";

export default defineConfig({
  testDir: "./tests",
  testMatch: "tasks-e2e.pw.ts",
  fullyParallel: false,
  workers: 1,
  reporter: "line",
  use: {
    baseURL: "http://127.0.0.1:4175",
    headless: true,
    viewport: { width: 1440, height: 900 },
  },
  webServer: [
    {
      command: "node tests/tasks-e2e-daemon.mjs",
      env: { TARIBOY_UI_DEV_API_PORT: "4176" },
      // Only this launcher verifies the daemon owns its temporary base before reading Tasks.
      wait: { stdout: /^isolated Tasks E2E daemon ready at http:\/\/127\.0\.0\.1:4176$/m },
      timeout: 120_000,
      gracefulShutdown: { signal: "SIGTERM", timeout: 10_000 },
    },
    {
      command: "npx vite --config vite.tasks-test.config.ts --port 4175",
      env: { TARIBOY_UI_DEV_API_PORT: "4176" },
      url: "http://127.0.0.1:4175/tests/tasks-fixture.html",
      reuseExistingServer: false,
      timeout: 30_000,
    },
  ],
});
