import { chromium } from "playwright";
import { strict as assert } from "node:assert";
const b = await chromium.launch();
try {
  const p = await b.newPage();
  p.setDefaultTimeout(5000);
  const errors = [];
  p.on("pageerror", (err) => errors.push(err.message));
  p.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });
  await p.goto("http://127.0.0.1:32781/", {
    waitUntil: "networkidle",
    timeout: 60000,
  });
  const snap = async (name) =>
    p.screenshot({ caret: "initial", path: "concepts/" + name + ".png" });
  for (const w of [1366, 390, 320]) {
    await p.setViewportSize({ width: w, height: 820 });
    if (w !== 1366) await p.reload({ waitUntil: "networkidle" });
    await p.evaluate(() => document.fonts.ready);
    await snap("start" + w);
    const click = (name) =>
      p.getByRole("button", { name, exact: true }).first().click();
    const menu = async () => {
      if (w <= 760) await click("Toggle sidebar");
    };
    await p.getByRole("button", { name: /^Working directory / }).click();
    await p.getByRole("button", { name: "~/github/tariboy-store" }).click();
    await click("Use folder");
    await p.getByLabel("Harness").selectOption("Claude Code");
    await p
      .getByLabel("Message", { exact: true })
      .fill("Update the developer image");
    await p.keyboard.press("Enter");
    await p.locator(".bubble").waitFor();
    assert.match(await p.locator(".folder").innerText(), /tariboy-store/);
    await menu();
    await click("Thread permissions");
    await snap("thread" + w);
    await menu();
    const groups = p.locator("aside summary");
    assert.deepEqual(await groups.allTextContents(), [
      "Pinned",
      "Threads",
      "Agents",
      "Agent images",
    ]);
    const threads = p.locator("aside details").nth(1);
    const agents = p.locator("aside details").nth(2);
    assert.ok(await threads.getByText("Thread permissions").isVisible());
    assert.ok(await agents.getByText("developer").isVisible());
    assert.ok((await agents.boundingBox()).y > (await threads.boundingBox()).y);
    await snap("sidebar" + w);
    await p
      .locator("aside")
      .getByRole("button", { name: /^developer/ })
      .first()
      .click();
    await p.getByText("Mail from reviewer", { exact: false }).first().waitFor();
    await p.mouse.move(0, 0);
    await snap("agents" + w);
    await click("Actions");
    await p
      .getByRole("button", { name: "Cancel iteration", exact: true })
      .waitFor();
    await snap("actions" + w);
    await click("View logs");
    await p.getByRole("dialog", { name: "View logs" }).waitFor();
    await p.keyboard.press("Escape");
    await click("Iteration #42");
    await p.getByText(/#41 · Manual/).click();
    await click("Go to latest iteration");
    await p.getByRole("button", { name: /^Automatic runs/ }).click();
    await p.getByLabel("Recurring runs").selectOption("Interval");
    await p.getByLabel("Every (minutes)").fill("15");
    await snap("rules" + w);
    await click("Save changes");
    await p.getByLabel("Agent instructions").fill("Check the API tests too");
    await click("Send instructions");
    await p.getByText("Check the API tests too").waitFor();
    await click("Stop iteration");
    await click("Run now");
    await p.getByText("Iteration #43", { exact: true }).waitFor();
    await p
      .locator(".canvas")
      .getByRole("button", { name: "Agent settings" })
      .click();
    await snap("settings" + w);
    await p.locator("dialog summary").filter({ hasText: "Run" }).click();
    await p.getByLabel("Recurring runs").selectOption("Schedule");
    await p.getByLabel("Daily at (UTC)").fill("12:45");
    await click("Save changes");
    assert.match(await p.locator(".automation").innerText(), /12:45/);
    assert.equal(
      await p.evaluate(() => document.documentElement.scrollWidth - innerWidth),
      0,
    );

    await menu();
    assert.equal(await p.locator("aside .active").count(), 1);
    assert.ok(await threads.getByText("Thread permissions").isVisible());
    await p.getByText("Agent images", { exact: true }).click();
    await p.locator("aside").getByText("basic", { exact: true }).click();
    await p.getByText("basic:latest").waitFor();
    await snap("images" + w);
    console.log(
      w,
      await p.evaluate(() => /[а-яё]/i.test(document.body.innerText)),
      await p.evaluate(() => document.documentElement.scrollWidth - innerWidth),
    );
  }
  assert.deepEqual(errors, []);
} finally {
  await b.close();
}
