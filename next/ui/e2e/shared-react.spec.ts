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
  for (const name of ["ui-build", "ui-sdk", "design-system", "client"]) {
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

// Build a temporary static entry until catalog loading becomes part of the app.
function exportWorkbench(host: string) {
  mkdirSync(join(host, "app"));
  writeFileSync(
    join(host, "next.config.mjs"),
    'export { default } from "../../next.config.mjs";',
  );
  writeFileSync(
    join(host, "tsconfig.json"),
    JSON.stringify({
      extends: "../../tsconfig.json",
      include: ["app", "next-env.d.ts", ".next/types/**/*.ts"],
    }),
  );
  writeFileSync(
    join(host, "app/layout.tsx"),
    'export { default } from "../../../app/layout";',
  );
  writeFileSync(
    join(host, "app/page.tsx"),
    `
    "use client";
    import { useEffect, useState } from "react";
    import { threads } from "../../../features/threads";
    import { Provider } from "../../../runtime/provider";
    import { createRegistry } from "../../../runtime/registry";
    import { shared, type ModuleFactory } from "../../../runtime/modules/shared";
    import { Workbench } from "../../../workbench/shell";

    export default function Page() {
      const [runtime] = useState(() => {
        const registry = createRegistry();
        registry.register(threads);
        return registry;
      });
      useEffect(() => {
        const entry = "/ui/modules/counter/index.js";
        import(/* webpackIgnore: true */ entry).then((factory: ModuleFactory) =>
          runtime.register(factory.create(shared))
        );
      }, [runtime]);
      return <Provider runtime={runtime}><Workbench /></Provider>;
    }
  `,
  );
  execFileSync("node_modules/.bin/next", ["build", host, "--webpack"], {
    stdio: "inherit",
    env: { ...process.env, NODE_ENV: "production" },
  });
}

test("shares the exported workbench's React and SDK context", async ({
  page,
}) => {
  test.setTimeout(120_000);
  mkdirSync("ui/.tmp", { recursive: true });
  const host = mkdtempSync(resolve("ui/.tmp/host-"));
  const root = mkdtempSync(join(tmpdir(), "ui-counter-"));
  try {
    exportWorkbench(host);
    await buildCounter(root);
    const server = await preview({
      configFile: false,
      appType: "mpa",
      build: { outDir: join(host, "out") },
      preview: { host: "127.0.0.1", port: 0 },
    });
    try {
      const origin = new URL(server.resolvedUrls!.local[0]).origin;
      await page.route(origin + "/ui/modules/counter/index.js", (route) =>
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
    rmSync(host, { recursive: true, force: true });
    rmSync(root, { recursive: true, force: true });
  }
});
