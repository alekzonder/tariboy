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
        case "core.thread.get":
          return state.thread;
        case "core.harness.inspect":
          return { Steering: "supported" };
        default:
          throw Error(method);
      }
    },
  );
  const state = { profileId: "p1", thread, fresh: thread, scope: "iteration" };
  const rpc = {
    watchThread: vi.fn(async () => async () => {}),
    call: vi.fn(
      async (method: string, params: { client_request_id?: string }) => {
        if (method === "core.thread.get") return state.fresh;
        if (method === "core.thread.history")
          return [{ ...event, Text: "live conversation" }];
        if (method === "core.thread.send")
          return { client_request_id: params.client_request_id };
        throw Error(method);
      },
    ),
  };
  const host = {
    servers: () => [{ id: "A", name: "Studio A" }],
    connection: () => ({ status: "connected", profileId: state.profileId }),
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
test("history stays on the inspected wake", async () => {
  const app = setup({ agent, latest: iteration("42") });
  click(/Iteration #42/);
  click("Older iterations");
  click(/#41/);
  expect(screen.getByText("reply 41")).toBeTruthy();
  expect(screen.getByText(/History scope · iteration/)).toBeTruthy();
  expect(screen.queryByText("Allow once")).toBeNull();
  app.row.value = { agent, latest: iteration("43") };
  app.update();
  const selected = screen
    .getByRole("button", { name: /Iteration #/ })
    .textContent?.split("#")
    .at(-1);
  expect(selected).toBe("41");
  expect(screen.queryByLabelText("Message")).toBeNull();
  expect(screen.getByText("reply 41")).toBeTruthy();
  app.reopen();
  expect(
    await screen.findByRole("button", { name: /Iteration #43/ }),
  ).toBeTruthy();
});
test("lost start is never replayed", async () => {
  const { start, update } = setup();
  start.mockRejectedValueOnce(Error("Connection closed"));
  draft("check release");
  click("Run now");
  await screen.findByRole("dialog", { name: "History" });
  update();
  expect(start).toHaveBeenCalledTimes(1);
  expect(start).toHaveBeenCalledWith({
    name: "developer",
    prompt: "check release",
  });
  expect(screen.getByText(/Delivery status unknown/)).toBeTruthy();
});
test("isolates drafts and targets the saved persistent thread", async () => {
  const app = setup({ agent: { ...agent, current_thread_id: "bound" } });
  draft("private");
  app.state.profileId = "another";
  app.update();
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  draft("public");
  click("Run now");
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
  click("Run now");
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
  app.row.value = { ...running, agent: bound };
  app.update();
  await screen.findByText("live conversation");
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  draft("steer");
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
  click("Cancel iteration");
  expect(app.writes).toHaveBeenCalledWith("core.iteration.cancel", {
    id: "42",
  });
});

test.each(["Reset session", "Auto on"])(
  "dismisses the %s confirmation on a new target",
  (button) => {
    const app = setup({
      agent: { ...agent, current_thread_id: "old", running: true },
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
  click("Run now");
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
  await screen.findByRole("dialog", { name: "History" });
  app.update();
  expect(app.writes).toHaveBeenCalledTimes(1);
  expect(app.writes).toHaveBeenCalledWith("core.iteration.respond", {
    id: "42",
    permission: "p",
    choice: "yes",
  });
});
test("session-wide history cannot substitute another persistent turn", () => {
  const app = setup({ agent, latest: iteration("42") });
  app.state.scope = "session";
  click(/Iteration #42/);
  click("Older iterations");
  click(/#41/);
  expect(screen.getByText("History scope · session")).toBeTruthy();
  expect(screen.getByText("log 41")).toBeTruthy();
  expect(screen.queryByText("reply 41")).toBeNull();
  click("Return to latest iteration");
  expect(screen.getByText("reply 42")).toBeTruthy();
});
test("Claude can approve but cannot steer", async () => {
  const app = setup(running);
  app.state.thread = {
    ...thread,
    harness: "claude",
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
  app.state.thread = { ...thread, harness: "opencode", request_id: undefined };
  app.row.value = { ...running, agent: { ...agent, harness: "opencode" } };
  app.update();
  await screen.findByText(/Waiting for an iteration/);
  await waitFor(() => expect(app.rpc.watchThread).toHaveBeenCalled());
  expect(
    app.rpc.call.mock.calls.some(([m]) => m === "core.thread.history"),
  ).toBe(false);
});
test("automatic runs use agent operations and stop warns about the active iteration", async () => {
  const app = setup();
  click("Manual");
  click("Enable automatic runs");
  await waitFor(() =>
    expect(app.writes).toHaveBeenCalledWith("core.agent.start", {
      name: "developer",
    }),
  );
  app.row.value = { ...running, agent: { ...agent, running: true } };
  app.update();
  click("Auto on");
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
  expect(screen.queryByRole("button", { name: "Run now" })).toBeNull();
  app.row.value = {
    agent: { ...agent, saved_session, session_policy: "fresh" },
  };
  app.update();
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Run now" }).disabled,
  ).toBe(false);
});
