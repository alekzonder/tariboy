import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import {
  ContextSlot,
  DataProvider,
  WorkspaceProvider,
  type DataHost,
  type Operation,
} from "@tariboy/ui-sdk";
import type { RpcClient } from "@tariboy/client";
import { AgentGoal } from "./agent-goal";

afterEach(cleanup);

function setup(serverId = "work") {
  const agent = "ben";
  const state = {
    online: true,
    revision: "a",
    stale: false,
    error: null as Error | null,
    pinned: "",
  };
  const call = vi.fn(async (_method: string, params: { key?: string }) => {
    state.pinned = params.key ?? "";
    return { agent, key: state.pinned, pinned: state.pinned };
  });
  const read = vi.fn(({ method }: { method: string }) => ({
    data:
      method === "tasks.items.goal"
        ? { agent, key: "OPS-8", pinned: state.pinned }
        : [
            {
              key: "OPS-8",
              title: "Check retry",
              status: "in_progress",
              assignee: agent,
            },
            {
              key: "OPS-9",
              title: "Follow up",
              status: "waiting",
              assignee: agent,
            },
          ],
    stale: state.stale,
    error: state.error,
  }));
  const host = {
    servers: () => [{ id: "work" }],
    connection: () => ({ status: state.online ? "connected" : "offline" }),
    useWatches: ({ method }: { method: string }) => {
      expect(method).toBe("tasks.items.revision");
      return [{ data: { revision: state.revision } }];
    },
    useRead: read,
    useMutation(op: Operation<unknown, unknown>, target: { serverId: string }) {
      expect(target.serverId).toBe("work");
      return { mutate: op.bind({ call } as unknown as RpcClient) };
    },
  } as unknown as DataHost;
  const view = () => (
    <WorkspaceProvider
      value={{
        workspace: { workspaceId: "demo", screen: "core.agent", params: {} },
        navigation: { href: () => "#", open: () => {} },
        slot: () => <AgentGoal />,
      }}
    >
      <DataProvider value={host}>
        <ContextSlot
          name="agent.settings.sections"
          value={{ serverId, agent }}
        />
      </DataProvider>
    </WorkspaceProvider>
  );
  const { rerender } = render(view());
  return { read, call, state, refresh: () => rerender(view()) };
}

const button = (name: string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });

test("only the chosen server's agent has a task goal and each write reloads it", async () => {
  const { read, call } = setup();
  expect(screen.getAllByRole("option")).toHaveLength(1);
  expect(read).toHaveBeenCalledWith(
    expect.objectContaining({ method: "tasks.items.list" }),
    { assignee: "ben", reload: 0 },
    { serverId: "work" },
  );
  fireEvent.click(button("Pin goal"));
  await screen.findByText(/Pinned goal/);
  expect(call.mock.calls[0][0]).toBe("tasks.items.pin");
  expect(call.mock.calls[0][1]).toEqual({ agent: "ben", key: "OPS-8" });
  fireEvent.click(button("Reset goal"));
  await screen.findByText(/Automatic selection/);
  expect(call.mock.calls[1][0]).toBe("tasks.items.reset");
  expect(call.mock.calls[1][1]).toEqual({ agent: "ben" });
  expect(read).toHaveBeenCalledWith(
    expect.objectContaining({ method: "tasks.items.goal" }),
    { agent: "ben", reload: 2 },
    { serverId: "work" },
  );
});

test("a server without Tasks never reads the goal from a different one", () => {
  const { read } = setup("other");
  expect(read).not.toHaveBeenCalled();
  expect(screen.queryByText("Task goal")).toBeNull();
});

test("stale data and disconnection block writes, retries only refresh data", async () => {
  const { call, state, refresh } = setup();
  state.stale = true;
  refresh();
  expect(button("Pin goal").disabled).toBe(true);
  state.stale = false;
  state.online = false;
  refresh();
  expect(button("Pin goal").disabled).toBe(true);
  state.online = true;
  refresh();
  const reply = Promise.withResolvers<never>();
  call.mockReturnValueOnce(reply.promise);
  fireEvent.click(button("Pin goal"));
  fireEvent.click(button("Pin goal"));
  reply.reject(Error("timeout"));
  await screen.findByRole("alert");
  expect(call).toHaveBeenCalledOnce();
  state.error = Error("read failed");
  refresh();
  state.error = null;
  fireEvent.click(button("Retry"));
  await waitFor(() => expect(button("Pin goal").disabled).toBe(false));
  expect(call).toHaveBeenCalledOnce();
});

test("a remote pin invalidates both goal and assigned rows once per revision", () => {
  const { state, refresh, read, call } = setup();
  state.pinned = "OPS-8";
  state.revision = "b";
  refresh();
  refresh();
  expect(screen.getByText(/Pinned goal/)).toBeTruthy();
  for (const method of ["tasks.items.list", "tasks.items.goal"]) {
    expect(read).toHaveBeenCalledWith(
      expect.objectContaining({ method }),
      expect.objectContaining({ reload: 1 }),
      { serverId: "work" },
    );
  }
  expect(call).not.toHaveBeenCalled();
});

test("reconnecting with the same revision still invalidates reads", () => {
  const { state, refresh, read } = setup();
  state.online = false;
  refresh();
  state.online = true;
  refresh();
  expect(read).toHaveBeenLastCalledWith(
    expect.objectContaining({ method: "tasks.items.list" }),
    { assignee: "ben", reload: 1 },
    { serverId: "work" },
  );
});
