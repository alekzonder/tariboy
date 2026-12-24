import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import type { RpcClient } from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import { useRpcClient, useStream } from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { Provider } from "./provider";
import { createRegistry } from "./registry";
import { createWorkspaces } from "./workspaces";

afterEach(cleanup);

test.each([true, false])(
  "shares stream, last observer leaves before ACK = %s",
  async (early) => {
    const ack = Promise.withResolvers<() => Promise<void>>();
    const stop = vi.fn(async () => {});
    const stream = vi.fn((_method, _params, _cursor, next) => {
      next({
        subscription_id: "s",
        generation: "r",
        seq: BigInt("9007199254740993"),
        events: [],
        gap: true,
      });
      return ack.promise;
    });
    const model = createWorkspaces({
      servers: [
        { id: "A", name: "test", mode: "local", url: "http://127.0.0.1:31001" },
      ],
      client: () => ({
        call: vi.fn(),
        watch: vi.fn(),
        watchThread: vi.fn(),
        stream,
        login: vi.fn(),
        close: vi.fn(),
      }),
    });
    const runtime = createRegistry();
    runtime.register(threads);
    const source = {
      method: "core.thread.watch",
      version,
      bind: (c: RpcClient) => createCoreClient(c).core.thread.watch,
    };
    function Row() {
      const rpc = useRpcClient("A");
      expect("login" in rpc || "close" in rpc).toBe(false);
      const { cursor, data } = useStream(
        source,
        { id: "t" },
        { serverId: "A" },
      );
      return <span>{data?.gap && String(cursor?.after)}</span>;
    }
    const view = (n: number) => (
      <Provider runtime={runtime} workspaces={model}>
        {n >= 1 && <Row />}
        {n >= 2 && <Row />}
      </Provider>
    );
    const { rerender } = render(view(2));
    await waitFor(() =>
      expect(screen.getAllByText("9007199254740993")).toHaveLength(2),
    );
    expect(stream).toHaveBeenCalledOnce();
    if (!early) await act(async () => ack.resolve(stop));
    rerender(view(1));
    expect(stop).not.toHaveBeenCalled();
    rerender(view(0));
    if (early) await act(async () => ack.resolve(stop));
    await waitFor(() => expect(stop).toHaveBeenCalledOnce());
  },
);

test("the same source resumes from the applied cursor after an offline interval", async () => {
  const pos = { generation: "g", after: BigInt("9007199254740993") };
  const stop = vi.fn(async () => {});
  const stream = vi.fn(async (_method, _params, _cursor, next) => {
    next({
      subscription_id: "s",
      generation: pos.generation,
      seq: pos.after,
      events: [],
      gap: true,
    });
    return stop;
  });
  const model = createWorkspaces({
    servers: [
      { id: "A", name: "test", mode: "local", url: "http://127.0.0.1:31001" },
    ],
    client: () => ({
      call: vi.fn(),
      watch: vi.fn(),
      watchThread: vi.fn(),
      stream,
    }),
  });
  const runtime = createRegistry();
  runtime.register(threads);
  const source = {
    method: "core.thread.watch",
    version,
    bind: (c: RpcClient) => createCoreClient(c).core.thread.watch,
  };
  function Row() {
    const state = useStream(source, { id: "t" }, { serverId: "A" });
    return <span>{state.status}</span>;
  }
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Row />
    </Provider>,
  );
  await screen.findByText("active");
  const state = model.connections.states;
  act(() =>
    state.setState({
      A: { ...state.getState().A, status: "offline", apis: {} },
    }),
  );
  await screen.findByText("error");
  await waitFor(() => expect(stop).toHaveBeenCalledOnce());
  await act(async () => model.reconnect("A"));
  await waitFor(() => expect(stream).toHaveBeenCalledTimes(2));
  expect(stream.mock.calls[1][2]).toEqual(pos);
  await act(async () => model.disconnect("A"));
  await act(async () => model.reconnect("A"));
  await waitFor(() => expect(stream).toHaveBeenCalledTimes(3));
  expect(stream.mock.calls[2][2]).toEqual({});
});
