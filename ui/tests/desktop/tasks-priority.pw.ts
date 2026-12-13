import { expect, test, waitForTasks } from "./fixture";
import type { W3CClient, W3CElement } from "./w3c";

async function drag(desktop: W3CClient, source: W3CElement, target: W3CElement): Promise<void> {
  await desktop.performActions([
    {
      type: "pointer",
      id: "task-priority-mouse",
      parameters: { pointerType: "mouse" },
      actions: [
        { type: "pointerMove", duration: 0, origin: source, x: 0, y: 0 },
        { type: "pointerDown", button: 0 },
        { type: "pause", duration: 150 },
        { type: "pointerMove", duration: 150, origin: source, x: 12, y: 0 },
        { type: "pointerMove", duration: 400, origin: target, x: -12, y: 0 },
        { type: "pointerMove", duration: 150, origin: target, x: 0, y: 0 },
        { type: "pause", duration: 150 },
        { type: "pointerUp", button: 0 },
      ],
    },
  ]);
}

test("orders, edits, and reorders task priorities in the production Desktop", async ({
  desktop,
}) => {
  await waitForTasks(desktop);

  await desktop.execute(`
    window.__taskPrioritySetup = "running";
    window.__TAURI_INTERNALS__.invoke("daemon_status")
      .then(async (status) => {
        window.__taskPriorityBaseURL = status.base_url;
        const call = async (method, path, body) => {
          const response = await fetch(status.base_url + path, {
            method,
            headers: body === undefined ? undefined : { "content-type": "application/json" },
            body: body === undefined ? undefined : JSON.stringify(body),
          });
          const envelope = await response.json();
          if (!response.ok || !envelope.ok) throw new Error(path + ": " + JSON.stringify(envelope.error));
          return envelope.result;
        };
        await call("POST", "/api/task-queues", { prefix: "PRI", name: "Priority Desktop E2E" });
        const critical = await call("POST", "/api/tasks", { queue: "PRI", title: "Critical first", priority: "P0" });
        const criticalSecond = await call("POST", "/api/tasks", { queue: "PRI", title: "Critical second", priority: "P0" });
        const low = await call("POST", "/api/tasks", { queue: "PRI", title: "Low last", priority: "P3" });
        window.__taskPriorityKeys = { critical: critical.key, criticalSecond: criticalSecond.key, low: low.key };
        window.__taskPrioritySetup = "ready";
      })
      .catch((error) => { window.__taskPrioritySetup = "error: " + String(error); });
    return true;
  `);
  await expect
    .poll(() => desktop.execute<string>("return window.__taskPrioritySetup || '';"), {
      timeout: 60_000,
    })
    .toBe("ready");

  const { critical, criticalSecond, low } = await desktop.execute<{
    critical: string;
    criticalSecond: string;
    low: string;
  }>("return window.__taskPriorityKeys");
  await desktop.execute(`window.location.hash = "#/tasks"; return true;`);
  await expect
    .poll(() => desktop.execute<string>("return document.body?.innerText || '';"))
    .toContain("Critical first");
  await expect
    .poll(() =>
      desktop.execute<string[]>(`
    return [...document.querySelectorAll('[data-testid^="task-row-PRI-"]')]
      .map((row) => row.getAttribute("data-testid"));
  `),
    )
    .toEqual([critical, criticalSecond, low].map((key) => `task-row-${key}`));
  await expect
    .poll(() =>
      desktop.execute<string[]>(`
    return [...document.querySelectorAll('[data-testid^="task-row-PRI-"] .task-priority')]
      .map((marker) => marker.getAttribute("aria-label"));
  `),
    )
    .toEqual(["P0 Critical", "P0 Critical", "P3 Low"]);

  await desktop.elementClick(
    await desktop.findElement("css selector", `[data-testid="task-row-${low}"] .task-row-main`),
  );
  // WebKit can expose the controls while the opening zoom still moves the Save button.
  await expect
    .poll(() =>
      desktop.execute<boolean>(`
    const dialog = document.querySelector('.task-detail-dialog');
    if (dialog?.querySelector('header h2')?.textContent !== "${low}") return false;
    if (dialog.getAnimations().length || getComputedStyle(dialog).opacity !== "1") return false;
    const label = [...dialog.querySelectorAll('label')]
      .find((candidate) => candidate.textContent.trim().startsWith("Priority"));
    return label?.querySelector("select:enabled")?.value === "P3";
  `),
    )
    .toBe(true);
  await desktop.execute(`
    const label = [...document.querySelectorAll('.task-detail-panel label')]
      .find((candidate) => candidate.textContent.trim().startsWith("Priority"));
    const select = label.querySelector("select");
    select.value = "P0";
    select.dispatchEvent(new Event("change", { bubbles: true }));
    return true;
  `);
  const save = await desktop.findElement(
    "xpath",
    "//*[contains(@class,'task-detail-panel')]//button[normalize-space(.)='Save task']",
  );
  await expect.poll(() => desktop.elementProperty(save, "disabled")).toBe(false);
  await desktop.elementClick(save);
  await expect
    .poll(() =>
      desktop.execute<string>(`
    return document.querySelector('[data-testid="task-row-${low}"] .task-priority')?.getAttribute("aria-label") || "";
  `),
    )
    .toBe("P0 Critical");

  await desktop.elementClick(
    await desktop.findElement("css selector", '[aria-label="Close task detail"]'),
  );
  await expect
    .poll(() => desktop.execute<boolean>("return !document.querySelector('.task-detail-panel')"))
    .toBe(true);
  const secondGrip = await desktop.findElement(
    "css selector",
    `[aria-label="Move ${criticalSecond}"]`,
  );
  const beforeFirst = await desktop.findElement(
    "css selector",
    `[data-testid="drop-before-${critical}"]`,
  );
  await drag(desktop, secondGrip, beforeFirst);
  await expect
    .poll(
      () =>
        desktop.execute<boolean>(`
    if (window.__taskPriorityOrderPending) return false;
    window.__taskPriorityOrderPending = true;
    fetch(window.__taskPriorityBaseURL + "/api/tasks")
      .then((response) => response.json())
      .then((envelope) => {
        const tasks = envelope.result.tasks;
        const first = tasks.find((task) => task.key === window.__taskPriorityKeys.critical);
        const second = tasks.find((task) => task.key === window.__taskPriorityKeys.criticalSecond);
        window.__taskPriorityOrder = second.position < first.position;
      })
      .finally(() => { window.__taskPriorityOrderPending = false; });
    return window.__taskPriorityOrder === true;
  `),
      { timeout: 30_000 },
    )
    .toBe(true);
});
