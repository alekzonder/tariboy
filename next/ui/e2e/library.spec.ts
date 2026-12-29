import { mkdirSync, writeFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { anonymous, createConnection } from "@tariboy/client";
import { createLibraryClient } from "@tariboy/library-client";
import { resolve } from "node:path";
import { readFileSync } from "node:fs";
import { daemon, freeAddress } from "./daemons";

test("Library selection, MCP review and image creation stay on the selected server", async ({
  page,
}) => {
  page.setDefaultTimeout(15000);
  const started = Date.now();
  function stage(label: string) {
    if (process.env.CI)
      console.info("[library]", Date.now() - started, "ms", label);
  }
  stage("start private daemon");
  test.setTimeout(120000);
  const host = new URL("http://" + (await freeAddress()));
  const { origin } = host;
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
    server.module(
      "install",
      resolve(dir, "../ui"),
      "--approved",
      '{"methods":["core.module.assets"]}',
    );
    server.module("config", "set", "ui", "listen", host.host);
    server.module("enable", "ui");
    await page.addInitScript(
      (url) =>
        localStorage.setItem(
          "tariboy.workspaces",
          JSON.stringify({
            servers: [{ id: "a", name: "Studio", mode: "local", url }],
            groups: [{ id: "default", name: "Default", serverIds: ["a"] }],
          }),
        ),
      url,
    );
    await page.goto(origin + "/w/default/threads");
    const link = page.getByRole("link", { name: "Library", exact: true });
    await expect(
      page.getByRole("link", { name: "All agents", exact: true }),
    ).toBeVisible();
    await expect(link).toHaveCount(0);
    server.module("enable", "library");
    const library = createLibraryClient(connection).catalog;
    const address = resolve(server.base, "modules/library/data/sources/team");
    mkdirSync(address + "/prompts", { recursive: true });
    const original = "---\nname: rollout\n---\nList risks.";
    writeFileSync(address + "/prompts/rollout.md", original);
    await createLibraryClient(connection).source.add({
      name: "team",
      kind: "dir",
      address,
    });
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
    const profile = resolve(cwd, "../.config/opencode");
    mkdirSync(profile, { recursive: true });
    writeFileSync(
      profile + "/opencode.json",
      JSON.stringify({
        mcp: { nativeDocs: { type: "local", command: ["private-marker"] } },
      }),
    );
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
    await page.goto(origin + "/w/default/threads");
    const button = (name: string | RegExp) =>
      page.getByRole("button", { name, exact: typeof name === "string" });
    await page.getByRole("link", { name: /Check changes/ }).click();
    const input = page.getByRole("textbox", { name: "Message" });
    stage("native MCP");
    await input.fill("$m/nativeD");
    await expect(
      page.getByRole("option", { name: /nativeDocs/ }),
    ).toBeVisible();
    await input.fill("");
    await button(/^MCP/).click();
    await button(/nativeDocs.*Disable/).click();
    await expect(button(/nativeDocs.*Enable/)).toBeVisible();
    await button("Close").click();
    await input.fill("$m/nativeD");
    await expect(page.getByText("No matches.", { exact: false })).toBeVisible();
    await input.fill("");
    await button(/^MCP/).click();
    await button(/nativeDocs.*Enable/).click();
    await expect(button(/nativeDocs.*Disable/)).toBeVisible();
    await button("Close").click();
    stage("create prompt");
    await link.click();
    await button(/nativeDocs.*Enabled by default/).click();
    await expect(page.getByText(/Use the MCP panel/)).toBeVisible();
    await expect(page.getByText(/private-marker/)).toHaveCount(0);
    await button("Back to results").click();
    await button(/rollout.*team/).click();
    await button("Copy to My Library").click();
    await button("Save prompt").click();
    await button("Delete").click();
    await button("Confirm delete").click();
    await expect(button(/rollout.*team/)).toBeVisible();
    await expect(button(/rollout.*My Library/)).toHaveCount(0);
    expect(readFileSync(address + "/prompts/rollout.md", "utf8")).toBe(
      original,
    );
    await button("New prompt").click();
    await page.getByLabel("Name", { exact: true }).fill("summary");
    await page.getByRole("textbox", { name: "Prompt" }).fill("One\nTwo");
    await button("Save prompt").click();
    await button("Edit").click();
    await page
      .getByRole("textbox", { name: "Prompt" })
      .fill("Review\nthis change");
    await button("Save changes").click();
    await expect(page.locator(".lib-body")).toContainText("this change");
    await button("Back to results").click();
    await page.screenshot({ path: test.info().outputPath("lib.png") });
    await page.setViewportSize({ width: 320, height: 680 });
    await page.screenshot({ path: test.info().outputPath("libsmall.png") });
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.getByRole("link", { name: /Check changes/ }).click();
    await input.fill("До 🙂 $");
    await expect(
      page.getByRole("listbox", { name: "Suggestions" }),
    ).toContainText("summary");
    await page.screenshot({ path: test.info().outputPath("menu.png") });
    await page.setViewportSize({ width: 320, height: 680 });
    await page.screenshot({ path: test.info().outputPath("menusmall.png") });
    await page.setViewportSize({ width: 1280, height: 800 });
    await input.fill("До 🙂 $p/sum после");
    await input.press("Home");
    for (let i = 0; i < 10; i++) await input.press("ArrowRight");
    await page.getByRole("option", { name: /summary/ }).click();
    await expect(input).toHaveValue("До 🙂 Review\nthis change после");
    expect(await added()).toEqual([]);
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
    server.module("disable", "library");
    await page.reload();
    await expect(input).toBeVisible();
    await expect(link).toHaveCount(0);
    await input.fill("$p/");
    await expect(page.getByRole("listbox")).toHaveCount(0);
    expect(await added()).toEqual([skill.ref]);
  } finally {
    stage("stop private daemon");
    connection.close();
    await server.stop();
    stage("daemon stopped");
  }
});
