import { expect, test } from "@playwright/test";

test("resetWithoutNetwork", async ({ page, baseURL }) => {
  const rpcRequests: string[] = [];
  await page.route(
    (url) =>
      url.origin !== baseURL ||
      /\/(rpc|ws-ticket|openrpc\.json|ui\/config)$/.test(url.pathname),
    (route) => {
      rpcRequests.push(route.request().url());
      return route.abort();
    },
  );
  await page.routeWebSocket(
    (url) =>
      url.origin !== baseURL!.replace("http:", "ws:") || url.pathname !== "/",
    (socket) => {
      rpcRequests.push(socket.url());
      return socket.close();
    },
  );
  await page.goto("/playground?scenario=multiple-servers");
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const rows = page
    .locator(".canvas")
    .getByRole("link", { name: /Review release notes/ });
  await expect(rows).toHaveCount(2);
  await button("Disconnect B").press("Enter");
  await expect(rows).toHaveCount(2);
  await expect(rows).toContainText(["Studio A", "Studio B"]);
  await button("Reset").press("Enter");
  await expect(rows).toHaveCount(2);
  await expect(button("Disconnect B")).toBeVisible();
  await button("Workspace settings").click();
  await button("Add server").click();
  await page.getByLabel("Server name").fill("Studio C");
  await page.getByLabel("Server URL").fill("http://127.0.0.1:33003");
  await button("Add server").click();
  await button("Edit Studio C").click();
  await page.getByLabel("Server URL").fill("http://127.0.0.1:33004");
  await button("Save server").click();
  await expect(
    page.getByText("http://127.0.0.1:33004", { exact: true }),
  ).toBeVisible();
  await button("Close").click();
  await expect(rows).toHaveCount(3);
  expect(rpcRequests).toEqual([]);
});

test("filter 100 threads at 320px", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto("/playground?scenario=hundred-threads");
  const rows = page.locator('.canvas a[href*="/s/"]');
  await expect(rows).toHaveCount(100);
  await page.getByLabel("Filter threads").fill("Checklist 50");
  await expect(rows).toHaveCount(2);
  await page.getByRole("button", { name: "Hide controls" }).press("Enter");
  await expect(page.getByLabel("Scenario")).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(
    320,
  );
  await page.screenshot({ path: "ui/thread-screenshots/playground-320.png" });
});

test("create and stream on B", async ({ page }) => {
  await page.goto("/playground?scenario=empty-list");
  await page.getByRole("link", { name: "Create your first thread" }).click();
  await page
    .getByRole("combobox", { name: "Server", exact: true })
    .selectOption("B");
  await page.getByLabel("Directory").fill("/work");
  await page.getByLabel("Title", { exact: true }).fill("Check release");
  await page.getByRole("button", { name: "Create thread" }).click();
  await expect(
    page.getByRole("heading", { name: "Check release" }),
  ).toBeVisible();
  await expect(page).toHaveURL(/\/s\/B\/threads\/1\?scenario=empty-list$/);
  const input = page.getByLabel("Message", { exact: true });
  await input.fill("Check it");
  await expect(
    page.getByRole("button", { name: "Send", exact: true }),
  ).toBeEnabled();
  await input.press("Enter");
  await expect(page.locator("pre code")).toContainText("const ready = true;");
  await page.getByRole("button", { name: "Reset" }).click();
  await expect(
    page.getByRole("heading", { name: "No threads yet" }),
  ).toBeVisible();
});

test("Back, Forward and reload use the scenario in the thread address", async ({
  page,
}) => {
  await page.goto("/playground?scenario=permission-request");
  const thread = page
    .locator(".canvas")
    .getByRole("link", { name: /Studio B/ });
  const scenario = page.getByLabel("Scenario");
  await thread.click();
  await expect(page).toHaveURL(/\/threads\/1\?scenario=permission-request$/);
  await scenario.selectOption("send-error");
  await page.goBack();
  await expect(scenario).toHaveValue("permission-request");
  await page.reload();
  const input = page.getByLabel("Message", { exact: true });
  await input.fill("Confirm first");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await expect(page.getByText("Waiting for permission")).toBeVisible();
  await page.goForward();
  await expect(scenario).toHaveValue("send-error");
  await thread.click();
  await input.fill("Test rejection");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await expect(page.getByText(/Failed to send/)).toBeVisible();
});

for (const width of [320, 1366]) {
  test(
    "readingPosition restores history, expanded tools and new activity at " +
      width,
    async ({ page }) => {
      await page.setViewportSize({ width, height: 768 });
      await page.goto("/playground?scenario=reading-position");
      await page.getByRole("button", { name: "Hide controls" }).click();
      await page
        .locator(".canvas")
        .getByRole("link", { name: /Studio B/ })
        .click();
      const feed = page.getByRole("region", { name: "Conversation" });
      const step = feed
        .locator("details")
        .filter({ hasText: "Review history" });
      const jump = page.getByRole("button", { name: "New activity" });
      const top = () => feed.evaluate((el) => el.scrollTop);
      const remaining = () =>
        feed.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
      await expect(feed.getByText("Review section 32.")).toBeInViewport();
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      await step.evaluate((el) => el.scrollIntoView({ block: "center" }));
      await step.locator("summary").press("Enter");
      await expect(step.getByText("git status")).toBeVisible();
      const reading = await top();
      expect(reading).toBeGreaterThan(0);
      expect(await remaining()).toBeGreaterThan(100);
      await page.goBack();
      await expect(page.getByLabel("Filter threads")).toBeVisible();
      await page.goForward();
      await expect(step).toHaveJSProperty("open", true);
      await expect(step.getByText("git status")).toBeInViewport();
      await expect.poll(top).toBeCloseTo(reading, 0);
      await expect(jump).toHaveCount(0);
      const input = page.getByLabel("Message", { exact: true });
      await input.fill("Check again");
      await input.press("Enter");
      await expect(
        feed.getByText("Recovered from native history."),
      ).toHaveCount(1);
      await expect(feed).toContainText(
        /Check again[\s\S]*Recovered from native history\./,
      );
      await expect(
        page.getByText(/Some live output may be missing/),
      ).toBeVisible();
      await expect(feed.locator("pre code")).toContainText(
        "const ready = true;",
      );
      await expect(jump).toBeVisible();
      await expect.poll(top).toBeCloseTo(reading, 0);
      expect(await feed.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(
        0,
      );
      await page.screenshot({
        path: "ui/thread-screenshots/history-" + width + ".png",
      });
      await page.goBack();
      await expect(page.getByLabel("Filter threads")).toBeVisible();
      await page.goForward();
      await expect(step).toHaveJSProperty("open", true);
      await expect(step.getByText("git status")).toBeInViewport();
      await jump.press("Enter");
      await expect.poll(remaining).toBeLessThanOrEqual(2);
      await input.fill("Follow new output");
      await input.press("Enter");
      await expect(feed.locator("pre code")).toHaveCount(2);
      await expect.poll(remaining).toBeLessThanOrEqual(2);
      await expect(jump).toHaveCount(0);
    },
  );
}

for (const width of [320, 1366]) {
  test(
    "separate pending decisions and operation IDs at " + width + "px",
    async ({ page }) => {
      await page.setViewportSize({ width, height: width === 320 ? 568 : 768 });
      await page.goto("/playground?scenario=multiple-permissions");
      const button = (name: string) =>
        page.getByRole("button", { name, exact: true });
      const capture = async (name: string) => {
        await page.evaluate(() => document.fonts.ready);
        expect(
          await page
            .locator("html,.canvas,.messages,.permission")
            .evaluateAll((nodes) =>
              nodes.every((el) => el.scrollWidth <= el.clientWidth),
            ),
        ).toBe(true);
        await page.screenshot({
          path:
            "ui/thread-screenshots/playground-" + name + "-" + width + ".png",
          animations: "disabled",
        });
      };
      await button("Hide controls").press("Enter");
      await button("Attention center (4)").press("Enter");
      await button("Review release notes · read · Studio B").press("Enter");
      await expect(page).toHaveURL(/\/s\/B\/threads\/1\?/);
      await expect(
        page.locator(".permission").getByText("CHANGELOG.md", { exact: true }),
      ).toBeVisible();
      await expect(button("Deny once")).toBeEnabled();
      const feed = page.getByRole("region", { name: "Conversation" });
      await expect(feed.getByText("Review section 32.")).toHaveCount(1);
      await page.evaluate(() => document.fonts.ready);
      if (width === 320) {
        // Show the permission notice between Home and the first scroll event.
        await feed.evaluate((node) => {
          const style = document.createElement("style");
          style.textContent = ".review-request { display: none !important }";
          document.head.append(style);
          node.addEventListener(
            "keydown",
            () => requestAnimationFrame(() => style.remove()),
            { once: true },
          );
        });
      }
      await feed.press("Home");
      const first = page.getByRole("region", { name: /Permission 1/ });
      await expect.poll(() => feed.evaluate((node) => node.scrollTop)).toBe(0);
      await expect(
        feed.getByText("Review section 1.", { exact: true }),
      ).toBeInViewport();
      await expect(first).not.toBeInViewport();
      const notice = page.getByRole("button", {
        name: /Review read.*1 of 2.*CHANGELOG.md/,
      });
      await expect(notice).toBeInViewport();
      // Reversing direction must not leave a native End animation in flight.
      await feed.press("End");
      expect(
        await feed.evaluate(
          (el) => el.scrollHeight - el.scrollTop - el.clientHeight,
        ),
      ).toBeLessThanOrEqual(2);
      await feed.press("Home");
      expect(await feed.evaluate((el) => el.scrollTop)).toBe(0);
      await expect(notice).toBeInViewport();
      await capture("compact");
      await notice.press("Enter");
      await expect(first).toBeFocused();
      await expect(first).toBeInViewport();
      await expect(first.getByText("CHANGELOG.md")).toBeInViewport();
      await expect(notice).toHaveCount(0);
      await capture("permissions");
      await button("Deny once").press("Enter");
      await expect(button("Attention center (3)")).toBeVisible();
      await expect(page.getByLabel("Message", { exact: true })).toBeFocused();
      await button("Show controls").press("Enter");
      await button("Disconnect B").press("Enter");
      await expect(button("Retry now")).toBeVisible();
      await expect(button("Allow for this session")).toBeDisabled();
      await expect(button("Attention center (2)")).toBeVisible();
      await capture("offline");
      await button("Reconnect B").press("Enter");
      await button("Hide controls").press("Enter");
      await expect(button("Allow for this session")).toBeEnabled();
      await button("Allow for this session").press("Enter");
      await expect(button("Attention center (2)")).toBeVisible();
      await button("Attention center (2)").press("Enter");
      await button("Review release notes · read · Studio A").press("Enter");
      await expect(button("Deny once")).toBeEnabled();
      await expect(button("Allow for this session")).toBeEnabled();
      if (width === 320) await button("Toggle sidebar").press("Enter");
      await page.getByRole("link", { name: "Operations" }).press("Enter");
      await page
        .getByRole("button", { name: /Build release.*9007199254740993/ })
        .press("Enter");
      await expect(page.getByText("operation.failed")).toBeVisible();
      await expect(
        page.getByText(/9007199254740993 \/ 9007199254740995/),
      ).toBeVisible();
      await capture("operations");
    },
  );
}

test("lost reply reconciles after reconnect without losing the next draft", async ({
  page,
}) => {
  await page.goto("/playground?scenario=lost-reply");
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const canvas = page.locator(".canvas");
  await canvas.getByRole("link", { name: /Studio B/ }).press("Enter");
  const input = page.getByLabel("Message", { exact: true });
  await input.fill("Accepted on B");
  await expect(button("Send")).toBeEnabled();
  await input.press("Enter");
  await expect(canvas.getByText(/Delivery status unknown/)).toBeVisible();
  await input.fill("Next draft");
  await button("Disconnect B").press("Enter");
  await expect(button("Retry now")).toBeVisible();
  await expect(input).toHaveValue("Next draft");
  await button("Reconnect B").press("Enter");
  await expect(input).toHaveValue("Next draft");
  await expect(canvas.getByText(/Delivery status unknown/)).toHaveCount(0);
  await expect(canvas.getByText("Accepted on B")).toHaveCount(1);
});

test("incompatible B and absent module leave A available", async ({ page }) => {
  await page.goto("/w/default/m/absent/list?scenario=incompatible-api");
  const canvas = page.locator(".canvas");
  await expect(
    canvas.getByRole("heading", { name: "Module unavailable" }),
  ).toBeVisible();
  await canvas.getByRole("link", { name: "Return to Threads" }).press("Enter");
  await expect(canvas.getByRole("alert")).toContainText(
    /Studio B.*incompatible/i,
  );
  await canvas.getByRole("link", { name: /Studio A/ }).press("Enter");
  await expect(page.getByLabel("Message", { exact: true })).toBeVisible();
});

test("resume starts a new run and keeps the previous conversation", async ({
  page,
}) => {
  await page.goto("/playground?scenario=multiple-servers");
  const canvas = page.locator(".canvas");
  const feed = canvas.getByRole("region", { name: "Conversation" });
  const input = canvas.getByLabel("Message", { exact: true });
  const warning = canvas.getByText(/Some live output may be missing/);
  await canvas.getByRole("link", { name: /Studio B/ }).press("Enter");
  async function send(text: string) {
    await input.fill(text);
    await expect(
      canvas.getByRole("button", { name: "Send", exact: true }),
    ).toBeEnabled();
    await input.press("Enter");
    await expect(feed.getByText(text, { exact: true })).toHaveCount(1);
    await expect(canvas.locator(".activity")).toHaveText("ready");
  }
  await send("Before resume");
  await expect(warning).toHaveCount(0);
  await page.getByRole("link", { name: "Unload thread" }).press("Enter");
  await canvas.getByRole("button", { name: "Unload thread" }).press("Enter");
  await expect(canvas.locator(".activity")).toHaveText("unloaded");
  await expect(warning).toHaveCount(0);
  await send("After resume");
  await expect(warning).toBeVisible();
  await expect(feed.getByText("Before resume", { exact: true })).toHaveCount(1);
  await expect(feed.locator("pre code")).toHaveCount(2);
});

test("preview follows the latest reply on resize unless reading history", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1350, height: 840 });
  await page.goto("/playground?scenario=reading-position&view=preview");
  await page
    .getByRole("link", { name: /Review release notes.*Studio A/ })
    .click();
  const feed = page.getByRole("region", { name: "Conversation" });
  await expect(feed.locator(".reply").last()).toBeInViewport();
  await page.setViewportSize({ width: 390, height: 720 });
  const gap = () =>
    feed.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
  await expect.poll(gap, { timeout: 1600 }).toBeLessThanOrEqual(2);
  // A reflow can race the queued event from scrolling to the bottom.
  await feed.evaluate((el) => {
    el.scrollTop = 0;
    el.scrollTop = el.scrollHeight;
    const replies = el.querySelectorAll<HTMLElement>(".reply");
    replies[replies.length - 1].style.minHeight = "320px";
  });
  await expect.poll(gap).toBeLessThanOrEqual(2);
  await feed.evaluate((el) => {
    el.scrollTop = 0;
  });
  await expect(feed.locator(".reply").first()).toBeInViewport();
  await page.setViewportSize({ width: 1024, height: 780 });
  await expect(feed.locator(".reply").first()).toBeInViewport();
  expect(await gap()).toBeGreaterThan(100);
});

test("preview filters choices and keeps settings centered over the thread", async ({
  page,
}) => {
  await page.goto("/playground?scenario=studio&view=preview");
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  await button("Workspace settings").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Add server" })).toBeVisible();
  await button("Back to threads").click();
  const centered = () =>
    dialog.evaluate((el) =>
      Math.abs(
        el.getBoundingClientRect().left * 2 +
          el.getBoundingClientRect().width -
          innerWidth,
      ),
    );

  await page.getByRole("button", { name: /^Model:/ }).click();
  const filter = page.getByRole("searchbox");
  await filter.fill("mini");
  await expect(page.getByRole("option", { name: "GPT-5.4 mini" })).toHaveCount(
    1,
  );
  await expect(page.getByRole("option", { name: "Use “mini”" })).toBeVisible();
  await filter.press("Enter");
  await expect(
    page.getByRole("button", { name: /^Model:.*mini/ }),
  ).toBeVisible();
  await button("Create empty thread").click();
  await button("Thread settings").click();
  await expect(dialog).toHaveAccessibleName("Thread settings");
  expect(await centered()).toBeLessThan(3);
  await expect(page.locator("select")).toHaveCount(0);
  await dialog.getByRole("button", { name: /^Effort:/ }).click();
  await page.getByRole("option", { name: "High" }).click();
  await button("Save changes").click();
  await expect(dialog).toHaveCount(0);
  await expect(page.locator(".conversation .controls")).toContainText("high");
  await page.setViewportSize({ width: 320, height: 720 });
  const settings = page.getByRole("button", { name: /^Model and effort:/ });
  const controls = page.locator(".conversation .controls");
  await expect(settings).toBeVisible();
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  const labels = settings.locator("span");
  await expect(labels).toHaveText(["GPT-5.4 mini", "· high"]);
  expect(
    await labels.evaluateAll((nodes) =>
      nodes
        .filter((node) => node.scrollWidth > node.clientWidth)
        .map((node) => node.textContent),
    ),
  ).toEqual([]);
  expect(await controls.evaluate((el) => el.clientHeight)).toBeLessThanOrEqual(
    44,
  );
  expect(
    await controls.evaluate((el) =>
      Array.from(el.children).every((child) => {
        const row = el.getBoundingClientRect();
        const box = child.getBoundingClientRect();
        return (
          box.right <= row.right + 1 &&
          Math.abs(box.top + box.height / 2 - row.top - row.height / 2) < 2
        );
      }),
    ),
  ).toBe(true);
  await settings.click();
  await expect(dialog).toHaveAccessibleName("Thread settings");
});
test("preview swaps Stop and Send and accepts a follow-up during generation", async ({
  page,
}) => {
  await page.goto("/playground?scenario=studio&view=preview");
  const input = page.getByLabel("Message", { exact: true });
  await input.fill("Check it");
  await input.press("Enter");
  const stop = page.getByRole("button", { name: "Cancel turn" });
  const send = page.getByRole("button", { name: "Send", exact: true });
  await expect(stop).toBeVisible();
  await expect(send).toBeHidden();
  const position = (el: HTMLElement | SVGElement) =>
    el.getBoundingClientRect().right;
  const right = await stop.evaluate(position);
  await input.fill("Also check docs");
  await expect(stop).toBeHidden();
  expect(await send.evaluate(position)).toBeCloseTo(right, 0);
  await send.click();
  await expect(page.locator(".bubble")).toHaveCount(2);
  await stop.click();
  await expect(stop).toBeHidden();
  await expect(send).toBeDisabled();
});

for (const width of [320, 1366]) {
  test(
    "Settings opens operations with the server menu at " + width + "px",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 640 });
      await page.goto("/playground?scenario=studio&view=preview");
      if (width === 320)
        await page.getByRole("button", { name: "Toggle sidebar" }).click();
      const sidebar = page.getByLabel("Sidebar", { exact: true });
      await expect(
        sidebar.getByRole("link", { name: "Operations" }),
      ).toHaveCount(0);
      await sidebar
        .getByRole("link", { name: "Settings", exact: true })
        .press("Enter");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(
        page.getByRole("heading", { name: "Interface" }),
      ).toBeVisible();
      const canvas = page.locator(".canvas");
      await canvas.getByRole("link", { name: /Default/ }).click();
      await canvas.getByRole("link", { name: /Studio B/ }).click();
      const rail = async () => {
        if (width === 320)
          await page.getByRole("button", { name: "Toggle sidebar" }).click();
      };
      await rail();
      await sidebar.getByRole("link", { name: "Operations" }).click();
      await expect(page).toHaveURL(/s\/B\/m\/operations\/settings\/operations/);
      await rail();
      await page
        .getByRole("button", { name: "Settings for: Default / Studio B" })
        .click();
      await page.getByRole("option", { name: "Default / Studio A" }).click();
      await expect(page).toHaveURL(/s\/A\/m\/operations\/settings\/operations/);
      await page.goBack();
      await expect(page).toHaveURL(/s\/B\/m\/operations\/settings\/operations/);
      await page.getByRole("button", { name: "Back to threads" }).click();
      await expect(page.getByLabel("Message", { exact: true })).toBeVisible();
    },
  );
}

test("preview pages through both servers without losing the open conversation", async ({
  page,
}) => {
  await page.goto("/playground?scenario=hundred-threads&view=preview");
  const rail = page.getByRole("navigation", { name: "Recent threads" });
  const links = rail.getByRole("link");
  const older = page.getByRole("button", { name: "Older" });
  const newer = page.getByRole("button", { name: "Newer" });
  await expect(links).toHaveCount(20);
  await expect(newer).toBeDisabled();
  await links.first().click();
  const draft = page.getByLabel("Message", { exact: true });
  await draft.fill("Keep me");
  const seen = new Set<string>();
  for (let i = 0; i < 5; i++) {
    if (i) await older.click();
    await expect(links.first()).toContainText(
      "Checklist " + (i * 10 + 1) + " ",
    );
    await expect(links).toHaveCount(20);
    for (const link of await links.evaluateAll((nodes) =>
      nodes.map((el) => el.getAttribute("href")!),
    ))
      seen.add(link);
  }
  expect(seen.size).toBe(100);
  await expect(older).toBeDisabled();
  await expect(draft).toHaveValue("Keep me");
  await links.last().click();
  await page.reload();
  await expect(rail.locator('[aria-current="page"]')).toContainText(
    "Checklist 50 ",
  );
  await expect(rail.locator('[aria-current="page"]')).toBeInViewport({
    timeout: 1350,
  });
  await newer.click();
  await expect(links.first()).toContainText("Checklist 31 ");
  await page.setViewportSize({ width: 320, height: 640 });
  await page.getByRole("button", { name: "Toggle sidebar" }).click();
  await older.click();
  await expect(links).toHaveCount(20);
  await expect(older).toBeDisabled();
});

for (const width of [320, 1366])
  test(
    "file-only launch, preview and retry at " + width + "px",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await page.goto("/playground?scenario=upload-error&view=preview");
      const button = (name: string) =>
        page.getByRole("button", { name, exact: true });
      await expect(button("Create empty thread")).toBeEnabled();
      const buffer = await page.screenshot({
        clip: { x: 0, y: 0, width: 240, height: 160 },
      });
      const shot = {
        name: "mobile-login-with-full-path-and-error-details.png",
        mimeType: "image/png",
        buffer,
      };
      const choose = page.waitForEvent("filechooser");
      await button("Attach files").press("Enter");
      await (
        await choose
      ).setFiles([
        shot,
        { ...shot, name: "fixed.png" },
        {
          name: "trace.log",
          mimeType: "text/plain",
          buffer: Buffer.from("line"),
        },
      ]);
      const preview = page.getByRole("button", { name: /^mobile-login/ });
      await preview.press("Enter");
      await expect(page.getByRole("dialog")).toHaveAccessibleName(shot.name);
      await page.keyboard.press("Escape");
      await expect(preview).toBeFocused();
      if (width === 320) await button("Show all 3 files").press("Enter");
      await button("Remove trace.log").press("Enter");
      await expect(button("Remove fixed.png")).toBeFocused();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth),
      ).toBe(width);
      await page.screenshot({
        path: "ui/thread-screenshots/files-" + width + ".png",
      });
      await button("Start thread and send").press("Enter");
      await button("Retry upload and send").press("Enter");
      const rows = page.locator(".bubble summary");
      await expect(rows).toHaveCount(2);
      await rows.first().press("Enter");
      await expect(button("Copy path")).toBeVisible();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth),
      ).toBe(width);
    },
  );

test("the launch action stays in place without attachments and with long settings", async ({
  page,
}) => {
  const send = page.getByRole("button", { name: "Create empty thread" });
  const position = () =>
    send.evaluate((el) => {
      const rect = el.getBoundingClientRect();
      return [rect.top, rect.right];
    });
  const expected: number[][] = [];
  for (const scenario of ["empty-list", "studio"]) {
    await page.goto("/playground?scenario=" + scenario + "&view=preview");
    if (scenario === "empty-list")
      await expect(
        page.getByText("Open a project directory on a server to begin."),
      ).toBeVisible();
    else await expect(send).toBeEnabled();
    await page.evaluate(() => document.fonts.ready);
    for (const [index, width] of [320, 470, 471].entries()) {
      await page.setViewportSize({ width, height: 800 });
      if (scenario === "empty-list") expected.push(await position());
      else expect(await position()).toEqual(expected[index]);
    }
  }
  const before = await position();
  await page.getByRole("button", { name: /^Effort:/ }).click();
  await expect(page.getByRole("searchbox")).toHaveCount(0);
  await page.getByRole("option", { name: "High" }).click();
  await page.getByRole("button", { name: /^Model:/ }).click();
  const search = page.getByRole("searchbox");
  await search.fill("very-long-model".repeat(8));
  await search.press("Enter");
  await expect(
    page.getByRole("button", { name: /^Model: very-long/ }),
  ).toBeVisible();
  expect(await position()).toEqual(before);
});

test("archive, undo, search by title and restore a draft", async ({ page }) => {
  await page.goto("/playground?scenario=studio&view=preview");
  const title = "Fix image validation";
  const row = page.getByRole("link", { name: new RegExp(title) });
  const button = (name: string) =>
    page.getByRole("button", { name, exact: true });
  const archive = button("Archive " + title);
  await row.click();
  const draft = page.getByLabel("Message", { exact: true });
  await draft.fill("unfinished");
  await draft.hover();
  await expect(archive).toHaveCSS("opacity", "0");
  await row.hover();
  await expect(archive).toHaveCSS("opacity", "1");
  await archive.click();
  await button("Undo").click();
  await expect(draft).toHaveValue("unfinished");
  await row.hover();
  await archive.click();
  await expect(row).toHaveCount(0);
  await page.keyboard.press("Control+k");
  await page.getByLabel("Search commands and resources").fill("validation");
  await expect(
    page.getByRole("button", { name: /Fix image validation · Studio A/ }),
  ).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("link", { name: "Archive", exact: true }).click();
  await expect(button("Undo")).toHaveCount(0);
  const query = page.getByRole("searchbox", { name: "Search threads" });
  await query.fill("tariboy");
  await expect(page.getByText("No matching threads")).toBeVisible();
  await query.fill("VALID");
  await button("Active").click();
  await expect(query).toHaveValue("VALID");
  await button("Archived").click();
  await page.locator(".archive-result").getByText(title).click();
  await expect(draft).toHaveCount(0);
  await expect(page.getByText(/builder now reports/)).toBeVisible();
  await button("Back to archive").click();
  await expect(query).toHaveValue("VALID");
  await page.locator(".archive-result").getByText(title).click();
  await button("Restore thread").click();
  await expect(draft).toHaveValue("unfinished");
  await expect(row).toBeVisible();
});
