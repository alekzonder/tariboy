// Run against preview.mjs. Only the dedicated local fixture receives commands.
import assert from "node:assert/strict";
import { chromium } from "playwright";

const browser = await chromium.launch();
try {
  for (const name of ["a-queue-ledger", "b-activity-stream", "c-task-focus"]) {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 900 },
    });
    const incoming = [],
      outgoing = [];
    page.on("websocket", (socket) => {
      if (!socket.url().endsWith("/demo-events")) return;
      socket.on("framereceived", ({ payload }) => incoming.push(payload));
      socket.on("framesent", ({ payload }) => outgoing.push(payload));
    });
    const step = (n) =>
      page
        .locator('.live-tasks[data-step="' + n + '"]')
        .waitFor({ timeout: 8000 });
    const button = (name) => page.getByRole("button", { name, exact: true });
    await page.goto(
      "http://127.0.0.1:6017/iframe.html?viewMode=story&id=tasks-live-01-concepts-" +
        name +
        "--desktop",
    );
    await button("Play demo").click();
    const draft = page.getByRole("textbox", { name: "Comment on DEV-39" });
    await draft.fill("Keep this draft");
    await draft.evaluate((field) => field.setSelectionRange(2, 7));
    await step(2);
    await step(3);
    await step(4);
    assert.deepEqual(incoming, ["1", "2", "3", "4"]);
    assert.deepEqual(outgoing, ["play"]);
    assert.deepEqual(
      await draft.evaluate((field) => [
        document.activeElement === field,
        field.selectionStart,
        field.selectionEnd,
      ]),
      [true, 2, 7],
    );
    await button("Restart").click();
    await step(0);
    await button("Disconnect").click();
    await button("Next event").click();
    await button("Next event").click();
    await step(0);
    assert(await button("Post comment").isDisabled());
    await button("Reconnect").click();
    await step(2);
    assert.equal(await draft.inputValue(), "Keep this draft");
    assert.equal(await page.locator(".lt-note").count(), 2);
    await page.close();
    console.log(name, "passed");
  }
} finally {
  await browser.close();
}
