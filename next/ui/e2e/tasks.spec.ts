import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { anonymous, createConnection } from "@tariboy/client";
import { createCoreClient } from "@tariboy/core-client";
import { createTasksClient } from "@tariboy/tasks-client";
import { daemon, freeAddress } from "./daemons";

test("Tasks contributes the ranked queue and an existing agent’s goal", async ({
  page,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(15000);
  const host = new URL("http://" + (await freeAddress()));
  const server = await daemon(host.origin);
  const connection = createConnection({
    baseUrl: server.url,
    auth: anonymous(),
  });
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const link = page.getByRole("link", { name: "Tasks", exact: true });
  const watches = new Set<string>();
  page.on("websocket", (socket) =>
    socket.on("framesent", ({ payload }) => {
      const { method, params } = JSON.parse(String(payload));
      if (method === "daemon.watch") watches.add(params.method);
    }),
  );
  const agent = "ben";
  const { items } = createTasksClient(connection);
  const snapshot = async (name: string) => {
    await page.evaluate(() => document.fonts.ready);
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth),
    ).toBeLessThanOrEqual(page.viewportSize()!.width);
    await page.screenshot({
      path: test.info().outputPath(name + ".png"),
      animations: "disabled",
    });
  };
  try {
    for (const id of ["ui", "tasks"]) {
      const dir = resolve(
        process.env.TARIBOY_BROWSER_BIN ?? "bin",
        "modules",
        id,
      );
      const { permissions } = JSON.parse(
        readFileSync(dir + "/module.json", "utf8"),
      );
      server.module("install", dir, "--approved", JSON.stringify(permissions));
    }
    server.module("config", "set", "ui", "listen", host.host);
    // Chromium keeps established WebSockets open in offline emulation.
    await page.addInitScript(() => {
      window.WebSocket = class extends WebSocket {
        constructor(...args: ConstructorParameters<typeof WebSocket>) {
          super(...args);
          window.addEventListener("offline", () => this.close(), {
            once: true,
          });
        }
      };
    });
    await page.addInitScript(
      (url) =>
        localStorage.setItem(
          "tariboy.workspaces",
          JSON.stringify({
            servers: [{ id: "a", name: "Local", mode: "local", url }],
            groups: [{ id: "default", name: "Default", serverIds: ["a"] }],
          }),
        ),
      server.url,
    );
    server.module("enable", "ui");
    await page.goto(host.origin + "/w/default/threads");
    await expect(button("New agent")).toBeVisible();
    await expect(link).toHaveCount(0);
    server.module("enable", "tasks");
    const image = await server.image.build({
      name: "worker",
      source: resolve("store/images/basic-with-tasks"),
    });
    await createCoreClient(connection).core.agent.create({
      name: agent,
      harness: "opencode",
      image: "sha256:" + image.digest,
      cwd: server.cwd,
      permission_mode: "default",
    });
    await page.reload();
    await expect(link).toBeVisible({ timeout: 15000 });
    await link.press("Enter");
    await button("Create queue").click();
    await snapshot("tasks-new-queue");
    await page.getByLabel("Prefix").fill("DEV");
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("checkbox", { name: agent }).check();
    await dialog.getByRole("button", { name: "Create queue" }).click();
    await expect(dialog).toHaveCount(0);
    expect((await items.queues({}))?.[0].owners).toEqual([agent]);
    for (const [title, importance] of [
      ["Check the recovery logs", "2"],
      ["Reproduce a dropped connection", "1"],
    ]) {
      if (importance === "1") {
        // Exercise keyboard activation on the default queue after reload.
        await page.reload();
        await expect(button("New task")).toBeEnabled();
        await button("New task").press("Enter");
      } else {
        // Queue creation can trigger another sync. Click waits for an enabled control.
        await button("New task").click();
      }
      await expect(dialog.getByLabel("Title")).toBeFocused();
      await dialog.getByLabel("Title").fill(title);
      await dialog.getByLabel("Importance").fill(importance);
      if (importance === "1") {
        await dialog.getByLabel("Title").focus();
        await items.queueCreate({ queue: "AAA" });
        await items.create({
          queue: "AAA",
          title: "Handle a production outage",
          priority: "P0",
        });
        await expect(page.getByText("AAA", { exact: true })).toBeVisible();
        await expect(dialog).toHaveAccessibleName(/New task in DEV/);
        await expect(dialog.getByLabel("Title")).toBeFocused();
        await snapshot("tasks-new-task");
      }
      await dialog.getByRole("button", { name: "Create task" }).click();
      await expect(dialog).toHaveCount(0);
      await expect(page.getByRole("heading", { name: title })).toBeVisible();
    }
    expect((await items.show({ key: "DEV-2" })).queue).toBe("DEV");
    const rows = page
      .getByRole("region", { name: "Task queue" })
      .locator("[data-task]");
    await expect(rows).toHaveText([/DEV-2/, /DEV-1/]);
    await page
      .getByRole("combobox", { name: "Assignee", exact: true })
      .selectOption(agent);
    await expect
      .poll(async () => (await items.show({ key: "DEV-2" })).assignee)
      .toBe(agent);
    const comment = "Check that the request ID stays the same.";
    await page.getByLabel("Comment on DEV-2").fill(comment);
    await button("Post comment").click();
    await expect(page.getByText(comment)).toBeVisible();
    await expect(page.getByText("Task goal")).toHaveCount(0);
    await page.setViewportSize({ width: 1440, height: 900 });
    await snapshot("tasks-queue");
    await page.setViewportSize({ width: 320, height: 568 });
    await expect(button("Back to queue")).toBeVisible();
    await snapshot("tasks-detail-small");
    await button("Back to queue").press("Enter");
    await expect(rows.first()).toBeFocused();
    await expect(rows.first()).toBeVisible();
    await snapshot("tasks-queue-small");
    await page.setViewportSize({ width: 1440, height: 900 });
    // The global first row (AAA-1) stays unchanged throughout.
    const key = "DEV-1";
    await rows.last().click();
    await expect(page.locator(".task-detail h2")).toBeFocused();
    const draft = page.getByLabel("Comment on DEV-1");
    await draft.fill("Keep the selection while the queue changes.");
    await draft.evaluate((node: HTMLTextAreaElement) =>
      node.setSelectionRange(5, 18),
    );
    const status = page.getByRole("combobox", { name: "Task status" });
    const first = await items.show({ key });
    await items.update({ key, version: first.version, status: "waiting" });
    await expect(status).toHaveValue("Waiting");
    expect(watches.has("tasks.items.revision")).toBe(true);
    const change = page.locator(".ledger-update");
    await expect(change).toContainText(/DEV-1.*Open.*Waiting/);
    const text = "The recovery log is ready for review.";
    await items.comment({ key, text });
    await expect(page.getByText(text, { exact: true })).toBeVisible();
    const latest = await items.show({ key });
    await items.update({ key, version: latest.version, importance: BigInt(0) });
    await expect(rows).toHaveText([/DEV-1/, /DEV-2/]);
    await expect(change).toContainText(/DEV-1.*Importance 2.*0/);
    await expect(draft).toBeFocused();
    await expect(draft).toHaveJSProperty("selectionStart", 5);
    await expect(draft).toHaveJSProperty("selectionEnd", 18);
    await snapshot("tasks-live");
    await page.setViewportSize({ width: 390, height: 844 });
    await snapshot("tasks-live-detail");
    await button("Back to queue").click();
    await snapshot("tasks-live-mobile");
    await page.setViewportSize({ width: 1440, height: 900 });
    await rows.first().click();
    await expect(draft).toHaveValue(
      "Keep the selection while the queue changes.",
    );
    await expect(button("Post comment")).toBeEnabled();
    await page.context().setOffline(true);
    await expect(button("Post comment")).toBeDisabled();
    await expect(page.locator(".ledger-live strong")).toHaveText("Offline");
    await expect(draft).toBeEditable();
    await draft.fill("Still drafting offline.");
    const offline = await items.show({ key });
    await items.done({ key, version: offline.version });
    await expect(status).toHaveValue("Waiting");
    await page.context().setOffline(false);
    await expect(status).toHaveValue("Done", { timeout: 15000 });
    await expect(page.locator(".ledger-live strong")).toHaveText("Live");
    await expect(draft).toHaveValue("Still drafting offline.");
    await expect(button("Post comment")).toBeEnabled();
    expect((await items.comments({ key }))?.map((row) => row.text)).toEqual([
      text,
    ]);
    await items.owners({ queue: "DEV", operation: "remove", agent });
    await items.queueCreate({ queue: "OPS" });
    await expect(page.getByText("OPS", { exact: true })).toBeVisible();
    await page.getByText("Manage queues", { exact: true }).click();
    await expect(
      dialog.getByRole("checkbox", { name: agent }),
    ).not.toBeChecked();
    const mode = dialog.getByLabel("Reply automation");
    await expect(mode).toHaveValue("semi");
    await mode.selectOption("automatic");
    await dialog.getByRole("button", { name: /^Save/ }).click();
    await expect(dialog).toHaveCount(0);
    const request = await items.comment({
      key: "DEV-2",
      text: "@ben Can you verify the timeout?",
    });
    await expect(rows.last()).toContainText("Waiting for @ben");
    await button("Filters").click();
    await dialog
      .getByRole("combobox", { name: "Waiting for", exact: true })
      .selectOption(agent);
    await button("Apply filters").click();
    await expect(rows).toHaveCount(1);
    await rows.first().click();
    await expect(status).toHaveValue("Waiting");
    await snapshot("tasks-replies");
    await page.setViewportSize({ width: 320, height: 568 });
    await snapshot("tasks-replies-small");
    await page.getByRole("link", { name: "#" + request.id }).click();
    await expect(page.locator(":focus")).toContainText(request.text);
    await page.getByRole("button", { name: /Dismiss.*ben/i }).click();
    await expect(status).toHaveValue("Open");
    await expect(rows).toHaveCount(0);
    await page.setViewportSize({ width: 1440, height: 900 });
    const openSettings = async () => {
      await page.goto(host.origin + "/w/default/threads");
      await page
        .getByRole("navigation", { name: "Agents" })
        .getByRole("link", { name: /ben/ })
        .click();
      await button("Agent settings").click();
      await expect(dialog).toBeVisible();
    };
    await openSettings();
    await expect(page.getByLabel("Task to pin")).toHaveValue("DEV-2");
    await button("Pin goal").click();
    await expect(page.getByText(/Pinned goal/)).toBeVisible();
    expect((await items.goal({ agent })).pinned).toBe("DEV-2");
    await snapshot("agent-goal");
    await button("Reset goal").click();
    await expect(page.getByText(/Automatic selection/)).toBeVisible();
    expect((await items.goal({ agent })).pinned).toBeFalsy();
    await items.pin({ agent, key: "DEV-2" });
    await expect(page.getByText(/Pinned goal/)).toBeVisible();
    await items.reset({ agent });
    await expect(page.getByText(/Automatic selection/)).toBeVisible();
    server.module("disable", "tasks");
    await openSettings();
    await expect(link).toHaveCount(0);
    await expect(page.getByText("Task goal")).toHaveCount(0);
  } finally {
    connection.close();
    await server.stop();
  }
});
