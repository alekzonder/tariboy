import { renderHook, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { DataProvider, type DataHost } from "@tariboy/ui-sdk";
import { useThreadConversation } from "./source";

test.each(["1.13.0", "1.14.0"])(
  "loads a complete conversation on Core %s",
  async (core) => {
    const thread = {
      id: "t",
      run_id: "run",
      session_id: "s",
      history: "supported",
      status: "ready",
    };
    const event = {
      Kind: "message",
      Text: "first",
      ItemID: "a",
      Seq: BigInt(1),
    };
    const last = { ...event, Text: "last", ItemID: "b", Seq: BigInt(2) };
    const call = vi.fn(async (method: string, p: { cursor?: string }) => {
      switch (method) {
        case "core.thread.get":
          return thread;
        case "core.thread.history":
          return [event, last];
        case "core.thread.history-page":
          return p.cursor === "more"
            ? { events: [last] }
            : { events: [event], next: "more" };
        default:
          throw Error(method);
      }
    });
    const rpc = { call, watchThread: async () => async () => {} };
    const host = {
      rpc: () => rpc,
      connection: () => ({
        status: "connected",
        profileId: "p",
        apis: { core },
      }),
    } as unknown as DataHost;
    const { result, unmount } = renderHook(
      () => useThreadConversation("A", "p", "t", undefined, false, false),
      {
        wrapper: ({ children }) => (
          <DataProvider value={host}>{children}</DataProvider>
        ),
      },
    );
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
      "first",
      "last",
    ]);
    expect(
      call.mock.calls
        .filter(([m]) => m === "core.thread.history-page")
        .map(([, p]) => p),
    ).toEqual(
      core === "1.14.0"
        ? [
            { id: "t", run_id: "run" },
            { id: "t", run_id: "run", cursor: "more" },
          ]
        : [],
    );
    unmount();
  },
);
