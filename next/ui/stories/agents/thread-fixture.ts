import { RpcError, type RpcClient } from "@tariboy/client";
import type {
  CoreAgentGetResult as Agent,
  CoreThreadGetResult as Thread,
  CoreIterationGetResult as Run,
  SchemaCoreThreadEvent as Event,
  CoreThreadSendParams,
} from "@tariboy/core-client";
import { createScenario } from "../../playground/scenarios";
import { createWorkspaces } from "../../runtime/workspaces";

export type State =
  | "working"
  | "idle"
  | "fresh"
  | "first"
  | "permission"
  | "failed"
  | "reset"
  | "offline"
  | "long"
  | "uploadError"
  | "process"
  | "canceled";
const image = {
  name: "engineering",
  tags: ["stable"],
  digest: "d83eb567ca42",
  capabilities: ["mail"],
};
function conversation(agent: Agent, title: string, events: Event[] = []) {
  const id = "agent-" + crypto.randomUUID();
  const thread: Thread = {
    id,
    title,
    agent: agent.name,
    harness: agent.harness,
    model: agent.model,
    effort: agent.effort,
    cwd: agent.cwd!,
    status: title ? "ready" : "new",
    session_id: id,
    history: "supported",
    history_action: "read",
    steering: "supported",
    can_fork: true,
    resume: "supported",
    created_at: "",
    updated_at: "",
  };
  function add(Kind: string, Text: string, extra?: Partial<Event>) {
    const number = events.length + 1;
    const event: Event = {
      Kind,
      Text,
      SessionID: id,
      RequestID: thread.request_id ?? "previous",
      ItemID: "item-" + number,
      Seq: BigInt(number),
      Choices: null,
      PermissionID: "",
      Status: "completed",
      ...extra,
    };
    events.push(event);
    return event;
  }
  return { thread, events, add };
}
type Chat = ReturnType<typeof conversation>;
function member(name: string, state: State) {
  const live = [
    "working",
    "permission",
    "process",
    "uploadError",
    "long",
  ].includes(state);
  const agent: Agent = {
    name,
    image: "engineering:stable",
    digest: image.digest,
    capabilities: image.capabilities,
    harness: "codex",
    model: "GPT-5.4",
    effort: "medium",
    permission_mode: "ask",
    execution_mode: state === "process" ? "exec" : "session",
    cwd: "/projects/tariboy",
    session_policy: state === "fresh" ? "fresh" : "persistent",
    running: live,
    interval_seconds: 1800,
    reset_required: state === "reset",
    prompt: "Review the latest changes and report any failing tests.",
  };
  const current = conversation(
    agent,
    state === "first" ? "" : "Preserve the timeout",
  );
  if (state === "long")
    current.thread.title =
      "Preserve the timeout when changing the model for workspaces with custom session defaults";
  if (state === "process") {
    current.thread.title = "Run the timeout regression";
    current.thread.execution_mode = "exec";
  }
  const chats = [current];
  const runs: Run[] = [];
  function record(
    chat: Chat,
    trigger: string,
    status: string,
    started_at: string,
  ) {
    const { thread } = chat;
    const id =
      name === "developer"
        ? String(40 + runs.length)
        : name + "-" + (runs.length + 1);
    runs.unshift({
      id,
      agent: name,
      thread_id: thread.id,
      digest: agent.digest,
      cwd: agent.cwd,
      harness: agent.harness,
      model: agent.model,
      execution_mode: agent.execution_mode,
      session_policy: agent.session_policy,
      trigger,
      status,
      started_at,
      exit_code: status === "failed" ? 1 : 0,
    });
    thread.iteration_id = id;
    thread.updated_at = started_at;
    thread.run_id = status === "running" ? id : undefined;
    if (status === "running") {
      thread.request_id = id;
      thread.status = "running";
    }
    if (agent.session_policy === "persistent")
      agent.current_thread_id = thread.id;
  }
  if (state !== "first") {
    if (name === "developer") {
      const tasks = [
        "Review the release notes",
        "Check the CLI help text",
        "Test offline recovery",
        "Verify the backup format",
        "Review the install script",
        "Check session permissions",
        "Inspect workspace logs",
        "Test the new shortcuts",
        "Check the build cache",
        "Review the API changes",
        "Verify the notification settings",
        "Run the browser tests",
      ];
      tasks.forEach((title, index) => {
        const chat = conversation(agent, title);
        chat.add("user", title);
        chat.add("message", "The checks passed. No changes were needed.");
        chats.splice(1, 0, chat);
        record(
          chat,
          "Scheduled",
          "completed",
          tasks.length - index + 1 + " days ago, 09:00",
        );
      });
    }
    const older = conversation(agent, "Check image validation");
    older.add("user", "Which field is missing from the image manifest?");
    older.add(
      "message",
      "The manifest is missing `name`. The builder now reports the line number before starting the build.",
    );
    chats.splice(1, 0, older);
    record(older, "Scheduled", "completed", "Yesterday, 16:20");
    const { thread, add } = current;
    add(
      "user",
      "Changing the model resets the agent’s timeout. Can you reproduce it?",
    );
    add(
      "message",
      "I reproduced it. The update replaces the full configuration, so the timeout falls back to its default.",
    );
    if (agent.session_policy === "persistent")
      record(current, "Mail", "completed", "Today, 10:12");

    record(
      current,
      "Manual",
      live ? "running" : state === "failed" ? "failed" : "completed",
      "Today, 10:34",
    );
    if (state === "long") {
      add(
        "user",
        "Проверь, что после смены модели сохраняется таймаут для проекта с длинным именем.",
      );
      add(
        "message",
        "The affected project is `workspace_with_a_custom_request_timeout_and_workspace_specific_agent_configuration`. The update currently replaces the saved value.",
      );
    }
    add("user", "Fix the update and add a regression test.");
    add("tool", "", {
      Detail: "Read the update handler",
      Command: "cat core/agent.go",
      OutputPreview: "The handler replaces all fields.",
    });
    add(
      "message",
      "I changed the handler to apply only the fields supplied in the request. The new test switches models and checks that the timeout stays at **120 seconds**.",
    );
    if (state === "permission") {
      thread.status = "permission";
      thread.permissions = [
        add("permission", "Run tests", {
          PermissionID: "check",
          Category: "command",
          Detail: "go test ./core -run TestAgentPatch",
          Options: [
            {
              id: "yes",
              label: "Allow once",
              decision: "allow",
              scope: "once",
            },
            { id: "no", label: "Deny once", decision: "deny", scope: "once" },
          ],
        }),
      ];
    } else if (state === "canceled") {
      thread.reason = "cancelled";
      runs[0].status = "stopped";
    } else if (state === "failed") {
      thread.status = "failed";
      add("error", "", { Status: "failed", Detail: "model_not_found" });
    } else {
      add("tool", "", {
        Detail: "Run the regression test",
        Command: "go test ./core -run TestAgentPatch",
        Status: live ? "running" : "completed",
        OutputPreview: live ? "" : "ok   core   0.41s",
      });
      if (!live)
        add(
          "message",
          "The test passes. Changing the model now preserves the timeout and the other saved settings.",
        );
    }
  }
  return {
    agent,
    chats,
    runs,
    record,
    fork: false,
    timer: undefined as ReturnType<typeof setTimeout> | undefined,
  };
}

export function preview(state: State) {
  const source = createScenario("studio");
  const members = [
    member("developer", state),
    member("reviewer", "fresh"),
    member("docs-writer", "first"),
  ];
  const uploads = source.threadAttachments("A");
  const staged = new Map<string, string>();
  let interruptUpload = state === "uploadError";
  const listeners = new Set<() => void>();
  let revision = BigInt(1);
  function update() {
    revision++;
    listeners.forEach((fn) => fn());
  }
  type Member = (typeof members)[number];
  function finish(m: Member, reply?: string) {
    clearTimeout(m.timer);
    const chat = m.chats[0];
    const tool = chat.events.find(
      (e) => e.Kind === "tool" && e.Status === "running",
    );
    if (tool) {
      chat.add("result", "", {
        ItemID: tool.ItemID,
        Status: reply ? "completed" : "cancelled",
      });
    }
    if (reply) chat.add("message", reply);
    Object.assign(chat.thread, {
      request_id: undefined,
      run_id: undefined,
      permissions: undefined,
      reason: reply ? undefined : "cancelled",
      status: "ready",
      updated_at: new Date().toISOString(),
    });
    m.runs[0].status = reply ? "completed" : "stopped";
    update();
  }
  function send(
    m: Member,
    chat: Chat,
    text: string,
    client_request_id?: string,
  ) {
    if (!chat.thread.request_id) {
      const title =
        text
          .split(/^Attachments \(attachment_/m, 1)[0]
          .trim()
          .slice(0, 55) || "Review attachments";
      if (
        chat.thread.title &&
        (m.fork || m.agent.current_thread_id !== chat.thread.id)
      ) {
        chat = conversation(m.agent, title, m.fork ? [...chat.events] : []);
        m.chats.unshift(chat);
      }
      chat.thread.title ||= title;
      m.record(chat, m.fork ? "Fork" : "Manual", "running", "Just now");
      m.fork = false;
    }
    chat.add("user", text, { client_request_id });
    chat.thread.updated_at = new Date().toISOString();
    update();
    clearTimeout(m.timer);
    m.timer = setTimeout(
      () =>
        finish(
          m,
          "I checked the latest changes. All 18 tests passed, including the timeout regression.",
        ),
      5000,
    );
    return { client_request_id };
  }
  function findChat(id: string) {
    return members.flatMap((m) => m.chats).find((c) => c.thread.id === id);
  }
  function read(method: string, params: unknown) {
    const { id } = params as { id?: string };
    if (method === "core.agent.activity")
      return {
        revision,
        items: members.map(({ agent, runs }) => ({ agent, latest: runs[0] })),
      };
    if (method === "core.thread.get" && id) return findChat(id)?.thread;
    const { agent, name, after, before } = params as {
      agent?: string;
      name?: string;
      after?: string;
      before?: string;
    };
    const m = members.find((x) => x.agent.name === (agent ?? name));
    if (method === "core.thread.list" && m)
      return m.chats
        .slice(m.chats.findIndex((c) => c.thread.id === before) + 1)
        .map((c) => c.thread)
        .filter((t) => t.title);
    if (method === "core.iteration.list" && m)
      return m.runs.slice(m.runs.findIndex((r) => r.id === after) + 1);
    if (method === "core.iteration.get")
      return members.flatMap((m) => m.runs).find((run) => run.id === id);
    if (
      method === "core.iteration.logs" ||
      method === "core.iteration.output"
    ) {
      const owner = members.find((m) => m.runs.some((run) => run.id === id));
      const run = owner?.runs.find((run) => run.id === id);
      if (!run) return;
      const title = findChat(run.thread_id ?? "")?.thread.title;
      const text = [
        run.started_at + " · " + run.trigger,
        run.agent + " · " + run.cwd,
        title,
        run === owner?.runs[0] && run.status !== "failed"
          ? "go test ./core -run TestAgentPatch"
          : "",
        run.status === "failed"
          ? "Selected model unavailable."
          : run.status === "running"
            ? "Running…"
            : run.status === "stopped"
              ? "Stopped by user."
              : "Completed.",
      ]
        .filter(Boolean)
        .join("\n");
      return method === "core.iteration.output" ? { text } : text;
    }
  }
  const base = source.client("A");
  const client: RpcClient = {
    ...base,
    async watch<T>(...args: Parameters<typeof base.watch<T>>) {
      const [method, params, next] = args;
      if (!read(method, params)) return base.watch(...args);
      const publish = () => next(structuredClone(read(method, params)) as T);
      listeners.add(publish);
      publish();
      return async () => {
        listeners.delete(publish);
      };
    },
    async watchThread<T>(...args: Parameters<typeof base.watchThread<T>>) {
      const [{ id, after }, next] = args;
      const chat = findChat(id);
      if (!chat) return base.watchThread(...args);
      let cursor = Math.max(Number(after ?? 0), chat.events.length);
      const publish = () => {
        const events = chat.events.slice(cursor);
        cursor = chat.events.length;
        if (events.length)
          next({
            id,
            run_id: chat.thread.run_id ?? chat.thread.iteration_id ?? "",
            events,
            seq: BigInt(cursor),
            gap: false,
          } as T);
      };
      listeners.add(publish);
      publish();
      return async () => {
        listeners.delete(publish);
      };
    },
    async call<T>(...args: Parameters<typeof base.call<T>>) {
      const [method, params] = args;
      if (method === "core.thread.history-page") {
        const { id } = params as { id: string };
        const events =
          findChat(id)?.events ??
          (await base.call("core.thread.history", { id }, args[2]));
        return { events: structuredClone(events) } as T;
      }
      const snapshot = read(method, params);
      if (snapshot) return structuredClone(snapshot) as T;
      if (method === "core.image.list") return [image] as T;
      if (method === "core.image.inspect") return image as T;
      if (method === "core.agent.create") {
        const { name } = params as Agent;
        if (members.some((m) => m.agent.name === name))
          throw new RpcError(-32602, "Choose a different agent name.");
        const m = member(name, "first");
        Object.assign(m.agent, params);
        Object.assign(m.chats[0].thread, {
          model: m.agent.model,
          cwd: m.agent.cwd,
          harness: m.agent.harness,
          effort: m.agent.effort,
        });
        members.push(m);
        update();
        return m.agent as T;
      }
      if (method === "core.agent.update") {
        const m = members.find((m) => m.agent.name === (params as Agent).name)!;
        Object.assign(m.agent, params);
        Object.assign(m.chats[0].thread, {
          model: m.agent.model,
          effort: m.agent.effort,
        });
        if (m.agent.session_policy === "fresh")
          m.agent.current_thread_id = undefined;
        update();
        return m.agent as T;
      }
      const { id, text, client_request_id } = params as CoreThreadSendParams;
      for (const m of members) {
        const { name, prompt } = params as { name: string; prompt: string };
        if (m.agent.name === name) {
          if (method === "core.iteration.start") {
            if ((params as { new_thread?: boolean }).new_thread)
              m.agent.current_thread_id = undefined;
            send(m, m.chats[0], prompt || m.agent.prompt!);
            return m.runs[0] as T;
          }
          if (
            method === "core.agent.start" ||
            method === "core.agent.stop" ||
            method === "core.agent.session.reset"
          ) {
            m.agent.running = method === "core.agent.start";
            if (method === "core.agent.session.reset")
              Object.assign(m.agent, {
                current_thread_id: undefined,
                reset_required: false,
              });
            if (method === "core.agent.stop" && m.runs[0]?.status === "running")
              finish(m);
            else update();
            return {} as T;
          }
        }
        const chat = m.chats.find(
          (c) => c.thread.id === id || (c.thread.run_id === id && !!id),
        );
        if (!chat) continue;
        if (method === "core.thread.fork") {
          m.fork = true;
          send(m, chat, prompt);
          return m.chats[0].thread as T;
        }
        if (method === "core.thread.history") return [...chat.events] as T;
        if (method === "core.thread.send")
          return send(m, chat, text, client_request_id) as T;
        if (
          method === "core.iteration.cancel" ||
          method === "core.iteration.respond"
        ) {
          const choice = (params as { choice?: string }).choice;
          finish(
            m,
            choice === "yes"
              ? "The regression test passed."
              : choice
                ? "I skipped the test."
                : undefined,
          );
          return {} as T;
        }
      }
      return base.call<T>(...args);
    },
  };
  const model = createWorkspaces({
    ...source,
    apis: (id) => (id === "A" ? { core: "1.17.0" } : source.apis(id)),
    threadAttachments(serverId) {
      if (serverId !== "A") return source.threadAttachments(serverId);
      return {
        ...uploads,
        async upload(...args) {
          if (interruptUpload) {
            interruptUpload = false;
            throw new Error("Upload interrupted.");
          }
          const batch = await uploads.upload(...args);
          staged.set(batch.batch_id, args[0]);
          return batch;
        },
        async info(thread, ids) {
          // A first message can stage files before the demo assigns a thread ID.
          const batches = await Promise.all(
            ids.map((id) => uploads.info(staged.get(id) ?? thread, [id])),
          );
          return { batches: batches.flatMap((item) => item.batches) };
        },
      };
    },
    client: (id) => (id === "A" ? client : source.client(id)),
  });
  return {
    model,
    reset() {
      members.forEach((m) => clearTimeout(m.timer));
      listeners.clear();
      source.reset();
    },
  };
}
