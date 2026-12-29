import { globSync, readFileSync, writeFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { daemon } from "./daemons";

test("Agents open the latest thread after reviewing history and a personal thread", async ({
  page,
}) => {
  const origin = process.env.THREADS_ORIGIN!;
  expect(origin).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
  const server = await daemon(origin, undefined, "codex");
  const { cwd, url } = server;
  try {
    writeFileSync(
      cwd + "/Tariboyfile.yaml",
      "schema_version: 4\nprompts:\n  - file: ./role.md\n",
    );
    writeFileSync(cwd + "/role.md", "Review the changes.");
    const image = await server.image.build({ name: "review", source: cwd });
    await server.thread.create({
      title: "Personal notes",
      cwd,
      harness: "codex",
      permission_mode: "ask",
    });
    await page.route(origin + "/ui/config", (route) =>
      route.fulfill({
        json: { default_server: { name: "Studio", url, mode: "local" } },
      }),
    );
    // Simulate a missed completion while the connection stays open.
    let dropped = false;
    let simulateLoss = true;
    await page.routeWebSocket(
      url.replace("http:", "ws:") + "/rpc",
      (socket) => {
        const upstream = socket.connectToServer();
        upstream.onMessage((frame) => {
          const { method, params } = JSON.parse(frame.toString());
          if (
            simulateLoss &&
            method === "daemon.changed" &&
            (params.result?.items?.[0]?.latest?.status === "completed" ||
              (params.result?.status === "completed" &&
                params.result.agent === "reviewer" &&
                params.result.last_run_id))
          ) {
            dropped = true;
            return;
          }
          socket.send(frame);
        });
      },
    );
    await page.goto(origin + "/w/default/threads");
    const button = (name: string) =>
      page.getByRole("button", { name, exact: true });
    const agents = page.getByRole("navigation", { name: "Agents" });
    await expect(agents).toBeVisible();
    await button("New agent").click();
    const name = "reviewer";
    await page.getByLabel("Name", { exact: true }).fill(name);
    await page
      .getByRole("combobox", { name: "Image" })
      .selectOption("sha256:" + image.digest);
    await page.getByLabel("Working directory").fill(cwd);
    const dialog = page.getByRole("dialog", { name: "New agent" });
    await expect(
      dialog.getByRole("button", { name: "Harness: Codex" }),
    ).toBeVisible();
    await expect(
      dialog.getByRole("button", { name: "Permissions: Ask for approval" }),
    ).toBeVisible();
    await dialog.getByRole("button", { name: /^Model:/ }).click();
    await page.getByLabel("Filter model").fill("review");
    await page.keyboard.press("Enter");
    await button("Create agent").click();
    await expect(button("Threads: New thread")).toBeVisible();

    async function run(prompt: string) {
      await page.getByRole("textbox", { name: "Message" }).fill(prompt);
      await button("Send").click();
      await expect(button("Allow once")).toHaveCount(2);
      await button("Allow once").first().click();
      await expect(button("Deny once")).toHaveCount(1);
      await button("Deny once").click();
      await expect(page.locator(".agent-bar .agent-state")).toHaveText("Idle", {
        timeout: 12000,
      });

      await expect(
        page.getByRole("region", { name: "Conversation" }),
      ).toContainText("t2");
      await expect(page.getByText("Generating")).toHaveCount(0);
      const [latest] = (await server.iteration.list({ name }))!;
      expect(latest.status).toBe("completed");
      const thread = await server.thread.get({ id: latest.thread_id! });
      const title =
        thread.native_title ||
        "Thread " + thread.id.replace(/^thread_/, "").slice(0, 8);
      await expect(button("Threads: " + title)).toBeVisible();
      return { title, run: latest.id };
    }

    await page.getByLabel("Choose files").setInputFiles({
      name: "notes.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("Test notes"),
    });
    const first = await run("Review the tests");
    const paths = globSync(server.base + "/attachments/attachment_*/*");
    expect(paths).toHaveLength(1);
    expect(readFileSync(paths[0], "utf8")).toBe("Test notes");
    expect(dropped).toBe(true);
    simulateLoss = false;
    const latest = await run("Review the docs");
    expect(latest.run).not.toBe(first.run);
    await button("Threads: " + latest.title).click();
    await page
      .getByRole("complementary", { name: "History" })
      .getByText(first.title, { exact: true })
      .click();
    await expect(button("Threads: " + first.title)).toBeVisible();
    await expect(button("View latest thread")).toBeVisible();
    await expect(page.getByRole("textbox", { name: "Message" })).toHaveCount(0);
    await button("Actions").click();
    await button("Run history").click();
    await page
      .getByText(
        "#" + latest.run.replace(/^iter_/, "").slice(0, 8) + " · manual",
        { exact: true },
      )
      .click();
    await button("Open thread").click();
    await expect(button("Threads: " + latest.title)).toBeVisible();
    await button("Threads: " + latest.title).click();
    await page
      .getByRole("complementary", { name: "History" })
      .getByText(first.title, { exact: true })
      .click();
    const threads = page.getByRole("navigation", { name: "Recent threads" });
    await expect(threads.getByRole("link")).toHaveCount(1);
    await threads.getByRole("link", { name: /Personal notes/ }).click();
    await expect(
      page.getByRole("heading", { name: "Personal notes" }),
    ).toBeVisible();
    await agents.getByRole("link", { name: /reviewer/ }).click();
    await expect(button("Threads: " + latest.title)).toBeVisible();
    await expect(page.getByRole("textbox", { name: "Message" })).toBeEnabled();
  } finally {
    await server.stop();
  }
});
