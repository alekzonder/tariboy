import { expect, test } from "@playwright/test";

test("resetWithoutNetwork", async ({ page }) => {
  const rpcRequests: string[] = [];
  const record = (url: string) => {
    if (
      /\/(rpc|ws-ticket|openrpc\.json|ui\/config)$/.test(new URL(url).pathname)
    )
      rpcRequests.push(url);
  };
  page.on("request", (request) => record(request.url()));
  page.on("websocket", (socket) => record(socket.url()));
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
  await expect(page).toHaveURL(/\/s\/B\/threads\/1$/);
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
