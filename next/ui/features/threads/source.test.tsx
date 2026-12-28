import { fireEvent, render, renderHook, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { DataProvider, type DataHost } from "@tariboy/ui-sdk";
import { ConversationView } from "./conversation";
import { useThreadConversation } from "./source";

test.each(["1.13.0", "1.14.0"])(
  "loads history on demand on Core %s",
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
            ? { events: [event] }
            : { events: [last], next: "more" };
        default:
          throw Error(method);
      }
    });
    const rpc = { call, watchThread: async () => async () => {} };
    let connecting = true;
    const host = {
      rpc: () => rpc,
      connection: () => ({
        status: "connected",
        profileId: "p",
        apis: connecting ? undefined : { core },
      }),
    } as unknown as DataHost;
    const { result, unmount, rerender } = renderHook(
      () => useThreadConversation("A", "p", "t", undefined, connecting, false),
      {
        wrapper: ({ children }) => (
          <DataProvider value={host}>{children}</DataProvider>
        ),
      },
    );
    connecting = false;
    rerender();
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    if (core === "1.14.0") {
      expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
        "last",
      ]);
      const panel = () => (
        <ConversationView
          model={result.current}
          thread={result.current.thread!}
          server="A"
          draft=""
          setDraft={() => {}}
          cancel={() => {}}
          readOnly="Archived"
        />
      );
      const view = render(panel());
      const feed = view.getByRole("region", { name: "Conversation" });
      expect(
        view.getByRole("button", { name: "Load older messages" }),
      ).toBeTruthy();
      Object.defineProperties(feed, {
        scrollHeight: { value: 700 },
        clientHeight: { value: 300 },
      });
      const lastRow =
        view.getByRole("heading").parentElement!.lastElementChild!;
      vi.spyOn(lastRow, "getBoundingClientRect").mockImplementation(
        () =>
          new DOMRect(
            0,
            (feed.querySelector("button") ? 40 : 190) - feed.scrollTop,
            400,
            660,
          ),
      );
      fireEvent.scroll(feed);
      feed.scrollTop = 100;
      fireEvent.scroll(feed);
      expect(call).toHaveBeenCalledTimes(2);
      feed.scrollTop = 50;
      fireEvent.scroll(feed);
      await waitFor(() => expect(result.current.ids).toHaveLength(2));
      view.rerender(panel());
      expect(feed.scrollTop).toBe(200);
      view.unmount();
    }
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
