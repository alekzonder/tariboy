import { createHash } from "node:crypto";
import { globSync, mkdirSync, writeFileSync } from "node:fs";
import { expect, test as base, type Page } from "@playwright/test";
import { anonymous, createConnection, RpcError } from "@tariboy/client";
import {
  createCoreClient,
  type CoreThreadGetResult,
} from "@tariboy/core-client";
import { daemon } from "./daemons";

type Daemon = Awaited<ReturnType<typeof daemon>>;
const test = base.extend<{ servers: { a: Daemon; b: Daemon; origin: string } }>(
  {
    servers: async ({ page }, use) => {
      const origin = process.env.THREADS_ORIGIN!;
      expect(origin).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
      const a = await daemon(origin);
      try {
        const b = await daemon(origin);
        try {
          await page.context().route(origin + "/ui/config", (route) =>
            route.fulfill({
              json: {
                default_server: { name: "Studio A", url: a.url, mode: "local" },
              },
            }),
          );
          await use({ a, b, origin });
        } finally {
          await b.stop();
        }
      } finally {
        await a.stop();
      }
    },
  },
);

async function capture(page: Page, name: string) {
  const { width } = page.viewportSize()!;
  await page.evaluate(() => document.fonts.ready);
  await expect(page.locator("html, .canvas")).toHaveCount(2);
  expect(
    await page
      .locator(
        "html, .canvas, .fields, .panel-body, .studio-grid, .studio-start",
      )
      .evaluateAll((nodes) =>
        nodes.every((node) => node.scrollWidth <= node.clientWidth),
      ),
  ).toBe(true);
  await page.screenshot({
    path: "ui/thread-screenshots/" + name + "-" + width + ".png",
    animations: "disabled",
  });
}

const recentThreads = (page: Page) =>
  page.getByRole("navigation", { name: "Recent threads" });

async function showSidebar(page: Page) {
  const toggle = page.getByRole("button", { name: "Toggle sidebar" });
  if ((await toggle.getAttribute("aria-expanded")) === "false")
    await toggle.press("Enter");
  await expect(recentThreads(page)).toBeVisible();
}

async function newThread(page: Page) {
  await showSidebar(page);
  await page
    .getByRole("link", { name: "New thread", exact: true })
    .press("Enter");
  await expect(
    page.getByRole("heading", { name: "What are we working on?" }),
  ).toBeVisible();
}

async function connectB(page: Page, b: Daemon) {
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  await showSidebar(page);
  await button("Workspace settings").press("Enter");
  await button("Add server").press("Enter");
  await page.getByLabel("Server name").fill("Studio B");
  await page.getByLabel("Server URL").fill(b.url);
  await button("Add server").press("Enter");
  await expect(page.getByText("Connected", { exact: true })).toHaveCount(2);
  await button("Back to threads").press("Enter");
  await expect(button("Open directory")).toBeVisible();
  if (page.viewportSize()!.width <= 760)
    await expect(button("Toggle sidebar")).toHaveAttribute(
      "aria-expanded",
      "false",
    );
  await newThread(page);
}

function savedDrafts(page: Page) {
  return page.evaluate(async () => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open("tariboy.drafts");
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
    const read = db.transaction("drafts").objectStore("drafts").getAll();
    db.close();
    return new Promise<unknown[]>((resolve, reject) => {
      read.onsuccess = () => resolve(read.result);
      read.onerror = () => reject(read.error);
    });
  });
}

const savedSettings = JSON.stringify({
  harnesses: { opencode: { permission_mode: "default" } },
  lastHarness: "opencode",
});

test("warns before reloading only while draft writes are pending", async ({
  page,
  servers: { a, origin },
}) => {
  await a.thread.create({
    title: "Pending draft",
    cwd: a.cwd,
    harness: "opencode",
    permission_mode: "default",
  });
  await page.goto(origin + "/w/default/threads");
  await recentThreads(page)
    .getByRole("link", { name: /Pending draft/ })
    .click();
  const input = page
    .locator(".canvas")
    .getByRole("textbox", { name: "Message" });
  await input.fill("First edit");
  await expect.poll(() => savedDrafts(page)).toContain("First edit");

  // Keep a read transaction open so IndexedDB queues both edits behind it.
  const release = await page.evaluateHandle(async () => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open("tariboy.drafts");
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
    const store = db.transaction("drafts").objectStore("drafts");
    let held = true;
    function read() {
      if (held) store.count().onsuccess = read;
    }
    read();
    return () => {
      held = false;
      db.close();
    };
  });
  await input.fill("Second edit");
  await input.fill("Latest edit");
  const prompts: string[] = [];
  page.on("dialog", async (dialog) => {
    prompts.push(dialog.type());
    await dialog.dismiss();
  });
  await page.evaluate(() => location.reload());
  await expect.poll(() => prompts).toEqual(["beforeunload"]);
  await release.evaluate((resume) => resume());
  await expect.poll(() => savedDrafts(page)).toContain("Latest edit");
  await page.reload();
  await expect(input).toHaveValue("Latest edit");
  expect(prompts).toEqual(["beforeunload"]);
});

test("remembers Default on B without creating", async ({
  page,
  servers: { a, b, origin },
}) => {
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  async function directory(server: Daemon, path: string) {
    await button("Open directory").click();
    await page.getByRole("button", { name: /^Server:/ }).click();
    await page
      .getByRole("option", { name: server === b ? "Studio B" : "Studio A" })
      .click();
    await page.getByLabel("Directory", { exact: true }).fill(path);
    await button("Use directory").click();
    await expect(
      page.getByRole("button", { name: /^Permissions:/ }),
    ).toBeEnabled();
  }
  await page.goto(origin + "/w/default/threads");
  await connectB(page, b);
  await directory(b, b.cwd);
  await button("Permissions: Choose permissions").click();
  await page.getByRole("option", { name: "Default" }).click();
  await expect(button("Permissions: Default")).toBeVisible();
  await expect.poll(() => savedDrafts(page)).toContain(savedSettings);
  await page.reload();
  const other = b.cwd + "/other";
  mkdirSync(other);
  await directory(b, other);
  await expect(button("Permissions: Default")).toBeVisible();
  expect((await b.thread.list({})) ?? []).toHaveLength(0);
  await directory(a, a.cwd);
  await expect(button("Permissions: Choose permissions")).toBeVisible();
  expect((await a.thread.list({})) ?? []).toHaveLength(0);
});

for (const width of [1366, 320]) {
  test("createsOnB at " + width + "px", async ({ page, servers }) => {
    const { a, b, origin } = servers;
    await page.setViewportSize({ width, height: 800 });
    await page.goto(origin + "/w/default/threads");
    const button = (name: string) =>
      page.getByRole("button", { name, exact: true });
    await expect(button("Open directory")).toBeVisible();
    await expect(button("Create empty thread")).toBeDisabled();
    await capture(page, "empty");
    await connectB(page, b);
    await button("Open directory").press("Enter");
    await button("Server: Studio A").press("Enter");
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    await expect(button("Server: Studio B")).toBeFocused();
    await page.keyboard.press("Tab");
    const directory = page.getByRole("textbox", {
      name: "Directory",
      exact: true,
    });
    await expect(directory).toBeFocused();
    await directory.fill("relative");
    await expect(page.locator("#path-help")).toContainText(
      "absolute path on Studio B",
    );
    await expect(button("Use directory")).toBeDisabled();
    await directory.fill(b.cwd);
    const title = "Review release notes";
    await page.getByLabel("Title", { exact: true }).fill(title);
    await button("Use directory").press("Enter");
    await expect(button("Harness: OpenCode")).toBeVisible();
    const permissions = button("Permissions: Choose permissions");
    await expect(permissions).toBeEnabled();
    await expect(button("Create empty thread")).toBeDisabled();
    await permissions.press("Enter");
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    await expect(button("Permissions: Default")).toBeFocused();
    await expect(button("Create empty thread")).toBeEnabled();
    await capture(page, "create");
    await button("Create empty thread").press("Enter");
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    const rows = await b.thread.list({});
    expect(rows).toHaveLength(1);
    const thread = rows![0];
    expect(thread).toMatchObject({
      title,
      cwd: b.cwd,
      harness: "opencode",
      permission_mode: "default",
      status: "new",
    });
    expect(thread.run_id).toBeFalsy();
    expect(thread.request_id).toBeFalsy();
    expect((await a.thread.list({})) ?? []).toHaveLength(0);
    const path = new URL(page.url()).pathname;
    expect(path).toMatch(
      new RegExp("^/w/default/s/[^/]+/threads/" + thread.id + "$"),
    );
    await capture(page, "opened");
    const labels = page
      .getByRole("button", { name: /^Model and effort:/ })
      .locator("span");
    await expect(labels).toHaveText(["Default model", "· Default effort"]);
    for (const label of await labels.all())
      expect(
        await label.evaluate((node) => node.scrollWidth - node.clientWidth),
      ).toBe(0);
    await showSidebar(page);
    const item = recentThreads(page).getByRole("link", {
      name: /Review release notes/,
    });
    await expect(item).toHaveAttribute("href", path);
    await expect(item).toContainText("Studio B");
    await expect(item).toHaveAttribute(
      "title",
      title + " · Studio B · " + b.cwd,
    );
    await capture(page, "list");
    await newThread(page);
    const recent = page
      .locator(".studio-projects")
      .getByRole("button", { name: /Studio B/ });
    await expect(recent).toContainText(b.cwd);
    await expect(recent).toHaveAttribute("aria-pressed", "true");
    await expect(
      page
        .locator(".studio-projects")
        .getByRole("button", { name: /Studio A/ }),
    ).toHaveCount(0);
    await showSidebar(page);
    await item.press("Enter");
    await expect(page).toHaveURL(origin + path);
    const input = page
      .locator(".canvas")
      .getByRole("textbox", { name: "Message" });
    await input.fill("Only B");
    await a.thread.create({
      title: "Review on A",
      cwd: a.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await showSidebar(page);
    await recentThreads(page)
      .getByRole("link", { name: /Review on A/ })
      .press("Enter");
    await expect(input).toHaveValue("");
    await input.fill("Only A");
    await showSidebar(page);
    await item.press("Enter");
    await expect(input).toHaveValue("Only B");
    await expect.poll(() => savedDrafts(page)).toContain("Only A");
    await page.reload();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    await expect(input).toHaveValue("Only B");
    const settings = page.getByRole("dialog", { name: "Thread settings" });
    async function action(name: string) {
      await button("Thread settings").press("Enter");
      await settings.getByRole("link", { name, exact: true }).press("Enter");
      await expect(settings).toBeHidden();
      await expect(page.locator(".canvas")).toHaveJSProperty("inert", false);
    }
    await action("Rename");
    await expect(page).toHaveURL(origin + path + "/rename");
    const rename = page.getByRole("textbox", { name: "Title", exact: true });
    await expect(rename).toHaveValue(title);
    await rename.fill("Final review");
    await expect(rename).toBeFocused();
    await expect(rename).toHaveValue("Final review");
    const [write] = await Promise.all([
      page.waitForRequest(
        (request) =>
          request.url() === b.url + "/rpc" &&
          request.method() === "POST" &&
          request.postDataJSON().method === "core.thread.update",
        { timeout: 5000 },
      ),
      button("Rename thread").press("Enter"),
    ]);
    const renamed = { id: thread.id, title: "Final review" };
    expect(write.postDataJSON().params).toEqual(renamed);
    const response = await write.response();
    expect(response?.ok()).toBe(true);
    expect((await response!.json()).result).toMatchObject(renamed);
    await expect(page).toHaveURL(origin + path);
    await expect(
      page.getByRole("heading", { name: renamed.title, exact: true }),
    ).toBeVisible();
    await button("Thread settings").press("Enter");
    await expect(settings).toBeVisible();
    await expect(button("Permissions: Default")).toBeEnabled();
    await expect(button("Save changes")).toBeDisabled();
    await capture(page, "settings");
    const cwd = b.cwd + "/.";
    await page.getByLabel("Directory").fill(cwd);
    await expect(button("Save changes")).toBeEnabled();
    const update = page.waitForRequest(
      (request) =>
        request.url() === b.url + "/rpc" &&
        request.method() === "POST" &&
        request.postDataJSON().method === "core.thread.update",
    );
    await button("Save changes").press("Enter");
    expect((await update).postDataJSON().params).toEqual({
      id: thread.id,
      cwd,
    });
    await expect(settings).toBeHidden();
    await expect(input).toHaveValue("Only B");
    expect(await b.thread.get({ id: thread.id })).toMatchObject({
      status: "new",
      title: "Final review",
      permission_mode: "default",
      cwd: b.cwd,
    });
    const kept = await b.thread.create({
      title: "Another B",
      cwd: b.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await action("Delete thread");
    await expect(page.getByText(/Project files/)).toBeVisible();
    expect((await b.thread.list({}))?.length).toBe(2);
    await capture(page, "delete");
    await page.route(b.url + "/rpc", async (route) => {
      const request = route.request();
      if (
        request.method() !== "POST" ||
        request.postDataJSON().method !== "core.thread.remove"
      )
        return route.continue();
      const response = await route.fetch({ maxRetries: 0, maxRedirects: 0 });
      // Force the thread watch to remove the form before delivering the HTTP receipt.
      await expect(page.locator(".canvas").getByRole("status")).toHaveText(
        "Working…",
      );
      await route.fulfill({ response });
    });
    await button("Confirm deletion").press("Enter");
    await expect(
      page.getByRole("heading", { name: "What are we working on?" }),
    ).toBeVisible();
    expect((await b.thread.list({}))?.map((row) => row.id)).toEqual([kept.id]);
    await expect
      .poll(async () => (await savedDrafts(page)).sort())
      .toEqual(["Only A", savedSettings]);
    await showSidebar(page);
    await recentThreads(page)
      .getByRole("link", { name: /Another B/ })
      .press("Enter");
    await input.fill("Temporary B");
    await expect
      .poll(async () => (await savedDrafts(page)).sort())
      .toEqual(["Only A", "Temporary B", savedSettings]);
    await showSidebar(page);
    await button("Workspace settings").press("Enter");
    await page
      .locator(".canvas")
      .getByRole("link", { name: /Studio B/ })
      .click();
    await button("Forget Studio B").press("Enter");
    await button("Confirm deletion").press("Enter");
    await expect.poll(() => savedDrafts(page)).toEqual(["Only A"]);
  });
}

for (const width of [1366, 320]) {
  test("sendAndCancel at " + width + "px", async ({ page, servers }) => {
    const { a, origin } = servers;
    const title = "Review thread permissions";
    const { id } = await a.thread.create({
      title,
      cwd: a.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await page.setViewportSize({ width, height: 800 });
    await page.goto(origin + "/w/default/threads");
    const canvas = page.locator(".canvas");
    await showSidebar(page);
    const open = recentThreads(page).getByRole("link", {
      name: /Review thread permissions/,
    });
    await open.press("Enter");
    const input = canvas.getByRole("textbox", { name: "Message" });
    const send = canvas.getByRole("button", { name: "Send", exact: true });
    const cancel = canvas.getByRole("button", { name: "Cancel turn" });
    const waiting = canvas.getByText("Waiting for permission");
    const status = canvas.locator(".activity");
    const requests: string[] = [];
    await page.route(a.url + "/rpc", async (route) => {
      const req = route.request();
      const body = req.method() === "POST" ? req.postDataJSON() : undefined;
      if (body?.method !== "core.thread.send") return route.continue();
      requests.push(body.params.client_request_id);
      if (requests.length > 1) return route.continue();
      // Deliver the write to the real daemon and drop only its first HTTP reply.
      await route.fetch({ maxRetries: 0, maxRedirects: 0 });
      await route.abort("failed");
    });
    await input.fill("Check the permissions");
    await input.press("Shift+Enter");
    await input.pressSequentially("Ask before changing files.");
    await expect(send).toBeEnabled();
    await input.press("Enter");
    await expect(input).toHaveValue("");
    await expect(canvas.getByText("begin", { exact: true })).toBeVisible();
    await expect(waiting).toBeVisible();
    await expect(cancel).toBeEnabled();
    await expect(
      canvas
        .getByRole("region", { name: "Conversation" })
        .getByText(/Check the permissions/),
    ).toHaveCount(1);
    await expect(canvas.getByText(/Delivery status unknown/)).toHaveCount(0);
    expect(requests).toEqual([expect.any(String)]);
    await capture(page, "permission");
    await newThread(page);
    await showSidebar(page);
    await expect(open).toContainText("Needs approval");
    await open.press("Enter");
    await expect(waiting).toBeVisible();
    await expect(canvas.getByText("begin", { exact: true })).toBeVisible();
    await expect(cancel).toBeEnabled();
    await cancel.press("Enter");
    await expect(status).toHaveText("Turn stopped · Ready");
    expect(requests).toHaveLength(1);
    await expect(input).toBeFocused();
    await input.fill("Review the new thread composer");
    await expect(send).toBeEnabled();
    await send.press("Enter");
    await expect(waiting).toBeVisible();
    await input.fill("Try a follow-up");
    await expect(send).toBeEnabled();
    await expect(cancel).toBeHidden();
    await input.press("Enter");
    await input.fill("Save this draft");
    await expect(canvas.getByText(/Failed to send/)).toBeVisible();
    expect(new Set(requests).size).toBe(3);
    await expect(input).toHaveValue("Save this draft");
    await expect(canvas.getByRole("button", { name: "Retry" })).toBeEnabled();
    await canvas.getByRole("button", { name: "Dismiss" }).press("Enter");
    await decideFromAnotherClient(a, id, page);
    await expect(waiting).toBeHidden();
    await expect(status).toHaveText("ready");
    await expect(canvas.locator("pre code")).toContainText(
      "const ready = true;",
    );
    await expect(input).toHaveValue("Save this draft");
    await capture(page, "conversation");
    await input.fill("reject");
    await input.press("Enter");
    await expect(
      canvas.getByText("The harness rejected this message."),
    ).toBeVisible();
  });
}

async function decideFromAnotherClient(server: Daemon, id: string, page: Page) {
  const connection = createConnection({
    baseUrl: server.url,
    auth: anonymous(),
  });
  const reader = createCoreClient(connection).core.thread;
  let latest: CoreThreadGetResult | undefined;
  let failure: Error | undefined;
  try {
    const stop = await reader.list.watch(
      {},
      (rows) => {
        latest = rows?.find((row) => row.id === id);
      },
      (error) => {
        failure = error;
      },
    );
    await expect.poll(() => latest?.permissions?.length).toBe(2);
    const [first, second] = latest!.permissions!;
    expect(first.Options).toEqual([
      { id: "deny", decision: "deny", label: "Deny once", scope: "once" },
    ]);
    const answer = {
      id,
      permission: first.PermissionID,
      choice: first.Options![0].id,
    };
    const deny = page.getByRole("button", { name: "Deny once", exact: true });
    await expect(deny).toHaveCount(2);
    await expect(
      page.locator(".permission").getByText("Tool details unavailable"),
    ).toHaveCount(2);
    const input = page.getByRole("textbox", { name: "Message" });
    await input.focus();
    await capture(page, "permissions");
    await server.thread.respond(answer);
    await expect(deny).toHaveCount(1);
    await expect(input).toBeFocused();
    await expect(
      page.getByRole("button", { name: "Attention center (1)" }),
    ).toBeVisible();
    await expect.poll(() => latest?.permissions).toEqual([second]);
    expect(latest?.status).toBe("permission");
    await expect(server.thread.respond(answer)).rejects.toBeInstanceOf(
      RpcError,
    );
    expect((await reader.get({ id })).permissions).toEqual([second]);
    const write = page.waitForRequest(
      (request) =>
        request.url() === server.url + "/rpc" &&
        request.method() === "POST" &&
        request.postDataJSON().method === "core.thread.respond",
    );
    await deny.press("Enter");
    expect((await write).postDataJSON().params).toEqual({
      id,
      permission: second.PermissionID,
      choice: second.Options![0].id,
    });
    await expect(deny).toHaveCount(0);
    await expect(input).toBeFocused();
    await expect.poll(() => latest?.status).toBe("ready");
    await stop();
    expect(failure).toBeUndefined();
  } finally {
    connection.close();
  }
}

test.afterEach(async ({ page, servers }, info) => {
  if (
    info.status === info.expectedStatus ||
    page.isClosed() ||
    !page.url().startsWith(servers.origin + "/w/")
  )
    return;
  const width = page.viewportSize()!.width;
  const creation = info.title.startsWith("createsOnB");
  const stage = creation ? "actions" : "conversation";
  await page.screenshot({
    path: "ui/thread-screenshots/failed-" + stage + "-" + width + ".png",
    animations: "disabled",
    mask: [
      page.locator(
        "input, textarea, dialog, .sidebar, .inspector, .meta span, .bubble, .markdown, .step, .permission, .review-request, .compose details, .thread-page p, [role=alert], .thread-page details",
      ),
    ],
  });
  if (creation) {
    console.info(
      "Thread action state",
      await page.evaluate(() => ({
        focus: document.activeElement?.tagName,
        drawer: !!document.querySelector("main.drawer"),
        inert: !!document.querySelector(".canvas[inert]"),
        action: location.pathname.endsWith("/rename"),
        renamed:
          document.querySelector(".canvas h1")?.textContent === "Final review",
        original:
          document.querySelector(".canvas h1")?.textContent ===
          "Review release notes",
        submittedTitle:
          document.querySelector<HTMLInputElement>("input[name=title]")
            ?.value === "Final review",
        alert: !!document.querySelector(".canvas [role=alert]"),
      })),
    );
    console.info(
      "Rename persisted on B",
      (await servers.b.thread.list({}))?.some(
        (row) => row.title === "Final review",
      ),
    );
    return;
  }
  for (const {
    status,
    request_id,
    permissions,
  } of (await servers.a.thread.list({})) ?? []) {
    console.info("Synthetic thread", {
      status,
      active: !!request_id,
      permissions: permissions?.length ?? 0,
    });
  }
});

test("restores the reading position and reports a new run after leaving the thread", async ({
  page,
  servers,
}) => {
  const { a, origin } = servers;
  const { id } = await a.thread.create({
    title: "Test session recovery",
    cwd: a.cwd,
    harness: "opencode",
    permission_mode: "default",
  });
  const canvas = page.locator(".canvas");
  const open = recentThreads(page).getByRole("link", {
    name: /Test session recovery/,
  });
  const feed = canvas.getByRole("region", { name: "Conversation" });
  await page.goto(origin + "/w/default/threads");
  await open.press("Enter");
  const input = canvas.getByRole("textbox", { name: "Message" });
  await input.fill("Review composer accessibility");
  await expect(
    canvas.getByRole("button", { name: "Send", exact: true }),
  ).toBeEnabled();
  await input.press("Enter");
  await canvas
    .getByRole("button", { name: "Deny once", exact: true })
    .press("Enter");
  await expect(canvas.locator(".activity")).toHaveText("ready");
  await expect(feed.locator("pre code")).toContainText("const ready = true;");
  await expect(canvas.getByText(/Some live output may be missing/)).toHaveCount(
    0,
  );
  const step = feed.locator("details").filter({ hasText: /git status/ });
  await step.locator("summary").press("Enter");
  await expect(step).toHaveJSProperty("open", true);
  await page.evaluate(() => document.fonts.ready);
  await feed.press("Home");
  await expect.poll(() => feed.evaluate((el) => el.scrollTop)).toBe(0);
  expect(
    await feed.evaluate((el) => el.scrollHeight - el.clientHeight),
  ).toBeGreaterThan(100);
  const prompt = feed.getByText("Review composer accessibility", {
    exact: true,
  });
  const offset = () =>
    prompt.evaluate(
      (node) =>
        node.getBoundingClientRect().top -
        node.closest(".messages")!.getBoundingClientRect().top,
    );
  await expect(prompt).toBeInViewport();
  const reading = await offset();
  const url = page.url();
  await newThread(page);
  await open.press("Enter");
  // Native history can insert a row above the previously visible prompt.
  await expect(feed.getByText("history", { exact: true })).toBeVisible();
  await expect(step).toHaveJSProperty("open", true);
  await expect(prompt).toBeInViewport();
  await expect
    .poll(async () => Math.abs((await offset()) - reading))
    .toBeLessThanOrEqual(1);
  const old = await a.thread.get({ id });
  await newThread(page);
  await expect(open).toBeVisible();
  await a.thread.unload({ id });
  await expect
    .poll(async () => (await a.thread.get({ id })).status)
    .toBe("unloaded");
  // A fresh tab has no conversation cache. Only ACP session/load emits this text.
  const reader = await page.context().newPage();
  try {
    await reader.goto(url);
    await expect(
      reader
        .getByRole("region", { name: "Conversation" })
        .getByText("history", { exact: true }),
    ).toBeVisible();
    expect((await a.thread.get({ id })).status).toBe("unloaded");
  } finally {
    await reader.close();
  }
  await a.thread.send({
    id,
    text: "Resume the release review",
    client_request_id: "external",
  });
  await expect
    .poll(async () => (await a.thread.get({ id })).status)
    .toBe("permission");
  const next = await a.thread.get({ id });
  expect(next.run_id).toBeTruthy();
  expect(next.run_id).not.toBe(old.run_id);
  await open.press("Enter");
  await expect(
    canvas.getByText(/Some live output may be missing/),
  ).toBeVisible();
  await expect(feed.getByText("Resume the release review")).toHaveCount(1);
  await expect(feed.getByText("Review composer accessibility")).toHaveCount(1);
  await capture(page, "new-run");
  await canvas.getByRole("button", { name: "Cancel turn" }).press("Enter");
  await expect(canvas.locator(".activity")).toHaveText("Turn stopped · Ready");
});

test("archive search keeps the page across servers and restores on the original server", async ({
  page,
  servers: { origin, a, b },
}) => {
  for (let i = 0; i < 43; i++) {
    const host = i % 2 ? a : b;
    const { id } = await host.thread.create({
      title: "Встреча №" + i,
      cwd: host.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await host.thread.archive({ id });
  }
  await page.goto(origin + "/w/default/threads");
  await connectB(page, b);
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const archive = page.getByRole("link", { name: "Archive", exact: true });
  await expect(archive).toContainText("43");
  await archive.click();
  const results = page.locator(".archive-result");
  const search = page.getByRole("searchbox", { name: "Search threads" });
  await search.fill("СТРЕЧА");
  await expect(results).toHaveCount(20);
  await expect(results.first()).toContainText("№42");
  await button("Older").click();
  await expect(results.first()).toContainText("№22");
  await button("Older").click();
  await expect(results).toHaveCount(3);
  await expect(results.last()).toContainText("№0");
  await results.last().locator("strong").click();
  await button("Back to archive").click();
  await expect(search).toHaveValue("СТРЕЧА");
  await expect(results).toHaveCount(3);
  await button("Restore Встреча №0").click();
  await expect(results).toHaveCount(2);
  await expect(archive).toContainText("42");
  expect((await b.thread.list({}))?.map((t) => t.title)).toEqual([
    "Встреча №0",
  ]);
  await button("Newer").click();
  await expect(results.first()).toContainText("№22");
  await search.fill("studio");
  await expect(page.getByText("No matching threads")).toBeVisible();
  await search.fill("№1");
  await expect(results).toHaveCount(11);
});

test("searches an unloaded page and restores the selected conversation", async ({
  page,
  servers: { origin, a },
}) => {
  const create = (title: string) =>
    a.thread.create({
      title,
      cwd: a.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
  const oldest = await create("Earlier checklist");
  for (let i = 0; i < 21; i++) await create("Recent item " + i);
  await page.goto(origin + "/w/default/threads");
  const rail = recentThreads(page);
  await expect(rail.getByRole("link")).toHaveCount(20);
  await expect(rail.getByText("Earlier checklist")).toHaveCount(0);
  await page.keyboard.press("Control+k");
  const query = page.getByRole("searchbox");
  await query.fill("Earlier checklist");
  await page.getByRole("button", { name: /Earlier checklist/ }).click();
  await expect(rail.getByRole("link")).toHaveCount(2);
  await expect(rail.locator('[aria-current="page"]')).toContainText(
    "Earlier checklist",
  );
  const path = page.url();
  expect(path.endsWith("/threads/" + oldest.id)).toBe(true);
  await page.getByRole("button", { name: "Newer" }).click();
  await expect(rail.getByRole("link")).toHaveCount(20);
  await expect(page).toHaveURL(path);
  await page.goto(origin + "/w/default/threads");
  await expect(page).toHaveURL(path);
  await expect(rail.locator('[aria-current="page"]')).toContainText(
    "Earlier checklist",
  );
});

for (const width of [1366, 320]) {
  test(
    "attachments on the selected server at " + width + "px",
    async ({ page, servers: { a, b, origin } }) => {
      await page.setViewportSize({ width, height: 800 });
      await page.goto(origin + "/w/default/threads");
      await connectB(page, b);
      const button = (name: string) =>
        page.getByRole("button", { name, exact: true });
      await button("Open directory").click();
      await button("Server: Studio A").click();
      await page.getByRole("option", { name: "Studio B" }).click();
      await page.getByLabel("Directory", { exact: true }).fill(b.cwd);
      await button("Use directory").click();
      await button("Permissions: Choose permissions").click();
      await page.getByRole("option", { name: "Default" }).click();

      writeFileSync(b.cwd + "/check-attachments", "");
      const log = {
        name: "browser.log",
        mimeType: "text/plain",
        buffer: Buffer.alloc(1048577, 120),
      };
      const screenshot = {
        name: "login.png",
        mimeType: "image/png",
        buffer: await page.screenshot({
          clip: { x: 0, y: 0, width: 240, height: 160 },
        }),
      };
      const input = page.getByRole("textbox", { name: "Message" });
      const picker = page.getByLabel("Choose files");
      const uploads: string[] = [];
      const sends: string[] = [];
      page.on("request", (req) => {
        if (req.method() !== "POST") return;
        if (req.url().endsWith("/thread-attachments")) uploads.push(req.url());
        if (
          req.url() === b.url + "/rpc" &&
          req.postDataJSON().method === "core.thread.send"
        )
          sends.push(req.postDataJSON().params.attachment_batch_id);
      });
      const files = [screenshot, log];
      const summary = files.map((f) =>
        createHash("sha256").update(f.buffer).digest("hex").slice(0, 12),
      );
      await picker.setInputFiles(files);
      await input.fill("Why does login fail on mobile?");
      await capture(page, "attachments");
      expect(uploads).toHaveLength(0);
      await input.press("Enter");
      await expect(
        page.getByText("Read " + summary.join(" "), { exact: true }),
      ).toBeVisible();
      await expect(page.locator(".activity")).toHaveText("ready");
      await page.reload();
      const conversation = page.getByRole("region", { name: "Conversation" });
      await conversation.getByText("login.png", { exact: true }).click();
      await expect(conversation.getByRole("code")).toContainText(
        b.base + "/attachments/" + sends[0] + "/01.png",
      );
      await capture(page, "attachment-path");
      await picker.setInputFiles(log);
      await input.press("Enter");
      await expect(
        page.getByText("Read " + summary[1], { exact: true }),
      ).toBeVisible();
      expect(uploads).toEqual([
        b.url + "/thread-attachments",
        b.url + "/thread-attachments",
      ]);
      expect(sends).toHaveLength(2);
      expect(new Set(sends).size).toBe(2);
      expect(globSync(a.base + "/attachments/*/*")).toEqual([]);
      expect((await b.thread.list({}))?.length).toBe(1);
    },
  );
}

test("keeps a 22 MiB upload across socket loss until explicit Send", async ({
  page,
  servers: { a, origin },
}) => {
  test.setTimeout(60_000);
  await a.thread.create({
    title: "Large upload",
    cwd: a.cwd,
    harness: "opencode",
    permission_mode: "default",
  });
  const bytes = Buffer.alloc(22 << 20, 120);
  writeFileSync(a.cwd + "/check-attachments", "");
  writeFileSync(a.cwd + "/large.log", bytes);
  let interrupted = false;
  let disconnect!: () => Promise<void>;
  await page.routeWebSocket(
    a.url.replace("http:", "ws:") + "/rpc",
    (socket) => {
      const upstream = socket.connectToServer();
      disconnect = async () => {
        await socket.close();
        await upstream.close();
      };
    },
  );
  const sends: string[] = [];
  await page.route(a.url + "/rpc", (route) => {
    const req = route.request();
    if (req.method() === "POST") {
      const { method, params } = req.postDataJSON();
      if (interrupted && method === "daemon.identity") return route.abort();
      if (method === "core.thread.send") sends.push(params.attachment_batch_id);
    }
    return route.continue();
  });
  const url = a.url + "/thread-attachments";
  let uploads = 0;
  page.on("request", (req) => {
    if (req.method() === "POST" && req.url() === url) uploads++;
  });
  await page.goto(origin + "/w/default/threads");
  await showSidebar(page);
  await recentThreads(page)
    .getByRole("link", { name: /Large upload/ })
    .press("Enter");
  const input = page.getByRole("textbox", { name: "Message" });
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const picker = page.getByLabel("Choose files");
  await picker.setInputFiles(a.cwd + "/large.log");
  await input.fill("Inspect the log");
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Network.enable");
  await cdp.send("Network.emulateNetworkConditions", {
    offline: false,
    latency: 0,
    downloadThroughput: -1,
    uploadThroughput: 4 << 20,
  });
  const done = page.waitForResponse(
    (r) => r.url() === url && r.request().method() === "POST",
  );
  await input.press("Enter");
  await expect
    .poll(() => globSync(a.base + "/attachments/.attachment_*/*").length)
    .toBe(1);
  interrupted = true;
  await disconnect();
  const retry = button("Retry now");
  await expect(retry).toBeVisible();
  await expect(input).toHaveValue("Inspect the log");
  await input.fill("Inspect only the first line");
  await capture(page, "upload-reconnecting");
  expect((await done).status()).toBe(200);
  await expect(
    page.getByText("Files uploaded. Review and send."),
  ).toBeVisible();
  await expect(button("Send")).toBeDisabled();
  interrupted = false;
  await retry.click();
  await expect(button("Send")).toBeEnabled();
  await expect(input).toHaveValue("Inspect only the first line");
  expect(sends).toHaveLength(0);
  await input.press("Enter");
  const hash = createHash("sha256").update(bytes).digest("hex").slice(0, 12);
  await expect(page.getByText("Read " + hash, { exact: true })).toBeVisible();
  expect(uploads).toBe(1);
  expect(sends).toHaveLength(1);
  await expect(page.locator(".activity")).toHaveText("ready");

  await page.route(url, (route) =>
    route.fulfill({
      status: 413,
      json: { code: "too_large" },
      headers: {
        "Access-Control-Allow-Origin": origin,
        "Access-Control-Allow-Credentials": "true",
      },
    }),
  );
  await picker.setInputFiles({
    name: "small.log",
    mimeType: "text/plain",
    buffer: Buffer.from("sample"),
  });
  await input.fill("Keep me");
  await input.press("Enter");
  await expect(
    page.getByText(/exceed the server’s upload limit/),
  ).toBeVisible();
  await page.route(url, (route) => route.abort("failed"));
  await button("Retry upload and send").click();
  await expect(page.getByText(/exceed the server’s upload limit/)).toBeHidden();
  await expect(button("Retry upload and send")).toBeEnabled();
  await expect(input).toHaveValue("Keep me");
  await expect(retry).toHaveCount(0);
  expect(sends).toHaveLength(1);
});

test("daemon settings save, reload, restart and read the selected log", async ({
  page,
  servers: { origin, a },
}) => {
  await page.goto(origin + "/w/default/threads");
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  await showSidebar(page);
  await page.getByRole("link", { name: "Settings", exact: true }).click();
  await page.keyboard.press("Control+k");
  const search = page.getByLabel("Search settings");
  await expect(search).toBeFocused();
  await search.fill("logging.level");
  await page.getByLabel("All settings").check();
  const level = page.getByLabel("Recording level", { exact: true });
  await level.selectOption("debug");
  await button("Show Recording level in Logging").click();
  await expect(level).toBeFocused();
  await button("Review changes").click();
  await button("Save changes").click();
  await expect(
    page.getByText("Reload to apply the recording level."),
  ).toBeVisible();
  await page.getByRole("link", { name: "Daemon", exact: true }).click();
  await button("Reload config").click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Reload config" })
    .click();
  await expect(page.getByText("Configuration reloaded.")).toBeVisible();
  const client = createConnection({ baseUrl: a.url, auth: anonymous() });
  try {
    const api = createCoreClient(client).daemon;
    const before = await api.settings({});
    expect(before.running?.["logging.level"]).toBe("debug");
    await button("Restart").click();
    await button("Restart daemon").click();
    await expect(page.getByText("Daemon restarted.")).toBeVisible({
      timeout: 20000,
    });
    expect((await api.status({})).instance).not.toBe(before.instance);
    await page.getByRole("link", { name: "Logs", exact: true }).click();
    await expect(page.getByLabel("Daemon log entries")).toBeVisible();
    await page.getByLabel("Search daemon logs").fill("no matching entry");
    await expect(page.getByText("No matching entries.")).toBeVisible();
  } finally {
    client.close();
  }
});

test("keeps the full thread title behind an ellipsis", async ({
  page,
  servers: { origin, a },
}) => {
  const title =
    "Открытие внешних ссылок веб-интерфейса в отдельной вкладке браузера";
  await a.thread.create({
    title,
    cwd: a.cwd,
    harness: "opencode",
    permission_mode: "default",
  });
  await page.goto(origin + "/w/default/threads");
  const label = recentThreads(page).getByText(title, { exact: true });
  const heading = page.locator(".messages h1");
  await expect(label).toHaveCSS("text-overflow", "ellipsis");
  await label.click();
  await page.setViewportSize({ width: 375, height: 800 });
  await expect(heading).toHaveText(title);
  await expect(heading).toHaveCSS("text-overflow", "ellipsis");
  expect(await heading.evaluate((el) => el.scrollWidth > el.clientWidth)).toBe(
    true,
  );
});
