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
