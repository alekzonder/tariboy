import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./e2e",
  testMatch: [
    "shared-react.spec.ts",
    "library.spec.ts",
    "tasks.spec.ts",
    "ui-modules.spec.ts",
    "workspace.spec.ts",
  ],
  outputDir: "./.tmp/host",
  workers: 1,
});
