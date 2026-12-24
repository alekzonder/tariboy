import { preview } from "vite";

const server = await preview({
  root: "ui",
  configFile: false,
  build: { outDir: "storybook-static" },
  preview: { host: "127.0.0.1", port: 0 },
});
try {
  process.env.STORYBOOK_URL = new URL(server.resolvedUrls.local[0]).origin;
  await import("./check.mjs");
} finally {
  await server.close();
}
