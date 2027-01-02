import { useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import {
  WorkspaceProvider,
  DataProvider,
  type DataHost,
} from "@tariboy/ui-sdk";
import type {
  CoreThreadGetResult,
  SchemaCoreThreadEvent,
} from "@tariboy/core-client";
import { AgentConversation } from "./conversation";
import type { AgentRow } from "./activity";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(cleanup);

const agent = {
  name: "developer",
  image: "team",
  digest: "digest",
  running: false,
  harness: "codex",
  execution_mode: "session",
  session_policy: "persistent",
};
function iteration(id: string) {
  return {
    id,
    agent: agent.name,
    status: "completed",
    started_at: "now",
    exit_code: 0,
    digest: "digest",
    trigger: "manual",
    execution_mode: "session",
    thread_id: "same",
  };
}
const event: SchemaCoreThreadEvent = {
  Kind: "message",
  SessionID: "session",
  RequestID: "turn",
  Seq: BigInt(1),
  Text: "",
  ItemID: "a",
  Choices: null,
  PermissionID: "",
  Status: "",
};
const permission = {
  ...event,
  Kind: "permission",
  PermissionID: "p",
  Options: [
    { id: "yes", label: "Allow once", decision: "allow", scope: "once" },
  ],
};
const thread: CoreThreadGetResult = {
  id: "same",
  title: "Latest",
  run_id: "42",
  request_id: "current",
  agent: agent.name,
  status: "running",
  session_id: "session",
  created_at: "",
  updated_at: "",
  cwd: "/repo",
  harness: "codex",
  history: "supported",
  steering: "supported",
  can_fork: true,
  resume: "supported",
};
function setup(value: AgentRow["value"] = { agent }) {
  const row: AgentRow = { serverId: "A", stale: false, value };
  const start = vi.fn<
    (params: unknown) => Promise<ReturnType<typeof iteration>>
  >(async () => iteration("43"));
  const writes = vi.fn();
  const reads = vi.fn(
    (method: string, params: { id: string; after?: string }) => {
      switch (method) {
        case "core.iteration.list":
          return params.after
            ? [iteration("41")]
            : [row.value.latest].filter(Boolean);
        case "core.iteration.get":
          return iteration(params.id);
        case "core.iteration.logs":
          return "log " + params.id;
        case "core.iteration.history":
          return {
            scope: state.scope,
            events: [{ ...event, Text: "reply " + params.id }, permission],
          };
        case "core.thread.list":
          return [
            state.thread,
            {
              ...thread,
              id: "older",
              title: "Earlier work",
              run_id: undefined,
              request_id: undefined,
            },
          ];
        case "core.thread.get":
          return params.id === "older"
            ? {
                ...thread,
                id: "older",
                title: "Earlier work",
                run_id: undefined,
                request_id: undefined,
              }
            : state.thread;
        case "core.harness.inspect":
          return { Steering: "supported" };
        default:
          throw Error(method);
      }
    },
  );
  const idle = {
    ...thread,
    id: value.latest?.thread_id ?? value.agent.current_thread_id ?? thread.id,
    status: "completed",
    run_id: undefined,
    request_id: undefined,
  };
  const state = {
    profileId: "p1",
    apiVersion: "1.16.0",
    thread: (value.latest?.status === "running"
      ? thread
      : idle) as CoreThreadGetResult,
    fresh: thread,
    scope: "iteration",
  };
  const rpc = {
    watchThread: vi.fn(async () => async () => {}),
    call: vi.fn(
      async (method: string, params: { client_request_id?: string }) => {
        if (method === "core.thread.get") return state.fresh;
        if (method === "core.thread.history-page")
          return { events: [{ ...event, Text: "live conversation" }] };
        if (method === "core.thread.send")
          return { client_request_id: params.client_request_id };
        throw Error(method);
      },
    ),
  };
  const upload = vi.fn(async () => ({ batch_id: "batch", suffix: "attached" }));
  const host = {
    threadAttachments: () => ({ upload }),
    servers: () => [{ id: "A", name: "Studio A" }],
    connection: () => ({
      status: "connected",
      profileId: state.profileId,
      apis: { core: state.apiVersion },
    }),
    rpc: () => rpc,
    useRead: (
      { method }: { method: string },
      params: { id: string },
      target: { serverId: string },
    ) => ({ data: target.serverId ? reads(method, params) : undefined }),
    useWatches: (
      { method }: { method: string },
      params: { id: string },
      ids: string[],
    ) => ids.map((id) => ({ data: id ? reads(method, params) : undefined })),
    useMutation: ({ method }: { method: string }) => ({
      mutate: async (params: unknown) => {
        await writes(method, params);
        if (method === "core.iteration.start") return start(params);
      },
    }),
    usePreference: (_owner: string, key: string, initial: string) => {
      const [saved, save] = useState<Record<string, string>>({});
      return [
        saved[key] ?? initial,
        (value: string | ((text: string) => string)) =>
          save((prev) => ({
            ...prev,
            [key]:
              typeof value === "function" ? value(prev[key] ?? initial) : value,
          })),
      ];
    },
  } as unknown as DataHost;
  const view = () => (
    <WorkspaceProvider
      value={{
        workspace: { screen: "core.agent", params: {}, workspaceId: "demo" },
        navigation: { open: vi.fn(), href: () => "#" },
        slot: () => null,
      }}
    >
      <DataProvider value={host}>
        <AgentConversation row={{ ...row }} />
      </DataProvider>
    </WorkspaceProvider>
  );
  const app = render(view());
  return {
    row,
    upload,
    start,
    writes,
    reads,
    rpc,
    state,
    update: () => app.rerender(view()),
    reopen: () => {
      app.unmount();
      render(view());
    },
  };
}
function click(name: string | RegExp) {
  fireEvent.click(screen.getByRole("button", { name }));
}
function draft(text: string) {
  fireEvent.change(screen.getByLabelText("Message"), {
    target: { value: text },
  });
}
test("opens the last thread and keeps a previous conversation selected until return", async () => {
  const app = setup({ agent, latest: iteration("42") });
  await screen.findByText("live conversation");
  click(/Threads: Latest/);
  click(/Earlier work/);
  expect(screen.getByText("Previous thread")).toBeTruthy();
  app.row.value = { agent, latest: iteration("43") };
  app.update();
  expect(
    screen.getByRole("button", { name: /Threads: Earlier work/ }),
  ).toBeTruthy();
  expect(screen.queryByLabelText("Message")).toBeNull();
  click("View latest thread");
  expect(screen.getByRole("button", { name: /Threads: Latest/ })).toBeTruthy();
  expect(app.writes).not.toHaveBeenCalled();
});
test("first task has the shared composer without loading a nonexistent thread", () => {
  const app = setup();
  expect(screen.getByPlaceholderText("Send your first message")).toBeTruthy();
  expect(app.rpc.watchThread).not.toHaveBeenCalled();
  click("Run saved instructions");
  expect(app.writes).toHaveBeenCalledWith("core.iteration.start", {
    name: agent.name,
    prompt: "",
  });
});
test("a session without fork support offers no branch action", async () => {
  const app = setup({
    agent: { ...agent, session_policy: "fresh" },
    latest: iteration("42"),
  });
  app.state.thread = {
    ...thread,
    run_id: undefined,
    request_id: undefined,
    can_fork: false,
  };
  app.update();
  await screen.findByText("live conversation");
  expect(screen.queryByText("Branch from here")).toBeNull();
});

test("continue from here forks the selected thread without starting a second run", async () => {
  const app = setup({ agent, latest: iteration("42") });
  click(/Threads: Latest/);
  click(/Earlier work/);
  click("Branch from here");
  draft("fix this");
  click("Send");
  await waitFor(() =>
    expect(app.writes).toHaveBeenCalledWith("core.thread.fork", {
      id: "older",
      prompt: "fix this",
    }),
  );
  expect(app.start).not.toHaveBeenCalled();
});
test("lost start is never replayed", async () => {
  const { start, update } = setup();
  start.mockRejectedValueOnce(Error("Connection closed"));
  draft("check release");
  click("Send");
  await screen.findByRole("button", { name: "Runs", pressed: true });
  update();
  expect(start).toHaveBeenCalledTimes(1);
  expect(start).toHaveBeenCalledWith({
    name: "developer",
    prompt: "check release",
  });
  expect(screen.getByText(/Delivery unconfirmed/)).toBeTruthy();
});
test("isolates drafts and targets the saved persistent thread", async () => {
  const app = setup({ agent: { ...agent, current_thread_id: "bound" } });
  draft("private");
  app.state.profileId = "another";
  app.update();
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  draft("public");
  click("Send");
  await waitFor(() =>
    expect(app.start).toHaveBeenCalledWith({
      name: "developer",
      prompt: "public",
      expected_thread_id: "bound",
    }),
  );
});
test("reset requires explicit confirmation", () => {
  const app = setup({
    agent: { ...agent, reset_required: true, current_thread_id: "old" },
  });
  click("Reset session");
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText(/disable automatic runs/i)).toBeTruthy();
  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  expect(app.writes).not.toHaveBeenCalled();
});
const running = { agent, latest: { ...iteration("42"), status: "running" } };
test("reset keeps the previous thread draft out of the next start", async () => {
  const latest = iteration("42");
  const app = setup({ agent: { ...agent, current_thread_id: "same" }, latest });
  draft("private");
  app.row.value = { agent, latest };
  app.update();
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  fireEvent.click(screen.getByText("Run with saved instructions"));
  await waitFor(() =>
    expect(app.start).toHaveBeenCalledWith({ name: "developer", prompt: "" }),
  );
});
test("steering uses the live draft and a failed fork restores the bound draft", async () => {
  const bound = { ...agent, current_thread_id: "bound" };
  const app = setup({
    agent: bound,
    latest: { ...iteration("41"), thread_id: "bound" },
  });
  draft("next run");
  app.state.thread = thread;
  app.row.value = { ...running, agent: bound };
  app.update();
  await screen.findByText("live conversation");
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  draft("steer");
  app.state.thread = {
    ...thread,
    status: "failed",
    run_id: undefined,
    request_id: undefined,
  };
  app.row.value = {
    agent: bound,
    latest: { ...iteration("42"), status: "failed" },
  };
  app.update();
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe(
    "next run",
  );
});
test("does not answer stale permissions", async () => {
  const app = setup(running);
  app.state.thread = { ...thread, permissions: [permission] };
  app.state.fresh = { ...app.state.thread, run_id: "43" };
  app.update();
  await screen.findByText("live conversation");
  click(/Allow once/);
  await waitFor(() =>
    expect(app.rpc.call.mock.calls.some(([m]) => m === "core.thread.get")).toBe(
      true,
    ),
  );
  expect(app.writes).not.toHaveBeenCalled();
});
test("steering uses the live identifiers and cancellation targets only this iteration", async () => {
  const app = setup(running);
  await screen.findByText("live conversation");
  draft("continue");
  click("Send");
  await waitFor(() =>
    expect(
      app.rpc.call.mock.calls.find(([m]) => m === "core.thread.send")?.[1],
    ).toMatchObject({
      id: "same",
      run_id: "42",
      request_id: "current",
      text: "continue",
    }),
  );
  click("Cancel turn");
  expect(app.writes).toHaveBeenCalledWith("core.iteration.cancel", {
    id: "42",
  });
});

test.each(["Reset session", /Automatic runs:/])(
  "dismisses the %s confirmation on a new target",
  (button) => {
    const app = setup({
      agent: {
        ...agent,
        current_thread_id: "old",
        running: true,
        reset_required: true,
      },
      latest: iteration("42"),
    });
    click(button);
    expect(screen.getByRole("dialog")).toBeTruthy();
    app.row.value = { ...app.row.value, latest: iteration("43") };
    app.update();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(app.writes).not.toHaveBeenCalled();
  },
);
test("a delayed start preserves the new draft", async () => {
  const app = setup();
  const late = Promise.withResolvers<ReturnType<typeof iteration>>();
  app.start.mockReturnValueOnce(late.promise);
  draft("launch");
  click("Send");
  await waitFor(() => expect(app.start).toHaveBeenCalledTimes(1));
  app.row.value = { agent, latest: iteration("43") };
  app.update();
  draft("new draft");
  await act(async () => late.resolve(iteration("43")));
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe(
    "new draft",
  );
});
async function answerDuringWatchUpdate(next: CoreThreadGetResult) {
  const app = setup(running);
  const late = Promise.withResolvers<CoreThreadGetResult>();
  app.state.fresh = app.state.thread = { ...thread, permissions: [permission] };
  app.update();
  await screen.findByText("live conversation");
  app.rpc.call.mockReturnValueOnce(late.promise);
  click(/Allow once/);
  app.state.thread = next;
  app.update();
  await act(async () => late.resolve(app.state.fresh));
  return app.writes;
}
test("an equivalent watch update during revalidation sends the permission once", async () => {
  const writes = await answerDuringWatchUpdate(
    structuredClone({ ...thread, permissions: [permission] }),
  );
  expect(writes).toHaveBeenCalledTimes(1);
  expect(writes).toHaveBeenCalledWith("core.iteration.respond", {
    id: "42",
    permission: "p",
    choice: "yes",
  });
});
test.each<[string, CoreThreadGetResult]>([
  ["permission", thread],
  ["choice", { ...thread, permissions: [{ ...permission, Options: [] }] }],
  ["request", { ...thread, permissions: [permission], request_id: "new" }],
  ["run", { ...thread, permissions: [permission], run_id: "43" }],
])("a %s retired during revalidation cannot be sent", async (_, next) => {
  const writes = await answerDuringWatchUpdate(next);
  expect(writes).not.toHaveBeenCalled();
});
test("an unconfirmed permission is never replayed", async () => {
  const app = setup(running);
  app.state.fresh = app.state.thread = { ...thread, permissions: [permission] };
  app.update();
  await screen.findByText("live conversation");
  app.writes.mockRejectedValueOnce(Error("Connection closed"));
  click(/Allow once/);
  await screen.findByRole("button", { name: "Runs", pressed: true });
  app.update();
  expect(app.writes).toHaveBeenCalledTimes(1);
  expect(app.writes).toHaveBeenCalledWith("core.iteration.respond", {
    id: "42",
    permission: "p",
    choice: "yes",
  });
});
test("viewing run logs leaves the full thread in place", async () => {
  const app = setup({ agent, latest: iteration("42") });
  await screen.findByText("live conversation");
  fireEvent.click(screen.getByText("Run history"));
  click(/#42/);
  fireEvent.click(
    within(screen.getByRole("complementary", { name: "History" })).getByText(
      "View logs",
    ),
  );
  expect(screen.getByText("log 42")).toBeTruthy();
  expect(screen.getByText("live conversation")).toBeTruthy();
  expect(
    app.reads.mock.calls.some(([m]) => m === "core.iteration.history"),
  ).toBe(false);
});
test("an unsupported steering flag disables live input regardless of harness", async () => {
  const app = setup(running);
  app.state.thread = { ...thread, steering: "unsupported" };
  app.update();
  await screen.findByText("live conversation");
  expect(screen.queryByRole("textbox")).toBeNull();
});

test("Claude can approve but cannot steer", async () => {
  const app = setup(running);
  app.state.thread = {
    ...thread,
    harness: "claude",
    steering: "unsupported",
    permissions: [permission],
  };
  app.update();
  await screen.findByText("live conversation");
  expect(screen.getByText(/Claude Code can accept/)).toBeTruthy();
  expect(screen.getByText("Allow once")).toBeTruthy();
  expect(screen.queryByRole("textbox")).toBeNull();
});

test("live OpenCode output never waits for exclusive history while the turn opens", async () => {
  const app = setup();
  app.state.thread = {
    ...thread,
    harness: "opencode",
    history_action: "wait",
    steering: "unknown",
    request_id: undefined,
  };
  app.row.value = { ...running, agent: { ...agent, harness: "opencode" } };
  app.update();
  await screen.findByText(/Waiting for an iteration/);
  await waitFor(() => expect(app.rpc.watchThread).toHaveBeenCalled());
  expect(
    app.rpc.call.mock.calls.some(([m]) => m.startsWith("core.thread.history")),
  ).toBe(false);
});
test("automatic runs use agent operations and stop warns about the active iteration", async () => {
  const app = setup();
  click(/Automatic runs:/);
  click("Enable automatic runs");
  await waitFor(() =>
    expect(app.writes).toHaveBeenCalledWith("core.agent.start", {
      name: "developer",
    }),
  );
  app.row.value = { ...running, agent: { ...agent, running: true } };
  app.update();
  click(/Automatic runs:/);
  click("Cancel iteration and disable automatic runs");
  await waitFor(() =>
    expect(app.writes).toHaveBeenCalledWith("core.agent.stop", {
      name: "developer",
    }),
  );
});
test("a confirmed reset is separate from changing automatic runs", async () => {
  const app = setup({
    agent: { ...agent, current_thread_id: "old", reset_required: true },
  });
  click("Reset session");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Reset session",
    }),
  );
  expect(app.writes).toHaveBeenCalledTimes(1);
  expect(app.writes).toHaveBeenCalledWith("core.agent.session.reset", {
    name: "developer",
  });
});
test("an incompatible saved session blocks persistent runs only", () => {
  const saved_session = {
    id: "old",
    digest: "digest",
    harness: "claude",
    cwd: "/repo",
  };
  const app = setup({ agent: { ...agent, saved_session } });
  expect(screen.getByText("Reset")).toBeTruthy();
  expect(screen.getByText(/Restore the saved settings/)).toBeTruthy();
  expect(
    screen.queryByRole("button", { name: "Run saved instructions" }),
  ).toBeNull();
  app.row.value = {
    agent: { ...agent, saved_session, session_policy: "fresh" },
  };
  app.update();
  expect(
    screen.getByRole<HTMLButtonElement>("button", {
      name: "Run saved instructions",
    }).disabled,
  ).toBe(false);
});

test.each(["Start new thread", "Branch from here"])(
  "Fresh protects the live draft until %s is chosen",
  async (destination) => {
    const fresh = { ...agent, session_policy: "fresh" };
    const app = setup({ ...running, agent: fresh });
    await screen.findByText("live conversation");
    draft("carry this draft");
    app.state.thread = {
      ...thread,
      status: "ready",
      request_id: undefined,
      run_id: undefined,
    };
    app.row.value = { agent: fresh, latest: iteration("42") };
    app.update();
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Send" }).disabled,
    ).toBe(true);
    fireEvent.keyDown(screen.getByLabelText("Message"), { key: "Enter" });
    click(destination);
    expect(app.writes).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(
      screen.getByDisplayValue("carry this draft"),
    );
    click("Send");
    await waitFor(() => expect(app.writes).toHaveBeenCalledTimes(1));
    if (destination === "Branch from here")
      expect(app.writes).toHaveBeenCalledWith("core.thread.fork", {
        id: "same",
        prompt: "carry this draft",
      });
    else
      expect(app.start).toHaveBeenCalledWith({
        name: agent.name,
        prompt: "carry this draft",
      });
  },
);

test("starting without context from history does not continue a bound conversation", async () => {
  const app = setup({
    agent: { ...agent, current_thread_id: "same" },
    latest: iteration("42"),
  });
  click(/Threads: Latest/);
  click(/Earlier work/);
  expect(screen.queryByRole("button", { name: "Start new thread" })).toBeNull();
  app.state.apiVersion = "1.17.0";
  app.update();
  click("Start new thread");
  draft("start separately");
  click("Send");
  await waitFor(() =>
    expect(app.start).toHaveBeenCalledWith({
      name: "developer",
      prompt: "start separately",
      expected_thread_id: "same",
      new_thread: true,
    }),
  );
});

test("a stale connection allows editing without sending", async () => {
  const app = setup(running);
  await screen.findByText("live conversation");
  app.row.stale = true;
  app.update();
  draft("hold for later");
  click("Send");
  expect(app.writes).not.toHaveBeenCalled();
  expect(app.rpc.call.mock.calls.some(([m]) => m === "core.thread.send")).toBe(
    false,
  );
  app.row.stale = false;
  app.update();
  expect(screen.getByDisplayValue("hold for later")).toBeTruthy();
});
test("closing automatic runs returns focus to the trigger", () => {
  setup();
  const trigger = screen.getByRole("button", { name: /^Automatic runs:/ });
  fireEvent.click(trigger);
  const close = screen.getByText("Close");
  close.focus();
  fireEvent.click(close);
  expect(document.activeElement).toBe(trigger);
});

test("a modern server starts the first task without implicitly resuming a concurrent session", async () => {
  const app = setup();
  app.state.apiVersion = "1.17.0";
  app.update();
  draft("start this");
  click("Send");
  await waitFor(() =>
    expect(app.start).toHaveBeenCalledWith({
      name: agent.name,
      prompt: "start this",
      new_thread: true,
    }),
  );
});

test.each(["exec", "tmux"])(
  "%s launches without session options on a modern server",
  async (execution_mode) => {
    const app = setup({
      agent: { ...agent, execution_mode, session_policy: "fresh" },
    });
    app.state.apiVersion = "1.17.0";
    app.update();
    draft("run task");
    click("Send");
    await waitFor(() =>
      expect(app.start).toHaveBeenCalledWith({
        name: agent.name,
        prompt: "run task",
      }),
    );
  },
);

test("a delayed start does not dismiss a newly selected conversation", async () => {
  const app = setup({ agent, latest: iteration("42") });
  const late = Promise.withResolvers<ReturnType<typeof iteration>>();
  app.start.mockReturnValueOnce(late.promise);
  draft("launch");
  click("Send");
  await waitFor(() => expect(app.start).toHaveBeenCalledTimes(1));
  click(/Threads: Latest/);
  click(/Earlier work/);
  await act(async () => late.resolve(iteration("43")));
  expect(screen.getByText("Previous thread")).toBeTruthy();
});

test("an upload failure preserves the draft and files for an explicit retry", async () => {
  const app = setup();
  app.state.apiVersion = "1.17.0";
  app.upload.mockRejectedValueOnce(Error("Upload interrupted."));
  app.update();
  draft("review this");
  const file = new File(["text"], "notes.txt", { type: "text/plain" });
  fireEvent.change(document.querySelector('input[type="file"]')!, {
    target: { files: [file] },
  });
  click("Send");
  await screen.findByText("Upload interrupted.");
  expect(screen.getByDisplayValue("review this")).toBeTruthy();
  expect(app.start).not.toHaveBeenCalled();
  click("Retry upload and send");
  await waitFor(() => expect(app.start).toHaveBeenCalledTimes(1));
  expect(app.upload).toHaveBeenCalledTimes(2);
  expect(app.upload).toHaveBeenLastCalledWith(
    "agent/developer",
    "",
    [file],
    expect.any(AbortSignal),
  );
  expect(app.start).toHaveBeenCalledWith({
    name: agent.name,
    new_thread: true,
    prompt: "review this\n\nattached",
    attachment_batch_id: "batch",
  });
});
