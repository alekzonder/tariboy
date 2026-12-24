import { strict as assert } from "node:assert";
import { readFileSync, readdirSync } from "node:fs";
import { createRequire } from "node:module";
import { chromium } from "playwright";

const url = process.env.STORYBOOK_URL || "http://127.0.0.1:6006";
const index = await (await fetch(url + "/index.json")).json();
const stories = Object.values(index.entries).filter((s) => s.type === "story");
const titles = new Set(stories.map((s) => s.title.split("/").at(-1)));
const components = readdirSync("design-system")
  .filter((f) => f.endsWith(".tsx"))
  .flatMap((file) =>
    Array.from(
      readFileSync("design-system/" + file, "utf8").matchAll(
        /export function ([A-Z]\w*)/g,
      ),
      (match) => match[1],
    ),
  );
assert.deepEqual(
  components.filter((name) => !titles.has(name)),
  [],
  "Missing individual Storybook entries",
);
console.log(components.length, "components with individual entries");
const browser = await chromium.launch();
try {
  const page = await browser.newPage();
  await page.addInitScript({
    path: createRequire(import.meta.url).resolve("axe-core/axe.min.js"),
  });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const open = async (id) => {
    await page.goto(url + "/iframe.html?audit&viewMode=story&id=" + id);
    await page.waitForSelector("#storybook-root .tariboy > *", {
      timeout: 15000,
    });
    if (id === "overview--library") {
      await page.locator(".directory a").first().waitFor();
      const links = await page
        .locator(".directory a")
        .evaluateAll((els) =>
          els.map((el) => el.getAttribute("href").split("/story/").at(-1)),
        );
      assert.ok(links.length >= components.length);
      assert.ok(links.every((link) => index.entries[link]));
    }
    if (
      id.startsWith("patterns-agent-dialogs--actions") ||
      id.startsWith("components-actionsmenu--")
    )
      await page.waitForSelector(".actions-menu:popover-open");
    else if (
      /^(forms-(mailform|confirmaction|assign-image|working-directory|agent-settings|automatic-runs)|patterns-agent-dialogs|components-sheet)--/.test(
        id,
      )
    )
      await page.waitForSelector("dialog[open]");
    if (
      id.endsWith("--invalid-path") ||
      id === "forms-agent-settings--duplicate-name"
    )
      await page.getByRole("alert").waitFor();
    if (id === "forms-agent-settings--access")
      await page.getByLabel("Capabilities").waitFor();
    assert.equal(
      await page.locator("body.sb-show-errordisplay").count(),
      0,
      id,
    );
    assert.deepEqual(errors, [], id);
  };
  const issues = [];
  for (const story of stories) {
    await open(story.id).catch((error) => {
      throw new Error(story.id, { cause: error });
    });
    await page.evaluate(() => document.fonts.ready);
    const failures = await page.evaluate(async () =>
      (
        await window.axe.run(document.querySelector(".tariboy"), {
          runOnly: {
            type: "tag",
            values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"],
          },
        })
      ).violations.map((rule) => [
        rule.id,
        rule.nodes[0].target,
        rule.nodes[0].failureSummary,
      ]),
    );
    if (failures.length) issues.push([story.id, failures]);
    await page.setViewportSize({ width: 320, height: 760 });
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      320,
      story.id,
    );
    await page.setViewportSize({ width: 1280, height: 800 });
  }
  console.log(stories.length, "stories rendered");
  assert.deepEqual(issues, []);
  await open("foundations-tokens--colors");
  assert.ok((await page.locator(".token-grid .sample").count()) > 0);
  await open("components-button--playground");
  const button = page.getByRole("button", { name: "Save changes" });
  await page
    .locator(".tariboy")
    .evaluate((el) =>
      el.style.setProperty("--tb-color-primary", "rgb(16, 44, 80)"),
    );
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
  await button.evaluate(async (el) =>
    Promise.all(el.getAnimations().map((anim) => anim.finished)),
  );
  assert.equal(
    await button.evaluate((el) => getComputedStyle(el).backgroundColor),
    "rgb(16, 44, 80)",
  );
  await open("components-listitem--navigation");
  assert.equal(
    await page
      .locator(".item span")
      .first()
      .evaluate((el) => getComputedStyle(el).whiteSpace),
    "nowrap",
  );
  await open("patterns-composer--thread");
  const input = page.getByRole("textbox", { name: "Message" });
  const send = page.getByRole("button", { name: "Send message" });
  assert.ok(await send.isDisabled());
  await input.fill("Test message");
  await input.press("Shift+Enter");
  assert.equal(await input.inputValue(), "Test message\n");
  await input.press("Enter");
  assert.equal(await input.inputValue(), "");
  await open("mockup-workspace--new-thread");
  await page.getByRole("button", { name: "developer Working" }).click();
  await page.keyboard.press("F6");
  await page.getByRole("dialog", { name: "Agent settings" }).waitFor();
  await page.keyboard.press("Escape");
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
