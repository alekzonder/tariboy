import { spawnSync } from "node:child_process";
import { access } from "node:fs/promises";
import { join } from "node:path";

import { expect, test, waitForTasks } from "./fixture";

test.use({ tasksCapability: true });

test("opens an agent customer question from the production Desktop notification flow", async ({
  desktop,
  desktopWorker,
}) => {
  desktopWorker.registerAgentForCleanup("question-requester");
  await waitForTasks(desktop);

  await desktop.execute(`
    window.__customerQuestionSetup = "running";
    window.__TAURI_INTERNALS__.invoke("daemon_status")
      .then(async (status) => {
        window.__customerQuestionBaseURL = status.base_url;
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
        const principals = await call("GET", "/api/task-principals");
        await call("POST", "/api/agents", {
          image: "basic:latest", name: "question-requester", harness: "stub",
          interactive: false, env: "STUB_SLEEP=300,STUB_CALL_DONE=0",
        });
        await call("POST", "/api/task-queues", {
          prefix: "ASK", name: "Desktop questions", owners: ["question-requester"],
        });
        const task = await call("POST", "/api/tasks", {
          queue: "ASK", title: "Choose the production behavior", assignee: "question-requester",
        });
        await call("POST", "/api/agents/question-requester/start", {});
        window.__customerQuestionTaskKey = task.key;
        window.__customerQuestionCustomer = principals.customer;
        window.__customerQuestionSetup = "ready";
      })
      .catch((error) => { window.__customerQuestionSetup = "error: " + String(error); });
    return true;
  `);
  await expect
    .poll(() => desktop.execute<string>("return window.__customerQuestionSetup || '';"), {
      timeout: 60_000,
    })
    .toBe("ready");

  const setup = await desktop.execute<{ customer: string; taskKey: string }>(`
    return {
      customer: window.__customerQuestionCustomer,
      taskKey: window.__customerQuestionTaskKey,
    };
  `);
  const socket = join(desktopWorker.runtimeDir, "question-requester.sock");
  const tasks = join(desktopWorker.runtimeDir, "agent-programs", "question-requester", "ttasks");
  await expect
    .poll(
      async () => {
        try {
          await access(socket);
          await access(tasks);
          return true;
        } catch {
          return false;
        }
      },
      { timeout: 30_000 },
    )
    .toBe(true);
  const commented = spawnSync(
    tasks,
    ["--json", "comment", setup.taskKey, `Need a decision from @${setup.customer}`],
    {
      env: {
        HOME: desktopWorker.baseDir,
        TARIBOY_BASE_DIR: desktopWorker.baseDir,
        TARIBOY_RUNTIME_DIR: desktopWorker.runtimeDir,
        TARIBOY_TOOLS_SOCKET: socket,
        TARIBOY_NO_AUTOSTART: "1",
      },
      encoding: "utf8",
      timeout: 30_000,
    },
  );
  expect(commented.status, commented.error?.message || commented.stderr || commented.stdout).toBe(
    0,
  );

  await expect
    .poll(() =>
      desktop.execute<Record<string, string> | null>(`
    if (window.__customerQuestionNotification) return window.__customerQuestionNotification;
    if (window.__customerQuestionNotificationPending) return null;
    window.__customerQuestionNotificationPending = true;
    fetch(window.__customerQuestionBaseURL + "/api/mail?box=inbox")
      .then((response) => response.json())
      .then((envelope) => {
        const letter = envelope.result.letters.find((item) =>
          item.kind === "task.question" && item.data.task_key === window.__customerQuestionTaskKey);
        window.__customerQuestionNotification = letter
          ? { id: letter.id, task_key: letter.data.task_key }
          : null;
      })
      .finally(() => { window.__customerQuestionNotificationPending = false; });
    return null;
  `),
    )
    .not.toBeNull();
  const notification = await desktop.execute<{ id: string; task_key: string }>(
    "return window.__customerQuestionNotification;",
  );
  await desktop.execute(`
    window.__customerQuestionActivation = "running";
    window.__TAURI_INTERNALS__.invoke("task_notification_activate_test", {
      input: {
        host_id: "",
        notification_id: ${JSON.stringify(notification.id)},
        task_key: ${JSON.stringify(notification.task_key)},
      },
    })
      .then(() => { window.__customerQuestionActivation = "activated"; })
      .catch((error) => { window.__customerQuestionActivation = "error: " + String(error); });
    return true;
  `);
  await expect
    .poll(() => desktop.execute<string>("return window.__customerQuestionActivation || '';"))
    .toBe("activated");

  await expect
    .poll(() => desktop.execute<string>("return window.location.hash;"), {
      timeout: 30_000,
    })
    .toBe(`#/tasks?host=local&task=${encodeURIComponent(setup.taskKey)}`);
  await expect
    .poll(() =>
      desktop.execute<string>(`
    return document.querySelector('.task-detail-panel')?.innerText || "";
  `),
    )
    .toContain("Choose the production behavior");
  expect(
    await desktop.execute<string>(
      "return document.querySelector('.task-detail-panel')?.innerText || '';",
    ),
  ).toContain(setup.taskKey);
});
