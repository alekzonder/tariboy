import { execFileSync } from "node:child_process";
import { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { isAbsolute, join, resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { build, preview } from "vite";

const component = `
import { useState } from "react";
import { flushSync } from "react-dom";
import { Button } from "@tariboy/design-system";
import { defineModule, useWorkspaceContext } from "@tariboy/ui-sdk";
import { compatible } from "@tariboy/client";

function Counter() {
  const { workspaceId, screen } = useWorkspaceContext();
  const [count, setCount] = useState(0);
  return (
    <Button title={workspaceId + "/" + screen}
      disabled={!compatible("1.2.0", "1.1.0")}
      onClick={() => flushSync(() => setCount(count + 1))}>Count {count}</Button>
  );
}

export default defineModule({
  id: "counter",
  activate(ctx) {
    ctx.slots.register("workspace.toolbar", { id: "button", component: Counter });
  }
});
`;

async function buildCounter(root: string) {
  // Extract the public archives without resolving peers or using workspace links.
  for (const name of [
    "ui-build",
    "ui-sdk",
    "design-system",
    "client",
    "http-client",
    "core-client",
  ]) {
    const pkg = "@tariboy/" + name;
    const tarball = execFileSync(
      "npm",
      ["pack", "-w", pkg, "--silent", "--pack-destination", root],
      { encoding: "utf8" },
    ).trim();
    const destination = join(root, "node_modules", pkg);
    mkdirSync(destination, { recursive: true });
    execFileSync("tar", [
      "-xzf",
      join(root, tarball),
      "--strip-components=1",
      "-C",
      destination,
    ]);
  }
  writeFileSync(join(root, "package.json"), '{"type":"module"}');
  writeFileSync(
    join(root, "vite.config.mjs"),
    `
    import { defineModuleBuild } from "@tariboy/ui-build";
    export default defineModuleBuild();
  `,
  );
  mkdirSync(join(root, "src"));
  writeFileSync(join(root, "src/index.tsx"), component);

  // Vite externalizes these imports, so first resolve their types from the archives.
  for (const pkg of ["@types/react", "@types/react-dom", "csstype"]) {
    cpSync(join("node_modules", pkg), join(root, "node_modules", pkg), {
      recursive: true,
    });
  }
  execFileSync(
    resolve("node_modules/.bin/tsc"),
    [
      "--noEmit",
      "--strict",
      "--module",
      "NodeNext",
      "--allowImportingTsExtensions",
      "--jsx",
      "react-jsx",
      "src/index.tsx",
    ],
    { cwd: root, stdio: "inherit" },
  );

  const result = await build({ root });
  const chunks = (Array.isArray(result) ? result : [result])
    .flatMap((bundle) => ("output" in bundle ? bundle.output : []))
    .filter((item) => item.type === "chunk");
  expect(chunks).toHaveLength(1);
  expect(chunks[0].fileName).toBe("index.js");
  expect(chunks[0].moduleIds.filter(isAbsolute)).toEqual([
    join(root, "src/index.tsx"),
  ]);
}

test("shares the exported workbench's React and SDK context", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const root = mkdtempSync(join(tmpdir(), "ui-counter-"));
  try {
    await buildCounter(root);
    const server = await preview({
      configFile: false,
      appType: "mpa",
      build: { outDir: resolve("ui/out") },
      preview: { host: "127.0.0.1", port: 0 },
    });
    try {
      const origin = new URL(server.resolvedUrls!.local[0]).origin;
      const digest = "a".repeat(64);
      const entry = "/ui/modules/counter/" + digest + "/index.js";
      await page.route(origin + "/ui/modules", (route) =>
        route.fulfill({
          json: [
            {
              id: "counter",
              version: "1",
              sdk: "0.1.0",
              digest,
              entry,
              apis: { required: {}, optional: {} },
            },
          ],
        }),
      );
      await page.route(origin + entry, (route) =>
        route.fulfill({
          path: join(root, "dist/index.js"),
          contentType: "text/javascript",
        }),
      );
      page.on("pageerror", (error) => console.error(error));
      await page.goto(origin);
      const button = page.getByRole("button", { name: /^Count / });
      await expect(button).toHaveAttribute("title", "default/core.threads");
      await expect(button).toHaveText("Count 0");
      await button.click();
      await expect(button).toHaveText("Count 1");
    } finally {
      await server.close();
    }
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
