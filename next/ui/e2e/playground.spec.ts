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
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText("Studio A");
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
      await expect(
        page.getByRole("heading", { name: "Server unavailable" }),
      ).toBeVisible();
      await expect(button("Allow for this session")).toHaveCount(0);
      await expect(button("Attention center (2)")).toBeVisible();
      await capture("offline");
      await button("Reconnect B").press("Enter");
      await button("Hide controls").press("Enter");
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
  await expect(
    canvas.getByRole("heading", { name: "Server unavailable" }),
  ).toBeVisible();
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
