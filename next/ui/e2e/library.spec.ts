import { writeFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { anonymous, createConnection } from "@tariboy/client";
import { createCoreClient } from "@tariboy/core-client";
import { daemon } from "./daemons";

test("Library selection, MCP review and image creation stay on the selected server", async ({
  page,
}) => {
  const origin = process.env.THREADS_ORIGIN!;
  expect(origin).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
  const server = await daemon(origin);
  const { cwd, url } = server;
  const connection = createConnection({ baseUrl: url, auth: anonymous() });
  try {
    const { library } = createCoreClient(connection).core;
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
    const { id } = await server.thread.create({
      cwd,
      harness: "opencode",
      permission_mode: "default",
      title: "Check changes",
    });
    const added = async () =>
      ((await server.thread.environment({ id })).added ?? []).map((e) => e.ref);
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
    await input.fill("Review $rel");
    await expect(
      page.getByRole("option", { name: /release-check/ }),
    ).toBeVisible();
    await input.press("Enter");
    await expect(input).toHaveValue("Review $release-check ");
    expect(await added()).toEqual([]);
    await page.getByLabel("Choose files").setInputFiles({
      name: "notes.md",
      mimeType: "text/plain",
      buffer: Buffer.from("Review"),
    });
    await button("Send").click();
    await expect.poll(added).toEqual([skill.ref]);
    await expect(input).toHaveValue("");
    await expect(page.getByText(/^Read [0-9a-f]{12}$/)).toBeVisible();
    // The final text can arrive before the idle environment and its watch update.
    await expect
      .poll(async () => (await server.thread.environment({ id })).state)
      .toBe("ready");
    await button(/^MCP/).click();
    const connect = button(/playwright.*Connect/);
    await expect(connect).toBeEnabled();
    await connect.click();
    const consent = page.getByRole("dialog", { name: "Connect playwright?" });
    await expect(consent).toContainText(mcp.ref.revision);
    await expect(consent).toContainText('["--label","a b"]');
    await button("Cancel").click();
    expect(await added()).toEqual([skill.ref]);
    await connect.click();
    await expect(consent).toContainText(mcp.ref.revision);
    await button("Allow and connect").click();
    await expect.poll(added).toEqual([skill.ref, mcp.ref]);
    const disconnect = button(/playwright.*Disconnect/);
    await expect(disconnect).toBeEnabled();
    await disconnect.click();
    await expect.poll(added).toEqual([skill.ref]);
    await expect(connect).toBeEnabled();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await button("Create image from thread").click();
    await page.getByLabel("Image name").fill("reviewer");
    await expect(
      page.getByRole("checkbox", { name: /release-check/ }),
    ).toBeChecked();
    await button("Review image source").click();
    await expect(page.getByText("Conversation and attachments")).toBeVisible();
    await button("Save image source").click();
    await button("Build locally").click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "New agent" })
      .click();
    const image = await server.image.inspect({ ref: "reviewer:trial" });
    expect(image.skills).toEqual(["release-check"]);
    expect(image.mcp ?? []).toEqual([]);
    await expect(page.getByRole("combobox", { name: "Image" })).toHaveValue(
      "sha256:" + image.digest,
    );
  } finally {
    connection.close();
    await server.stop();
  }
});
