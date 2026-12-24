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
      .locator("html, .canvas, .fields")
      .evaluateAll((nodes) =>
        nodes.every((node) => node.scrollWidth <= node.clientWidth),
      ),
  ).toBe(true);
  await page.screenshot({
    path: "ui/thread-screenshots/" + name + "-" + width + ".png",
    animations: "disabled",
  });
}

for (const width of [1366, 320]) {
  test("createsOnB at " + width + "px", async ({ page, servers }) => {
    const { a, b, origin } = servers;
    await page.setViewportSize({ width, height: 800 });
    await page.goto(origin + "/w/default/threads");
    await expect(
      page.getByRole("link", { name: "Create your first thread" }),
    ).toBeVisible();
    await capture(page, "empty");
    const button = (name: string) =>
      page.getByRole("button", { name, exact: true });
    const toggle = button("Toggle sidebar");
    if (width === 320) await toggle.press("Enter");
    await button("Workspace settings").press("Enter");
    await button("Add server").press("Enter");
    await page.getByLabel("Server name").fill("Studio B");
    await page.getByLabel("Server URL").fill(b.url);
    await button("Add server").press("Enter");
    await expect(page.getByText("Connected", { exact: true })).toHaveCount(2);
    await button("Close").press("Enter");
    if (
      width === 320 &&
      (await toggle.getAttribute("aria-expanded")) === "false"
    )
      await toggle.press("Enter");
    await page
      .getByRole("link", { name: "New thread", exact: true })
      .press("Enter");
    const server = page.getByRole("combobox", {
      name: "Server",
      exact: true,
    });
    await server.press("End");
    const selected = await server.inputValue();
    await expect(server.locator("option:checked")).toHaveText("Studio B");
    await server.press("Tab");
    const directory = page.getByLabel("Directory");
    await expect(directory).toBeFocused();
    await directory.fill("relative");
    await expect(page.locator("#directory-error")).toContainText("absolute");
    await expect(button("Create thread")).toBeDisabled();
    await directory.fill(b.cwd);
    const title = "Review release notes";
    await page.getByLabel("Title", { exact: true }).fill(title);
    await expect(page.getByLabel("Harness")).toHaveValue("opencode");
    const permissions = page.getByRole("combobox", {
      name: "Permissions",
      exact: true,
    });
    await expect(permissions).toBeEnabled();
    await expect(permissions).toHaveValue("");
    await expect(button("Create thread")).toBeDisabled();
    await permissions.press("End");
    await expect(permissions).toHaveValue("default");
    await permissions.press("Tab");
    await expect(button("Create thread")).toBeFocused();
    await capture(page, "create");
    await page.keyboard.press("Enter");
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
    const path = "/w/default/s/" + selected + "/threads/" + thread.id;
    await expect(page).toHaveURL(origin + path);
    await capture(page, "opened");
    if (width === 320) await toggle.press("Enter");
    await page
      .getByRole("link", { name: "Threads", exact: true })
      .press("Enter");
    const item = page
      .locator(".canvas")
      .getByRole("link", { name: /Review release notes/ });
    await expect(item).toHaveAttribute("href", path);
    await expect(item).toContainText("Studio B");
    await expect(item).toContainText(b.cwd);
    await capture(page, "list");
    await page
      .locator(".canvas")
      .getByRole("link", { name: "Create thread" })
      .press("Enter");
    await expect(server.locator("option:checked")).toHaveText("Studio A");
    const recent = page.locator("datalist option");
    await expect(recent).toHaveCount(0);
    await server.press("End");
    await expect(recent).toHaveAttribute("value", b.cwd);
    await page.goBack();
    await item.press("Enter");
    await expect(page).toHaveURL(origin + path);
    const input = page.getByRole("textbox", { name: "Message" });
    await input.fill("Only B");
    await a.thread.create({
      title: "Review on A",
      cwd: a.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await page.goBack();
    await page
      .locator(".canvas")
      .getByRole("link", { name: /Review on A/ })
      .press("Enter");
    await expect(input).toHaveValue("");
    await input.fill("Only A");
    await page.goBack();
    await item.press("Enter");
    await expect(input).toHaveValue("Only B");
    await page.reload();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    await expect(input).toHaveValue("Only B");
    async function action(name: string) {
      if (width === 320) await button("Toggle inspector").press("Enter");
      await page.getByRole("link", { name, exact: true }).press("Enter");
      await expect(page.locator(".canvas")).toHaveJSProperty("inert", false);
    }
    await action("Rename thread");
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
    await action("Thread settings");
    await expect(button("Save settings")).toBeEnabled();
    await capture(page, "settings");
    await expect(permissions).toHaveValue("default");
    const cwd = b.cwd + "/.";
    await page.getByLabel("Directory").fill(cwd);
    await expect(button("Save settings")).toBeEnabled();
    const update = page.waitForRequest(
      (request) =>
        request.url() === b.url + "/rpc" &&
        request.method() === "POST" &&
        request.postDataJSON().method === "core.thread.update",
    );
    await button("Save settings").press("Enter");
    expect((await update).postDataJSON().params).toEqual({
      id: thread.id,
      cwd,
    });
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
      // Force the list watch to remove the form before delivering the HTTP receipt.
      await expect(page.locator(".canvas").getByRole("status")).toHaveText(
        "Working…",
      );
      await route.fulfill({ response });
    });
    await button("Confirm deletion").press("Enter");
    await expect(page.getByLabel("Filter threads")).toBeVisible();
    expect((await b.thread.list({}))?.map((row) => row.id)).toEqual([kept.id]);
    const savedDrafts = () =>
      page.evaluate(async () => {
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
    await expect.poll(savedDrafts).toEqual(["Only A"]);
    await page
      .locator(".canvas")
      .getByRole("link", { name: /Another B/ })
      .press("Enter");
    await input.fill("Temporary B");
    await expect
      .poll(async () => (await savedDrafts()).sort())
      .toEqual(["Only A", "Temporary B"]);
    if (width === 320) await toggle.press("Enter");
    await button("Workspace settings").press("Enter");
    await button("Forget Studio B").press("Enter");
    await button("Confirm deletion").press("Enter");
    await expect.poll(savedDrafts).toEqual(["Only A"]);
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
    const open = canvas.getByRole("link", {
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
    if (width === 320)
      await page.getByRole("button", { name: "Toggle sidebar" }).press("Enter");
    await page
      .getByRole("link", { name: "Threads", exact: true })
      .press("Enter");
    await expect(open).toContainText("permission");
    await open.press("Enter");
    await expect(waiting).toBeVisible();
    await expect(canvas.getByText("begin", { exact: true })).toBeVisible();
    await cancel.press("Enter");
    await expect(status).toHaveText("ready");
    expect(requests).toHaveLength(1);
    await expect(input).toBeFocused();
    await input.fill("Review the new thread composer");
    await expect(send).toBeEnabled();
    await send.press("Enter");
    await expect(waiting).toBeVisible();
    await input.fill("Try a follow-up");
    await expect(send).toBeEnabled();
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
  const open = canvas.getByRole("link", { name: /Test session recovery/ });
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
  await page.goBack();
  await open.press("Enter");
  // Native history can insert a row above the previously visible prompt.
  await expect(feed.getByText("history", { exact: true })).toBeVisible();
  await expect(step).toHaveJSProperty("open", true);
  await expect(prompt).toBeInViewport();
  await expect
    .poll(async () => Math.abs((await offset()) - reading))
    .toBeLessThanOrEqual(1);
  const old = await a.thread.get({ id });
  await page.goBack();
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
  await expect(canvas.locator(".activity")).toHaveText("ready");
});
