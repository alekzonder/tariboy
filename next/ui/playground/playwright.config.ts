import { resolve } from "node:path";
import { defineConfig } from "@playwright/test";

const baseURL = "http://127.0.0.1:32781";
export default defineConfig({
  testDir: "../e2e",
  testMatch: ["playground.spec.ts", "workbench.spec.ts"],
  outputDir: "../.tmp/playground",
  workers: 1,
  use: { baseURL },
  webServer: {
    command: "make ui-playground",
    cwd: resolve(__dirname, "../.."),
    url: baseURL + "/playground",
    reuseExistingServer: false,
  },
});
