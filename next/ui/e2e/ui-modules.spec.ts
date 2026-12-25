import { resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { daemon, freeAddress } from "./daemons";

test("one UI Host supplies independent modules across workspaces", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const hostA = new URL("http://" + (await freeAddress()));
  const bin = process.env.TARIBOY_BROWSER_BIN ?? resolve("bin");
  const targets: Awaited<ReturnType<typeof daemon>>[] = [];
  try {
    for (let i = 0; i < 3; i++) {
      const target = await daemon(hostA.origin);
      targets.push(target);
      target.module(
        "install",
        resolve(bin, "modules/echo"),
        "--approved",
        '{"methods":["core.mail.send"],"subscriptions":["core.agent.created"]}',
      );
      target.module("enable", "echo");
    }
    const [a, b, c] = targets;
    a.module(
      "install",
      resolve(bin, "modules/ui"),
      "--approved",
      '{"methods":["core.module.assets"]}',
    );
    a.module("config", "set", "ui", "listen", hostA.host);
    a.module("enable", "ui");
    await page.addInitScript(
      ([b, c]) => {
        localStorage.setItem(
          "tariboy.workspaces",
          JSON.stringify({
            servers: [
              { id: "b", name: "B", mode: "local", url: b },
              { id: "c", name: "C", mode: "local", url: c },
            ],
            groups: [
              { id: "default", name: "Default", serverIds: ["b", "c"] },
              { id: "second", name: "Second", serverIds: ["c"] },
            ],
          }),
        );
      },
      [b.url, c.url],
    );
    const scripts: string[] = [];
    const pings: string[] = [];
    page.on("request", (request) => {
      if (request.resourceType() === "script") scripts.push(request.url());
      if (
        request.method() === "POST" &&
        request.url().endsWith("/rpc") &&
        request.postDataJSON().method === "echo.messages.ping"
      )
        pings.push(new URL(request.url()).origin);
    });
    const catalog = hostA.origin + "/ui/modules";
    const refresh = async () => {
      const response = page.waitForResponse(catalog);
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await response;
    };
    await page.goto(hostA.origin);
    const workspace = async (name: string) => {
      await page.getByRole("button", { name: /^Workspace:/ }).click();
      await page.getByRole("option", { name, exact: true }).click();
    };
    const echo = page.getByRole("link", { name: "Echo", exact: true });
    const css = page.locator(
      'link[rel="stylesheet"][href*="/ui/modules/echo/"]',
    );
    await echo.press("Enter");
    await expect(
      page.getByRole("heading", { name: "Echo", exact: true }),
    ).toBeVisible();
    await expect(css).toHaveCount(1);
    const ping = (name: string) =>
      page.getByRole("button", { name: "Ping " + name });
    for (const name of ["B", "C"]) {
      await ping(name).press("Enter");
      await expect(page.getByText(name + " replied pong")).toBeVisible();
    }
    expect(pings).toEqual([b.url, c.url]);
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({
      path: "ui/thread-screenshots/echo-1280.png",
      animations: "disabled",
    });
    await page.setViewportSize({ width: 320, height: 800 });
    await expect(ping("B")).toBeVisible();
    expect(
      await page
        .locator(".canvas")
        .evaluate((node) => node.scrollWidth <= node.clientWidth),
    ).toBe(true);
    await page.screenshot({
      path: "ui/thread-screenshots/echo-320.png",
      animations: "disabled",
    });
    await page.setViewportSize({ width: 1366, height: 800 });
    c.module("disable", "echo");
    await expect(page.getByText("Echo unavailable on C")).toBeVisible();
    await expect(ping("B")).toBeEnabled();
    await expect(ping("C")).toHaveCount(0);
    c.module("enable", "echo");
    await expect(ping("C")).toBeEnabled();

    await workspace("Second");
    await echo.click();
    await expect(ping("C")).toBeEnabled();
    await expect(ping("B")).toHaveCount(0);
    await expect(css).toHaveCount(1);
    expect(
      scripts.filter((url) => url.includes("/ui/modules/echo/")),
    ).toHaveLength(1);
    await page.route(catalog, (route) => route.fulfill({ status: 503 }), {
      times: 1,
    });
    await refresh();
    await expect(page.getByText("Could not refresh UI modules.")).toBeVisible();
    await expect(ping("C")).toBeEnabled();
    a.module("disable", "echo");
    await refresh();
    await expect(echo).toHaveCount(0);
    await expect(css).toHaveCount(0);
    await expect(
      page.getByRole("heading", { name: "Module unavailable" }),
    ).toBeVisible();
    a.module("enable", "echo");
    await refresh();
    await expect(ping("C")).toBeEnabled();
    await expect(css).toHaveCount(1);

    // Keep serving the real Echo entry alongside malformed and delayed extensions.
    const digest = "a".repeat(64);
    function fixture(id: string) {
      return {
        id,
        digest,
        version: "1",
        sdk: "0.1.0",
        apis: { required: {}, optional: {} },
        entry: "/ui/modules/" + id + "/" + digest + "/index.js",
      };
    }
    const slow = fixture("slow");
    const broken = fixture("broken");
    let include = true;
    const release = Promise.withResolvers<void>();
    await page.route(catalog, async (route) => {
      const response = await route.fetch();
      const entries = await response.json();
      await route.fulfill({
        json: [
          ...entries,
          broken,
          {
            ...fixture("newer"),
            apis: { required: { core: "99.0.0" }, optional: {} },
          },
          { ...fixture("foreign"), entry: b.url + slow.entry },
          { ...fixture("outside"), styles: [c.url + "/theme.css"] },
          include ? slow : { ...fixture("future"), sdk: "9.0.0" },
        ],
      });
    });
    await page.route(hostA.origin + broken.entry, (route) =>
      route.fulfill({
        contentType: "text/javascript",
        body: `export function create() {return {id:"broken",activate(ctx){
        ctx.slots.register("sidebar.sections",{id:"bad",component(){throw Error("broken")}});
      }}}`,
      }),
    );
    await page.route(hostA.origin + slow.entry, async (route) => {
      await release.promise;
      await route.fulfill({
        contentType: "text/javascript",
        body: `
        export function create(){document.body.dataset.stale="yes";return {id:"slow",activate(){}}}
        document.body.dataset.loaded="yes";`,
      });
    });
    const requested = page.waitForRequest(hostA.origin + slow.entry);
    await refresh();
    await requested;
    await expect(
      page.getByText("This component is unavailable."),
    ).toBeVisible();
    await expect(
      page.getByText("newer requires compatible APIs on C."),
    ).toBeVisible();
    await workspace("Default");
    await page.getByRole("link", { name: "New thread", exact: true }).click();
    await expect(
      page.getByRole("heading", { name: "What are we working on?" }),
    ).toBeVisible();
    include = false;
    await refresh();
    await expect(
      page.getByText("Incompatible UI SDK for future."),
    ).toBeVisible();
    release.resolve();
    await expect(page.locator("body")).toHaveAttribute("data-loaded", "yes");
    await page.evaluate(
      () => new Promise<void>((done) => requestAnimationFrame(() => done())),
    );
    expect(await page.locator("body").getAttribute("data-stale")).toBeNull();
    expect(
      scripts.filter((url) => /\/(future|outside|foreign|newer)\//.test(url)),
    ).toEqual([]);
    const scriptOrigins = [
      ...new Set(scripts.map((url) => new URL(url).origin)),
    ];
    expect(scriptOrigins).toEqual([hostA.origin]);
  } finally {
    await Promise.allSettled(targets.map((target) => target.stop())).then(
      (results) => {
        for (const result of results)
          if (result.status === "rejected") throw result.reason;
      },
    );
  }
});
