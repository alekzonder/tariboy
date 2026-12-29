import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { daemon, freeAddress } from "./daemons";

for (const width of [320, 1366]) {
  test("isolatesHostsAndRecovers at " + width + "px", async ({ page }) => {
    test.setTimeout(90_000);
    const host = new URL("http://" + (await freeAddress()));
    const bin = process.env.TARIBOY_BROWSER_BIN ?? resolve("bin");
    const a = await daemon(host.origin);
    const cleanup = [a];
    try {
      a.module(
        "install",
        resolve(bin, "modules/ui"),
        "--approved",
        '{"methods":["core.module.assets"]}',
      );
      a.module("config", "set", "ui", "listen", host.host);
      a.module("enable", "ui");

      const b = await daemon(host.origin);
      cleanup.push(b);
      const { id } = await b.thread.create({
        title: "Composer review",
        cwd: b.cwd,
        harness: "opencode",
        permission_mode: "default",
      });
      const c = await daemon(host.origin, b.base);
      cleanup.push(c);
      expect((await c.identity({})).installation_id).not.toBe(
        (await b.identity({})).installation_id,
      );
      await c.thread.update({ id, cwd: c.cwd, title: "Release checklist" });
      await page.setViewportSize({ width, height: 800 });
      await page.addInitScript(
        ([b, c]) => {
          localStorage.setItem(
            "tariboy.workspaces",
            JSON.stringify({
              servers: [
                { id: "b", name: "Studio", mode: "local", url: b },
                { id: "c", name: "Studio", mode: "local", url: c },
              ],
              groups: [
                { id: "default", name: "Default", serverIds: ["b", "c"] },
                { id: "release", name: "Release", serverIds: ["c"] },
              ],
            }),
          );
        },
        [b.url, c.url],
      );
      let sendsB = 0,
        sendsC = 0;
      const prompt = "Review the new thread composer";
      // Withhold B's stream before the write so a live user event cannot
      // settle delivery. Disconnect after observing the lost HTTP receipt.
      let interrupt = false;
      let disconnect!: () => Promise<void>;
      await page.routeWebSocket(
        b.url.replace("http:", "ws:") + "/rpc",
        (socket) => {
          const upstream = socket.connectToServer();
          upstream.onMessage((frame) => {
            if (!interrupt) socket.send(frame);
          });
          disconnect = async () => {
            await socket.close();
            await upstream.close();
          };
        },
      );
      await page.route("**/rpc", async (route) => {
        const request = route.request();
        if (
          interrupt &&
          request.url() === b.url + "/rpc" &&
          request.method() === "POST" &&
          request.postDataJSON().method === "daemon.identity"
        )
          return route.abort();
        if (
          request.method() !== "POST" ||
          request.postDataJSON().method !== "core.thread.send"
        )
          return route.continue();
        if (request.url() === c.url + "/rpc") sendsC++;
        if (request.url() !== b.url + "/rpc" || ++sendsB !== 1)
          return route.abort();
        const response = await route.fetch({ maxRetries: 0, maxRedirects: 0 });
        const { client_request_id } = request.postDataJSON().params;
        expect(client_request_id).toBeTruthy();
        expect((await response.json()).result).toEqual({ client_request_id });
        await route.abort("failed");
      });
      const canvas = page.locator(".canvas");
      const feed = canvas.getByRole("region", { name: "Conversation" });
      const input = canvas.getByRole("textbox", { name: "Message" });
      const button = (name: string) =>
        page.getByRole("button", { name, exact: true });
      const deny = button("Deny once");
      async function changeWorkspace(key: "Home" | "End") {
        if (width === 320) await button("Toggle sidebar").press("Enter");
        await page.getByRole("button", { name: /^Workspace:/ }).press("Enter");
        await page.keyboard.press(key);
        await page.keyboard.press("Enter");
        await expect(page).toHaveURL(
          key === "Home"
            ? host.origin + "/w/default/s/b/threads/" + id
            : host.origin + "/w/release/threads",
        );
        await expect(canvas).toHaveJSProperty("inert", false);
      }
      async function capture(stage: string) {
        await page.evaluate(() => document.fonts.ready);
        expect(
          await page
            .locator("html,.canvas,.messages")
            .evaluateAll((nodes) =>
              nodes.every((node) => node.scrollWidth <= node.clientWidth),
            ),
        ).toBe(true);
        await page.screenshot({
          path:
            "ui/thread-screenshots/workspace-" + stage + "-" + width + ".png",
          animations: "disabled",
        });
      }
      await page.goto(host.origin + "/w/default/threads");
      const rail = page.getByRole("navigation", { name: "Recent threads" });
      if (width === 320) await button("Toggle sidebar").press("Enter");
      const openC = rail.getByRole("link", { name: /Release checklist/ });
      await expect(openC).toHaveAttribute(
        "href",
        "/w/default/s/c/threads/" + id,
      );
      await rail.getByRole("link", { name: /Composer review/ }).press("Enter");
      await expect(page).toHaveURL(
        host.origin + "/w/default/s/b/threads/" + id,
      );
      await input.fill(prompt);
      await expect(button("Send")).toBeEnabled();
      const dropped = page.waitForEvent("requestfailed", {
        predicate: (request) =>
          request.url() === b.url + "/rpc" &&
          request.method() === "POST" &&
          request.postDataJSON().method === "core.thread.send",
      });
      interrupt = true;
      await input.press("Enter");
      await dropped;
      const warning = canvas.getByText(/Delivery status unknown/);
      await expect(warning).toBeVisible();
      // Delivery is unresolved. Keep one local bubble until replay confirms it.
      await expect(
        feed.locator(".bubble").filter({ hasText: prompt }),
      ).toHaveCount(1);
      await expect(canvas.getByText(prompt, { exact: true })).toHaveCount(1);
      await expect(button("Retry")).toHaveCount(0);
      await capture("unknown");
      await expect(button("Edit")).toBeInViewport();
      await expect(button("Dismiss")).toBeInViewport();
      const body = (await canvas
        .getByText(prompt, { exact: true })
        .boundingBox())!;
      const message = (await warning.boundingBox())!;
      const details = (await canvas
        .getByText("Error details", { exact: true })
        .boundingBox())!;
      const edit = (await button("Edit").boundingBox())!;
      const dismiss = (await button("Dismiss").boundingBox())!;
      expect(message.y - (body.y + body.height)).toBeGreaterThanOrEqual(6);
      expect(edit.y - (details.y + details.height)).toBeGreaterThanOrEqual(6);
      expect(dismiss.y).toBeCloseTo(edit.y, 0);
      expect(dismiss.x - (edit.x + edit.width)).toBeGreaterThanOrEqual(6);
      await input.fill("Draft for the composer");
      await disconnect();
      const offline = canvas.getByRole("button", { name: "Retry now" });
      await expect(input).toHaveValue("Draft for the composer");
      await expect(warning).toBeVisible();
      await expect(offline).toBeVisible();
      await changeWorkspace("End");
      if (width === 320) await button("Toggle sidebar").press("Enter");
      await openC.press("Enter");
      await expect(page).toHaveURL(
        host.origin + "/w/release/s/c/threads/" + id,
      );
      await expect(feed.getByRole("heading")).toHaveText("Release checklist");
      await expect(input).toHaveValue("");
      await input.fill("Draft for the release");
      await expect
        .poll(async () => (await b.thread.get({ id })).permissions?.length)
        .toBe(2);
      const [first, second] = (await b.thread.get({ id })).permissions!;
      await b.thread.respond({
        id,
        permission: first.PermissionID,
        choice: first.Options![0].id,
      });
      await expect(feed.getByText(prompt)).toHaveCount(0);
      await expect(deny).toHaveCount(0);
      await expect(button("Attention center (0)")).toBeVisible();
      await capture("release");
      await changeWorkspace("Home");
      await expect(offline).toBeVisible();
      if (width === 320) await button("Toggle sidebar").press("Enter");
      await button("Workspace settings").press("Enter");
      await page
        .locator(".canvas")
        .getByRole("link", { name: "Studio " + b.url })
        .click();
      const server = page.getByRole("region", {
        name: "Studio " + b.url,
        exact: true,
      });
      await expect(server.getByRole("status")).toHaveText("Offline");
      interrupt = false;
      await server
        .getByRole("button", { name: "Reconnect Studio" })
        .press("Enter");
      await expect(server.getByRole("status")).toHaveText("Connected");
      await button("Back to threads").press("Enter");
      await expect(button("Back to threads")).toBeHidden();
      if (width === 320) await page.keyboard.press("Escape");
      await expect(canvas).toHaveJSProperty("inert", false);
      await expect(input).toHaveValue("Draft for the composer");
      await expect(deny).toHaveCount(1);
      await expect(button("Attention center (1)")).toBeVisible();
      await expect(feed.getByText("begin", { exact: true })).toBeVisible();
      await expect(feed.getByText(prompt)).toHaveCount(1);
      await expect(canvas.getByText(/Delivery status unknown/)).toHaveCount(0);
      expect((await b.thread.get({ id })).permissions).toEqual([second]);
      await deny.press("Enter");
      await expect(input).toBeFocused();
      await expect(canvas.locator(".activity")).toHaveText("ready");
      await expect(feed.locator("pre code")).toHaveText(/const ready = true;/);
      await expect(feed.getByText(prompt)).toHaveCount(1);
      await expect(
        canvas.getByText(/Some live output may be missing/),
      ).toHaveCount(0);
      await capture("recovered");
      expect([sendsB, sendsC]).toEqual([1, 0]);
      expect((await c.thread.get({ id })).run_id).toBeFalsy();

      // Disconnect the replacement socket. C must still deliver fresh results.
      await disconnect();
      await expect(offline).toBeVisible();
      if (width === 320) await button("Toggle sidebar").press("Enter");
      await page
        .getByRole("link", { name: "New thread", exact: true })
        .press("Enter");
      await expect(canvas).toHaveJSProperty("inert", false);
      if (width === 320) await button("Toggle sidebar").press("Enter");
      await expect(openC).toBeVisible();
      await capture("partial");
      await openC.press("Enter");
      await expect(input).toHaveValue("Draft for the release");
      await c.thread.update({ id, title: "Release checklist complete" });
      await expect(feed.getByRole("heading")).toHaveText(
        "Release checklist complete",
      );
      await expect(feed.getByText(prompt)).toHaveCount(0);
      expect([sendsB, sendsC]).toEqual([1, 0]);
    } finally {
      const results = await Promise.allSettled(cleanup.map((d) => d.stop()));
      for (const result of results)
        expect.soft(result).toMatchObject({ status: "fulfilled" });
    }
  });
}

test("links a web send to the daemon, core and shim without saving the prompt", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const host = new URL("http://" + (await freeAddress()));
  const bin = process.env.TARIBOY_BROWSER_BIN ?? resolve("bin");
  const server = await daemon(host.origin, undefined, "opencode", true);
  try {
    server.module(
      "install",
      resolve(bin, "modules/ui"),
      "--approved",
      '{"methods":["core.module.assets"]}',
    );
    server.module("config", "set", "ui", "listen", host.host);
    server.module("enable", "ui");
    const { id } = await server.thread.create({
      title: "Trace test",
      cwd: server.cwd,
      harness: "opencode",
      permission_mode: "default",
    });
    await page.addInitScript((url) => {
      localStorage.setItem(
        "tariboy.workspaces",
        JSON.stringify({
          servers: [{ id: "b", name: "Studio", mode: "local", url }],
          groups: [{ id: "default", name: "Default", serverIds: ["b"] }],
        }),
      );
    }, server.url);
    const prompt = "private diagnostic marker";
    const rows = (file: string) =>
      readFileSync(
        resolve(server.base, "logs/telemetry", file + ".jsonl"),
        "utf8",
      )
        .split("\n")
        .slice(0, -1)
        .map((s) => JSON.parse(s) as Record<string, string>);
    await page.goto(host.origin + "/w/default/threads");
    const link = page.getByRole("link", { name: /Trace test/ });
    await expect(link).toBeVisible();
    await link.click();
    const input = page
      .locator(".canvas")
      .getByRole("textbox", { name: "Message" });
    await input.fill(prompt);
    await expect
      .poll(() => rows("spans").some((s) => s.service === "operator.web"), {
        timeout: 10000,
      })
      .toBe(true);
    await input.press("Enter");
    await expect
      .poll(
        () => {
          const spans = rows("spans");
          const web = spans.find((s) => s.name === "web.thread.send");
          if (!web) return [];
          return spans
            .filter((s) => s.trace_id === web.trace_id)
            .map((s) => s.name);
        },
        { timeout: 15000 },
      )
      .toEqual(
        expect.arrayContaining([
          "web.rpc.call",
          "rpc.core.thread.send",
          "core.thread.send",
          "shim.session.send",
          "shim.harness.send",
        ]),
      );
    const spans = rows("spans");
    const core = spans.find((s) => s.name === "core.thread.send");
    expect(core?.thread_id).toBe(id);
    const logs = rows("logs");
    expect(
      logs.some(
        (l) => l.trace_id === core?.trace_id && l.service === "operator.web",
      ),
    ).toBe(true);
    expect(JSON.stringify([...logs, ...spans])).not.toContain(prompt);
    await page.getByRole("link", { name: "Settings", exact: true }).click();
    await page.getByLabel("Search settings").fill("tracing.enabled");
    await page.getByLabel("All settings").check();
    await expect(
      page.getByLabel("Enable tracing", { exact: true }),
    ).toBeChecked();
  } finally {
    await server.stop();
  }
});
