import { expect, test } from "@playwright/test";

for (const width of [320, 1366]) {
  test("focusAndStaleResults at " + width + "px", async ({ page }) => {
    await page.setViewportSize({ width, height: width === 320 ? 568 : 768 });
    await page.goto("/playground?scenario=workbench");
    const button = (name: string) =>
      page.getByRole("button", { name, exact: true });
    const capture = async (state: string) => {
      await page.evaluate(() => document.fonts.ready);
      expect(
        await page
          .locator("html,.canvas,dialog[open],.fields")
          .evaluateAll((nodes) =>
            nodes.every((el) => el.scrollWidth <= el.clientWidth),
          ),
      ).toBe(true);
      await page.screenshot({
        path: "ui/thread-screenshots/workbench-" + state + "-" + width + ".png",
        animations: "disabled",
      });
    };
    await button("Hide controls").click();
    const filter = page.getByLabel("Filter threads");
    await expect(filter).toBeVisible();
    expect(
      await filter.evaluate(
        (el) =>
          el.getBoundingClientRect().top -
          el.closest(".canvas")!.getBoundingClientRect().top,
      ),
    ).toBeLessThan(95);
    await capture("list");
    await button("Attention center (1)").click();
    await expect(button("Review changes · Studio B")).toBeVisible();
    await capture("attention");
    await page.keyboard.press("Escape");
    const trigger = button("Command palette");
    await trigger.press("Control+k");
    const search = page.getByLabel("Search commands and resources");
    await expect(search).toBeFocused();
    await search.fill("Review");
    await expect(page.getByText("Archive search unavailable.")).toBeVisible();
    await expect(button("Review release notes · Studio B")).toBeVisible();
    await capture("palette");
    await search.press("Escape");
    await expect(trigger).toBeFocused();
    await trigger.press("Meta+k");
    await search.fill("New thread");
    await search.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(page.getByLabel("Directory")).toBeVisible();
    expect(
      await page
        .getByLabel("Directory")
        .evaluate(
          (el) =>
            el.getBoundingClientRect().top -
            el.closest(".canvas")!.getBoundingClientRect().top,
        ),
    ).toBeLessThan(200);
    await capture("new");
    await page.goBack();
    await page
      .locator(".canvas")
      .getByRole("link", { name: /Studio B/ })
      .click();
    await expect(page.getByLabel("Message")).toBeVisible();
    if (width === 320) await button("Toggle inspector").click();
    await expect(page.getByLabel("Inspector", { exact: true })).toBeVisible();
    await capture("inspector");
    const directory = page
      .locator(".inspector")
      .getByText("Directory", { exact: true });
    expect(
      await directory.evaluate((label) => {
        const range = document.createRange();
        range.selectNodeContents(label);
        return range.getClientRects().length;
      }),
    ).toBe(1);
    expect(
      await page
        .locator(".inspector dd")
        .evaluateAll(
          (values) =>
            new Set(values.map((value) => value.getBoundingClientRect().left))
              .size,
        ),
    ).toBe(1);
    if (width === 320) await page.keyboard.press("Escape");
    if (width > 760) {
      for (const [name, dx] of [
        ["Resize sidebar", 40],
        ["Resize inspector", -40],
      ] as const) {
        const handle = page.getByRole("separator", { name });
        const box = (await handle.boundingBox())!;
        const x = box.x + box.width / 2,
          y = box.y + box.height / 2;
        await page.mouse.move(x, y);
        await page.mouse.down();
        await page.mouse.move(x + dx, y);
        await page.mouse.up();
        await expect(handle).toHaveAttribute("aria-valuenow", "286");
        await handle.press("Home");
        await expect(handle).toHaveAttribute("aria-valuenow", "200");
      }
    }
    await button("Layout settings").click();
    await expect(page.getByLabel("Sidebar width")).toHaveCount(0);
    await capture("settings");
    if (width === 320) {
      const last = page.getByLabel("Review visibility");
      for (
        let i = 0;
        i < 14 && !(await last.evaluate((el) => el === document.activeElement));
        i++
      )
        await page.keyboard.press("Tab");
      await expect(last).toBeFocused();
      await expect(last).toBeInViewport({ ratio: 1 });
      await capture("settings-end");
    }
    await page.keyboard.press("Escape");

    if (width === 320) {
      await button("Toggle sidebar").click();
      await capture("sidebar");
    }
    await button("Workspace settings").click();
    await button("New workspace").click();
    await page.getByLabel("Workspace name").fill("Other");
    await button("Create workspace").click();
    if (width !== 320) await button("Close").click();
    await expect(button("Close")).toBeHidden();
    await page.goBack();
    await expect(page.getByLabel("Message")).toBeVisible();
    await trigger.click();
    await search.fill("Review");
    await expect(button("Review release notes · Studio B")).toBeVisible();
    await page.goForward();
    await expect(search).toBeHidden();
    await trigger.click();
    await search.fill("Review");
    await expect(page.getByText("No matches")).toBeVisible();
    await expect(page.getByText(/Studio B/)).toHaveCount(0);
  });
}
