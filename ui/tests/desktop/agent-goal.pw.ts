import { expect, test, waitForTasks } from "./fixture";
import type { W3CClient } from "./w3c";

async function openGoalSettings(desktop: W3CClient, taskKey: string) {
  // Leave the previous form before checking the persisted Goal settings.
  await desktop.execute(`window.location.hash = "#/tasks"; return true;`);
  await expect
    .poll(() =>
      desktop.execute<boolean>(
        `return !!document.querySelector('[data-testid="task-row-${taskKey}"]');`,
      ),
    )
    .toBe(true);
  await desktop.execute(`window.location.hash = "#/agents/local/worker/settings"; return true;`);
  await expect
    .poll(() =>
      desktop.execute<boolean>(`
        const button = [...document.querySelectorAll('button[aria-expanded]')]
          .find((candidate) => candidate.textContent.trim() === 'Advanced');
        if (!button) return false;
        if (button.getAttribute('aria-expanded') === 'false') button.click();
        return true;
      `),
    )
    .toBe(true);
  await expect
    .poll(() => desktop.execute<string>("return document.body.innerText"))
    .toContain("Current goal");
}

test("configures an agent goal and keeps it after linking a pull request", async ({
  desktop,
  desktopWorker,
}) => {
  await waitForTasks(desktop);

  await desktop.execute(`
    window.__agentGoalSetup = "running";
    window.__TAURI_INTERNALS__.invoke("daemon_status")
      .then(async (status) => {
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
        await call("POST", "/api/agents", { name: "worker", image: "basic:latest", harness: "stub" });
        await call("POST", "/api/task-queues", { prefix: "TARI", name: "Goals" });
        const task = await call("POST", "/api/tasks", { queue: "TARI", title: "Goal one", assignee: "agent:worker" });
        window.__agentGoalTaskKey = task.key;
        await call("POST", "/api/agents/worker/start");
        window.__agentGoalSetup = "ready";
      })
      .catch((error) => { window.__agentGoalSetup = "error: " + String(error); });
    return true;
  `);
  desktopWorker.registerAgentForCleanup("worker");
  await expect
    .poll(() => desktop.execute<string>("return window.__agentGoalSetup || '';"), {
      timeout: 60_000,
    })
    .toBe("ready");
  const taskKey = await desktop.execute<string>("return window.__agentGoalTaskKey");
  expect(taskKey).toMatch(/^TARI-./);
  await expect
    .poll(() => desktop.execute<string>("return document.body.innerText"))
    .toContain("worker");
  await openGoalSettings(desktop, taskKey);
  await expect
    .poll(
      () =>
        desktop.execute<string>(`
    return document.querySelector("#current-goal-task")?.value || "";
  `),
      { timeout: 30_000 },
    )
    .toBe(taskKey);

  await desktop.elementClick(await desktop.findElement("css selector", "#goal-enabled"));
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Save changes']"),
  );
  await expect
    .poll(() => desktop.execute<string>("return document.body.innerText"))
    .toContain("All changes saved");
  await openGoalSettings(desktop, taskKey);
  await expect
    .poll(() =>
      desktop.execute<boolean>(`
    return document.querySelector("#goal-enabled")?.getAttribute("data-state") === "unchecked";
  `),
    )
    .toBe(true);
  await expect
    .poll(() =>
      desktop.execute<string>(`
    return document.querySelector("#current-goal-task")?.value || "";
  `),
    )
    .toBe("No current goal");

  await desktop.elementClick(await desktop.findElement("css selector", "#goal-enabled"));
  await desktop.execute(`
    const input = document.querySelector("#goal-wait-customer-timeout");
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(input, "120");
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return true;
  `);
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Save changes']"),
  );
  await expect
    .poll(() => desktop.execute<string>("return document.body.innerText"))
    .toContain("All changes saved");
  await openGoalSettings(desktop, taskKey);
  await expect
    .poll(() =>
      desktop.execute<boolean>(`
    return document.querySelector("#goal-enabled")?.getAttribute("data-state") === "checked";
  `),
    )
    .toBe(true);
  await expect
    .poll(() =>
      desktop.execute<string>(`
    return document.querySelector("#goal-wait-customer-timeout")?.value || "";
  `),
    )
    .toBe("120");
  await expect
    .poll(
      () =>
        desktop.execute<string>(`
    return document.querySelector("#current-goal-task")?.value || "";
  `),
      { timeout: 30_000 },
    )
    .toBe(taskKey);

  await desktop.execute(`
    window.__agentGoalPR = "saving";
    window.__TAURI_INTERNALS__.invoke("daemon_status")
      .then(async (status) => {
        const taskURL = status.base_url + "/api/tasks/" + encodeURIComponent(window.__agentGoalTaskKey);
        const detailResponse = await fetch(taskURL);
        const detailEnvelope = await detailResponse.json();
        const task = detailEnvelope.result.task;
        const response = await fetch(taskURL, {
          method: "PATCH",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({
            title: task.title, description: task.description, status: task.status,
            assignee: task.assignee, manual_block_reason: task.manual_block_reason,
            priority: task.priority, pull_request: "https://github.com/acme/tariboy/pull/43",
            revision: task.revision,
          }),
        });
        const envelope = await response.json();
        if (!response.ok || !envelope.ok) throw new Error(JSON.stringify(envelope.error));
        window.__agentGoalPR = "saved";
      })
      .catch((error) => { window.__agentGoalPR = "error: " + String(error); });
    return true;
  `);
  await expect
    .poll(() => desktop.execute<string>("return window.__agentGoalPR || '';"), {
      timeout: 30_000,
    })
    .toBe("saved");

  // Adding a pull request leaves this open task eligible for Goal.
  await openGoalSettings(desktop, taskKey);
  await expect
    .poll(
      () =>
        desktop.execute<string>(`
    return document.querySelector("#current-goal-task")?.value || "";
  `),
      { timeout: 30_000 },
    )
    .toBe(taskKey);

  await desktop.execute(
    `window.location.hash = "#/tasks?task=${encodeURIComponent(taskKey)}"; return true;`,
  );
  await expect
    .poll(() => desktop.execute<string>("return document.body.innerText"))
    .toContain(taskKey);
  await expect
    .poll(() =>
      desktop.execute<string>(`
    return [...document.querySelectorAll(".task-detail-panel label")]
      .find((label) => label.textContent.trim() === "Pull request")
      ?.querySelector("input")?.value || "";
  `),
    )
    .toBe("https://github.com/acme/tariboy/pull/43");
});
