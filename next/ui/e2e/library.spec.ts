import { writeFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { anonymous, createConnection } from "@tariboy/client";
import { createLibraryClient } from "@tariboy/library-client";
import { resolve } from "node:path";
import { readFileSync } from "node:fs";
import { daemon } from "./daemons";

test("Library selection, MCP review and image creation stay on the selected server", async ({
  page,
}) => {
  page.setDefaultTimeout(5000);
  const started = Date.now();
  function stage(label: string) {
    if (process.env.CI)
      console.info("[library]", Date.now() - started, "ms", label);
  }
  stage("start private daemon");
  const origin = process.env.THREADS_ORIGIN!;
  expect(origin).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
  const server = await daemon(origin);
  const { cwd, url } = server;
  const connection = createConnection({ baseUrl: url, auth: anonymous() });
  try {
    const dir = resolve(
      process.env.TARIBOY_BROWSER_BIN ?? "bin",
      "modules/library",
    );
    server.module(
      "install",
      dir,
      "--approved",
      JSON.stringify(
        JSON.parse(readFileSync(dir + "/module.json", "utf8")).permissions,
      ),
    );
    server.module("enable", "library");
    const library = createLibraryClient(connection).catalog;
    stage("save skill");
    const skill = await library.save({
      source_id: "my",
      kind: "skill",
      name: "release-check",
      files: [
        {
          path: "SKILL.md",
          content:
            "---\nname: release-check\ndescription: Check changes\n---\n\nReview changes.",
        },
      ],
    });
    stage("save MCP");
    const mcp = await library.save({
      source_id: "my",
      kind: "mcp",
      name: "playwright",
      files: [
        {
          path: "Tariboyfile.yaml",
          content: JSON.stringify({
            schema_version: 5,
            mcp: [
              {
                name: "playwright",
                dir: "./bin",
                command: "./server",
                args: ["--label", "a b"],
              },
            ],
          }),
        },
        { path: "bin/server", content: "#!/bin/sh\nexit 0", executable: true },
      ],
    });
    writeFileSync(cwd + "/check-attachments", "");
    stage("create thread");
    const { id } = await server.thread.create({
      cwd,
      harness: "opencode",
      permission_mode: "default",
      title: "Check changes",
    });
    const added = async () =>
      ((await server.thread.environment({ id })).added ?? []).map((e) => ({
        ...e.ref,
        source_id: e.ref.source_id.replace("module:library:", ""),
      }));
    stage("open thread");
    await page.route(origin + "/ui/config", (r) =>
      r.fulfill({
        json: { default_server: { name: "Studio", url, mode: "local" } },
      }),
    );
    await page.goto(origin + "/w/default/threads");
    const button = (name: string | RegExp) =>
      page.getByRole("button", { name, exact: typeof name === "string" });
    await page.getByRole("link", { name: /Check changes/ }).click();
    const input = page.getByRole("textbox", { name: "Message" });
    stage("select skill");
    await input.fill("Review $rel");
    await expect(
      page.getByRole("option", { name: /release-check/ }),
    ).toBeVisible();
    await input.press("Enter");
    await expect(input).toHaveValue("Review $release-check ");
    stage("check initial environment");
    expect(await added()).toEqual([]);
    await page.getByLabel("Choose files").setInputFiles({
      name: "notes.md",
      mimeType: "text/plain",
      buffer: Buffer.from("Review"),
    });
    stage("send attachment");
    await button("Send").click();
    stage("verify skill addition");
    await expect.poll(added).toEqual([skill.ref]);
    stage("wait for response");
    await expect(input).toHaveValue("");
    await expect(page.getByText(/^Read [0-9a-f]{12}$/)).toBeVisible();
    stage("check idle environment");
    // The final text can arrive before the idle environment and its watch update.
    await expect
      .poll(async () => (await server.thread.environment({ id })).state)
      .toBe("ready");
    stage("review MCP");
    await button(/^MCP/).click();
    const connect = button(/playwright.*Connect/);
    await expect(connect).toBeEnabled();
    await connect.click();
    const consent = page.getByRole("dialog", { name: "Connect playwright?" });
    await expect(consent).toContainText(mcp.ref.revision);
    await expect(consent).toContainText('["--label","a b"]');
    stage("cancel MCP");
    await button("Cancel").click();
    expect(await added()).toEqual([skill.ref]);
    await connect.click();
    await expect(consent).toContainText(mcp.ref.revision);
    stage("connect MCP");
    await button("Allow and connect").click();
    await expect.poll(added).toEqual([skill.ref, mcp.ref]);
    const disconnect = button(/playwright.*Disconnect/);
    await expect(disconnect).toBeEnabled();
    stage("disconnect MCP");
    await disconnect.click();
    await expect.poll(added).toEqual([skill.ref]);
    await expect(connect).toBeEnabled();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    stage("export image");
    await button("Create image from thread").click();
    await page.getByLabel("Image name").fill("reviewer");
    await expect(
      page.getByRole("checkbox", { name: /release-check/ }),
    ).toBeChecked();
    await button("Review image source").click();
    await expect(page.getByText("Conversation and attachments")).toBeVisible();
    stage("save image");
    await button("Save image source").click();
    stage("build image");
    await button("Build locally").click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "New agent" })
      .click();
    stage("inspect image");
    const image = await server.image.inspect({ ref: "reviewer:trial" });
    expect(image.skills).toEqual(["release-check"]);
    expect(image.mcp ?? []).toEqual([]);
    await expect(page.getByRole("combobox", { name: "Image" })).toHaveValue(
      "sha256:" + image.digest,
    );
  } finally {
    stage("stop private daemon");
    connection.close();
    await server.stop();
    stage("daemon stopped");
  }
});
