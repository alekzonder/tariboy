import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { violations } from "./ui-boundaries.mjs";

test("workspace imports respect UI ownership", (t) => {
  const root = mkdtempSync(join(tmpdir(), "ui-boundaries-"));
  const cwd = process.cwd();
  t.after(() => {
    process.chdir(cwd);
    rmSync(root, { recursive: true });
  });
  process.chdir(root);
  function write(file, source = "export const data = 1") {
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, source);
    return file;
  }
  write(
    "ui/tsconfig.json",
    JSON.stringify({
      compilerOptions: { paths: { "@/*": ["./*"] } },
    }),
  );
  write("ui/runtime/index.ts");
  write("ui/workbench/index.ts");
  write("ui/features/other/index.ts");
  const featureFile = write(
    "ui/features/threads/view.tsx",
    'export { data } from "@/runtime"',
  );
  const moduleFile = write(
    "modules/echo/ui/index.ts",
    'import("../../../ui/workbench")',
  );
  assert.equal(violations([featureFile, moduleFile]).length, 2);

  const namespace = write(
    "ui/features/threads/host.ts",
    'export * as Host from "@/runtime"',
  );
  assert.equal(violations([namespace]).length, 1);

  const forbidden = [
    write("modules/echo/ui/other.ts", 'import "@tariboy/ui-build"'),
    write("ui/features/threads/bad.ts", 'import "../other"'),
    write("libs/ui-sdk/src/index.ts", 'export * from "../../../ui/runtime"'),
    write(
      "libs/design-system/button.tsx",
      'import "next/navigation"; import "@tariboy/client"; import "zustand"; import "../ui-sdk/src/index"',
    ),
    write("ui/app/page.tsx", 'import "../mockup"; import "../../../ui/legacy"'),
    write("modules/echo/ui/bad.ts", 'import "@tariboy/ui-sdk/src/private"'),
  ];
  assert.equal(violations(forbidden).length, 10);

  const valid = [
    write("modules/echo/ui/vite.config.ts", 'import "@tariboy/ui-build"'),
    write(
      "ui/features/threads/local.ts",
      'import "./view"; import "@tariboy/ui-sdk"',
    ),
    write("ui/stories/controls.stories.tsx", 'import "../mockup"'),
    write(
      "modules/echo/ui/app.tsx",
      'import "@tariboy/design-system"; import "@tariboy/echo-client"',
    ),
    write("ui/runtime/registry.ts", 'import "@tariboy/ui-sdk"'),
  ];
  assert.deepEqual(violations(valid), []);
});
