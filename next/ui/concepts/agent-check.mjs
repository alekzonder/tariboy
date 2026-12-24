import { chromium } from "playwright";
import { strict as assert } from "node:assert";
import { createRequire } from "node:module";
const browser = await chromium.launch();
try {
  const p = await browser.newPage({ viewport: { width: 1280, height: 840 } });
  const errors = [];
  p.on("pageerror", (err) => errors.push(err.message));
  p.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });
  p.setDefaultTimeout(6500);
  await p.goto("http://127.0.0.1:32781/?agent=reviewer", {
    waitUntil: "networkidle",
    timeout: 30000,
  });
  const click = (name) => p.getByRole("button", { name, exact: true }).click();
  const confirm = (name) =>
    p.locator("dialog").getByRole("button", { name, exact: true }).click();
  const snap = (name) => p.screenshot({ path: "concepts/" + name + ".png" });
  await p.locator(".markdown table").waitFor();
  await snap("completed");
  await p.keyboard.press("F6");
  await p.getByLabel("Working directory").fill("/home/agent/github/test");
  await click("Save changes");
  await p.getByText("Paused", { exact: true }).waitFor();
  await click("Reset session");
  await confirm("Reset session");
  await p.keyboard.press("F2");
  await click("Enable automatic runs");
  await click("Iteration #42");
  await p.getByText(/#40 · Mail/).click();
  await p.getByText(/Native history unavailable/).waitFor();
  await click("Actions");
  await click("Send mail");
  await p.getByLabel("Mail body").fill("Check this patch");
  await confirm("Send mail");
  await p.getByText("Iteration #40").waitFor();
  await click("Go to latest iteration");
  await p.getByText("Iteration #43").waitFor();
  assert.ok(await p.getByLabel("Agent instructions").isDisabled());
  await click("Actions");
  await click("Stop agent");
  await confirm("Stop agent");
  await p.locator(".run-state").filter({ hasText: "Stopped" }).waitFor();
  assert.equal(await p.locator(".automation").innerText(), "Manual only");
  await click("New agent");
  await p.getByLabel("Name", { exact: true }).fill("build-bot");
  await click("Create agent");
  await p.getByText("Ready for the first iteration").waitFor();
  await click("Run now");
  await p
    .locator(".run-state")
    .filter({ hasText: "Completed" })
    .waitFor({ timeout: 11000 });
  await click("Actions");
  await click("More actions");
  await click("Remove agent");
  await confirm("Remove agent");
  assert.equal(await p.getByText("build-bot").count(), 0);
  await p.locator("aside").getByText("docs-writer").click();
  await p.locator(".failure").waitFor();
  await snap("failed");
  await click("developer Working");
  await p.getByText("Edited core/agent_test.go").click();
  await p.locator(".step .plus").first().waitFor();
  await snap("diff");
  await p.addScriptTag({
    path: createRequire(import.meta.url).resolve("axe-core/axe.min.js"),
  });
  for (const step of ["iteration", "actions", "settings"]) {
    if (step === "actions") await click("Actions");
    if (step === "settings") await p.keyboard.press("F6");
    const violations = await p.evaluate(async () =>
      (
        await window.axe.run({
          runOnly: {
            type: "tag",
            values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"],
          },
        })
      ).violations.map((r) => [
        r.id,
        r.nodes[0].target,
        r.nodes[0].failureSummary,
      ]),
    );
    assert.deepEqual(violations, [], step);
  }
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
