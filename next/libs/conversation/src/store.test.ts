import { act, renderHook, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import type {
  CoreThreadGetResult,
  SchemaCoreThreadEvent,
} from "@tariboy/core-client";
import { useConversation, type ConversationSource } from "./index.ts";

const ref = { serverId: "a", profileId: "p", id: "42" };
const thread: CoreThreadGetResult = {
  id: ref.id,
  harness: "codex",
  status: "generating",
  run_id: "run",
  session_id: "session",
  request_id: "request",
  cwd: "/test",
  history: "supported",
  resume: "supported",
  created_at: "",
  updated_at: "",
};

function event(kind: string, text: string, seq: number): SchemaCoreThreadEvent {
  return {
    Kind: kind,
    Text: text,
    Seq: BigInt(seq),
    SessionID: "session",
    RequestID: "request",
    ItemID: "",
    PermissionID: "",
    Choices: null,
    Status: "",
  };
}

function setup() {
  const ack = Promise.withResolvers<() => Promise<void>>();
  const history = Promise.withResolvers<SchemaCoreThreadEvent[]>();
  const unsubscribe = vi.fn(async () => {});
  let receive: Parameters<ConversationSource["watchEvents"]>[1];
  const source = {
    watchEvents: vi.fn<ConversationSource["watchEvents"]>((_, next) => {
      receive = next;
      return ack.promise;
    }),
    get: vi.fn(async () => thread),
    history: vi.fn(() => history.promise),
    send: vi.fn<ConversationSource["send"]>(async () => ({})),
    cancel: vi.fn(async () => ({})),
  };
  const emit = (...events: SchemaCoreThreadEvent[]) =>
    act(() =>
      receive({
        id: ref.id,
        run_id: "run",
        seq: events.at(-1)!.Seq,
        events,
        gap: false,
      }),
    );
  return { source, ack, history, unsubscribe, emit };
}

test("eventBeforeAck", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const first = renderHook(() => useConversation(ref, source));
  const second = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  expect(source.get).not.toHaveBeenCalled();
  emit(event("delta", "live", 1));
  first.unmount();
  await act(async () => ack.resolve(unsubscribe));
  expect(source.history).toHaveBeenCalledWith({ id: "42", run_id: "run" });
  emit(event("delta", " reply", 2));
  await act(async () =>
    history.resolve([event("user", "same", 1), event("user", "same", 2)]),
  );
  await waitFor(() => {
    const { ids, items, activeTurn } = second.result.current;
    expect(ids.map((id) => items.get(id)?.Text)).toEqual([
      "same",
      "same",
      "live reply",
    ]);
    expect(activeTurn).toEqual({
      id: "42",
      run_id: "run",
      request_id: "request",
    });
  });
  expect(unsubscribe).not.toHaveBeenCalled();
  second.unmount();
  await waitFor(() => expect(unsubscribe).toHaveBeenCalledTimes(1));
});

test("both observers leave before the ACK", async () => {
  const { source, ack, unsubscribe } = setup();
  const first = renderHook(() => useConversation(ref, source));
  const second = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  first.unmount();
  second.unmount();
  ack.resolve(unsubscribe);
  await waitFor(() => expect(unsubscribe).toHaveBeenCalledTimes(1));
  expect(source.get).not.toHaveBeenCalled();
  expect(source.cancel).not.toHaveBeenCalled();
});

test("the first run after a new session is readable", async () => {
  const { source, ack, unsubscribe, emit } = setup();
  source.get.mockResolvedValue({
    ...thread,
    status: "new",
    session_id: undefined,
    run_id: undefined,
    request_id: undefined,
  });
  const observer = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  const [, onBatch, onError] = source.watchEvents.mock.calls[0];
  act(() =>
    onBatch({
      id: ref.id,
      run_id: "",
      seq: BigInt(0),
      gap: false,
      events: null,
    }),
  );
  await act(async () => ack.resolve(unsubscribe));
  act(() => onError(Object.assign(new Error(), { name: "ThreadGapError" })));
  emit(event("delta", "begin", 1), event("permission", "", 2));
  expect(observer.result.current.streamError).toBeUndefined();
  expect(source.history).not.toHaveBeenCalled();
  observer.unmount();
});

test("tool updates and deltas keep unrelated messages unchanged", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const observer = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => history.resolve([]));
  emit(event("message", "unchanged", 1), {
    ...event("tool", "execute", 2),
    Command: "ls -la",
    Detail: "List files",
    ItemID: "tool",
    Status: "started",
  });
  const before = observer.result.current;
  const original = { Command: "ls -la", Detail: "List files", Text: "execute" };
  emit({ ...event("tool", "", 3), ItemID: "tool", Status: "in_progress" });
  expect(observer.result.current.items.get(before.ids[1])).toMatchObject({
    ...original,
    Status: "in_progress",
  });
  emit(
    {
      ...event("result", "", 4),
      ItemID: "tool",
      Status: "completed",
      ExitCode: 0,
    },
    { ...event("delta", "first", 5), ItemID: "out" },
    { ...event("delta", " second", 6), ItemID: "out" },
  );
  const { items, ids } = observer.result.current;
  expect(ids).toHaveLength(3);
  expect(items.get(ids[0])).toBe(before.items.get(ids[0]));
  expect(items.get(ids[1])).toMatchObject({
    ...original,
    Status: "completed",
    ExitCode: 0,
  });
  expect(items.get(ids[2])).toMatchObject({ Text: "first second" });
  observer.unmount();
});

test("send stays outside history while pending and never retries a lost reply", async () => {
  const { source, ack, history, unsubscribe } = setup();
  const observer = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => history.resolve([]));
  const reply = Promise.withResolvers<Record<string, never>>();
  source.send.mockImplementation(() => reply.promise);
  act(() => {
    void observer.result.current.send("follow-up");
    void observer.result.current.send("unwanted duplicate");
  });
  expect(observer.result.current.delivery?.text).toBe("follow-up");
  expect(observer.result.current.ids).toHaveLength(0);
  await act(async () => reply.reject(new Error("lost")));
  expect(observer.result.current.delivery?.error).toBeInstanceOf(Error);
  expect(observer.result.current.ids).toHaveLength(0);
  expect(source.send).toHaveBeenCalledExactlyOnceWith({
    id: ref.id,
    text: "follow-up",
    client_request_id: expect.any(String),
  });
  observer.unmount();
});

test("the same thread ID in a different server or profile has a separate timeline", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const observer = renderHook((resource) => useConversation(resource, source), {
    initialProps: ref,
  });
  await waitFor(() => expect(source.watchEvents).toHaveBeenCalledOnce());
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => history.resolve([]));
  emit(event("message", "private", 1));
  expect(observer.result.current.ids).toHaveLength(1);
  observer.rerender({ ...ref, serverId: "b" });
  expect(observer.result.current.ids).toHaveLength(0);
  observer.rerender({ ...ref, profileId: "q" });
  expect(observer.result.current.ids).toHaveLength(0);
  observer.unmount();
});

test.each(["watch", "failure", "read"])(
  "confirmation before turn status uses one read and respects %s",
  async (mode) => {
    const { source, ack, history, unsubscribe } = setup();
    const idle = { ...thread, status: "ready", request_id: "" };
    const view = renderHook(
      (current: CoreThreadGetResult) =>
        useConversation({ ...ref, current }, source),
      { initialProps: idle },
    );
    await act(async () => ack.resolve(unsubscribe));
    await act(async () => history.resolve([]));
    const fresh = Promise.withResolvers<CoreThreadGetResult>();
    source.get.mockImplementationOnce(() => fresh.promise);
    source.send.mockImplementationOnce((params) =>
      Promise.resolve({ client_request_id: params.client_request_id }),
    );
    await act(async () => view.result.current.send("check"));
    expect(view.result.current.sent).toBe("Sent");
    expect(source.get).toHaveBeenCalledOnce();
    if (mode === "watch") view.rerender({ ...thread, request_id: "newer" });
    await act(async () =>
      mode === "failure"
        ? fresh.reject(new Error("offline"))
        : fresh.resolve(thread),
    );
    expect(view.result.current.sent).toBe(
      mode === "failure" ? "Sent · Status unavailable" : undefined,
    );
    expect(view.result.current.activeTurn?.request_id).toBe(
      mode === "failure" ? undefined : mode === "watch" ? "newer" : "request",
    );
    expect(source.send).toHaveBeenCalledOnce();
    view.unmount();
  },
);

test("the initial replay waits for history instead of briefly showing replies without prompts", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const view = renderHook(() =>
    useConversation({ ...ref, current: thread }, source),
  );
  await act(async () => ack.resolve(unsubscribe));
  emit(event("message", "reply", 1));
  expect(view.result.current.ids).toHaveLength(0);
  await act(async () => history.resolve([event("user", "prompt", 1)]));
  expect(Array.from(view.result.current.items.values(), (e) => e.Text)).toEqual(
    ["prompt", "reply"],
  );
  view.unmount();
});

test("reads history when allowed even with unknown native support", async () => {
  const { source, ack, history, unsubscribe } = setup();
  source.get.mockResolvedValue({
    ...thread,
    harness: "other",
    history_action: "read",
    status: "completed",
    run_id: "",
    request_id: "",
    history: "unknown",
  });
  const view = renderHook(() => useConversation(ref, source));
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => history.resolve([event("user", "prompt", 1)]));
  expect(Array.from(view.result.current.items.values(), (e) => e.Text)).toEqual(
    ["prompt"],
  );
  view.unmount();
});

test("a conversation opened mid-turn loads native history when idle", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const active = { ...thread, history_action: "wait" };
  const view = renderHook(
    (current: CoreThreadGetResult) =>
      useConversation({ ...ref, current }, source),
    { initialProps: active },
  );
  await act(async () => ack.resolve(unsubscribe));
  emit(event("message", "working", 1));
  expect(view.result.current.isLoading).toBe(false);
  expect(source.history).not.toHaveBeenCalled();
  view.rerender({
    ...active,
    status: "ready",
    request_id: "",
    history_action: "read",
  });
  await act(async () => history.resolve([event("user", "older", 1)]));
  expect(Array.from(view.result.current.items.values(), (e) => e.Text)).toEqual(
    ["older", "working"],
  );
  view.unmount();
});

test("switching to a starting thread waits for a readable session and keeps live status", async () => {
  const { source, ack, history, unsubscribe } = setup();
  const starting = {
    ...thread,
    history_action: "wait",
    status: "starting",
    updated_at: "old",
    request_id: "",
  };
  const view = renderHook(
    (current: CoreThreadGetResult | undefined) =>
      useConversation({ ...ref, current, paused: !current }, source),
    { initialProps: starting as CoreThreadGetResult | undefined },
  );
  await act(async () => ack.resolve(unsubscribe));
  expect(source.history).not.toHaveBeenCalled();
  expect(view.result.current.isLoading).toBe(false);
  view.rerender({
    ...starting,
    status: "generating",
    request_id: "turn",
    updated_at: "mid",
  });
  expect(source.history).not.toHaveBeenCalled();
  view.rerender({
    ...starting,
    history_action: "read",
    status: "ready",
    updated_at: "new",
    effort: "high",
  });
  await act(async () => history.resolve([event("user", "first", 1)]));
  expect(source.history).toHaveBeenCalledOnce();
  view.rerender(undefined);
  expect(view.result.current.thread?.effort).toBe("high");
  view.unmount();
});

test("failed launch before session creation does not report missing messages", async () => {
  const { source, ack, unsubscribe } = setup();
  const failed = {
    ...thread,
    status: "failed",
    harness: "opencode",
    run_id: "",
    request_id: "",
    session_id: "",
    last_run_id: "run",
  };
  source.get.mockResolvedValue(failed);
  const view = renderHook(() =>
    useConversation({ ...ref, current: failed }, source),
  );
  await act(async () => ack.resolve(unsubscribe));
  const [, onBatch] = source.watchEvents.mock.calls[0];
  await act(async () =>
    onBatch({
      id: ref.id,
      run_id: "",
      seq: 0n,
      events: null,
      gap: true,
    }),
  );
  expect(view.result.current.isLoading).toBe(false);
  expect(view.result.current.notice).toBeUndefined();
  expect(source.history).not.toHaveBeenCalled();
  view.unmount();
});

test.each([true, false])(
  "refreshes incomplete Codex history on turn completion, finished first %s",
  async (finishFirst) => {
    const { source, ack, history, unsubscribe, emit } = setup();
    const view = renderHook(
      (current: CoreThreadGetResult) =>
        useConversation({ ...ref, current }, source),
      { initialProps: thread },
    );
    const idle = {
      ...thread,
      status: "ready",
      request_id: "",
      updated_at: "done",
    };
    const msg = { ...event("message", "current", 1), ItemID: "msg" };
    const earlier = { ...event("message", "earlier", 1), ItemID: "older" };
    await act(async () => ack.resolve(unsubscribe));
    emit(msg);
    source.history.mockResolvedValue([earlier, msg]);
    if (finishFirst) view.rerender(idle);
    await act(async () => history.resolve([earlier]));
    if (!finishFirst) view.rerender(idle);
    await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
    expect(view.result.current.notice).toBeUndefined();
    expect(
      Array.from(view.result.current.items.values(), (e) => e.Text),
    ).toEqual(["earlier", "current"]);
    view.unmount();
  },
);

test.each(["before", "during", "after"])(
  "a resumed turn starting during the ready snapshot reconciles at idle, status arrives %s the read",
  async (phase) => {
    const { source, ack, history, unsubscribe, emit } = setup();
    const starting = {
      ...thread,
      request_id: "",
      status: "starting",
      updated_at: "starting",
    };
    const view = renderHook(
      (current: CoreThreadGetResult) =>
        useConversation({ ...ref, current }, source),
      { initialProps: starting },
    );
    await act(async () => ack.resolve(unsubscribe));
    const idle = { ...starting, status: "ready", updated_at: "opened" };
    const completed = { ...idle, updated_at: "completed" };
    view.rerender(idle);
    expect(source.history).toHaveBeenCalledOnce();
    expect(view.result.current.isLoading).toBe(true);
    expect(view.result.current.notice).toBeUndefined();
    if (phase !== "after") view.rerender({ ...thread, updated_at: "active" });
    const input = { ...event("user", "new", 1), client_request_id: "c" };
    const before = { ...event("message", "old", 2), ItemID: "older" };
    emit(input);
    source.history.mockResolvedValue([
      before,
      { ...input, ItemID: "u", client_request_id: undefined },
    ]);
    if (phase === "before") view.rerender(completed);
    await act(async () => history.resolve([before]));
    expect(view.result.current.notice).toBeUndefined();
    if (phase === "after") view.rerender({ ...thread, updated_at: "active" });
    if (phase !== "before") view.rerender(completed);
    await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
    expect(
      Array.from(view.result.current.items.values(), (e) => e.Text),
    ).toEqual(["old", "new"]);
    expect(view.result.current.notice).toBeUndefined();
    view.unmount();
  },
);

test("paging preserves anonymous keys and streams while an older read is pending", async () => {
  const { source, ack, unsubscribe, emit } = setup();
  const older = Promise.withResolvers<{ events: SchemaCoreThreadEvent[] }>();
  const last = event("message", "last", 1);
  const historyPage = vi.fn(async ({ cursor }: { cursor?: string }) =>
    cursor ? older.promise : { events: [last], next: "back" },
  );
  const paged = { ...source, historyPage };
  const { result, unmount } = renderHook(() => useConversation(ref, paged));
  await act(async () => ack.resolve(unsubscribe));
  const keys = result.current.ids;
  expect(keys).toHaveLength(1);
  result.current.reading.following = false;
  act(() => {
    void result.current.loadOlder?.();
    void result.current.loadOlder?.();
  });
  expect(historyPage).toHaveBeenCalledTimes(2);
  expect(result.current.isLoading).toBe(false);
  const reply = { ...event("delta", "live", 1), ItemID: "reply" };
  emit(reply);
  const texts = () => Array.from(result.current.items.values(), (e) => e.Text);
  await waitFor(() => expect(texts()).toEqual(["last", "live"]));
  expect(result.current.reading.more).toBe(true);
  await act(async () =>
    older.resolve({ events: [event("message", "first", 1)] }),
  );
  expect(texts()).toEqual(["first", "last", "live"]);
  expect(result.current.ids[1]).toBe(keys[0]);
  expect(result.current.loadOlder).toBeUndefined();
  unmount();
});

test("older reads can retry and cannot update a conversation after leaving", async () => {
  const { source, ack, unsubscribe } = setup();
  const older = Promise.withResolvers<{ events: SchemaCoreThreadEvent[] }>();
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({
      events: [event("message", "last", 1)],
      next: "back",
    })
    .mockRejectedValueOnce(Error("offline"))
    .mockReturnValueOnce(older.promise);
  const paged = { ...source, historyPage };
  const { result, rerender, unmount } = renderHook(
    (paused) => useConversation({ ...ref, paused }, paged),
    { initialProps: false },
  );
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => result.current.loadOlder?.());
  expect(result.current.older).toBe("retry");
  act(() => {
    void result.current.loadOlder?.();
  });
  expect(historyPage).toHaveBeenLastCalledWith({
    id: "42",
    run_id: "run",
    cursor: "back",
  });
  rerender(true);
  await act(async () =>
    older.resolve({ events: [event("message", "first", 1)] }),
  );
  expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
    "last",
  ]);
  unmount();
});

test("refreshing an overlapping head preserves the loaded prefix in order", async () => {
  const { source, ack, unsubscribe } = setup();
  const messages = ["a", "b", "c", "d", "e"].map((ItemID, i) => ({
    ...event("message", ItemID, i + 1),
    ItemID,
  }));
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({ events: messages.slice(2, 4), next: "before-c" })
    .mockResolvedValueOnce({ events: messages.slice(0, 2) })
    .mockResolvedValueOnce({ events: messages.slice(3), next: "before-d" });
  const paged = { ...source, historyPage };
  const { result, rerender, unmount } = renderHook(
    (paused) => useConversation({ ...ref, paused }, paged),
    { initialProps: false },
  );
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => result.current.loadOlder?.());
  rerender(true);
  await act(async () => rerender(false));
  expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
    "a",
    "b",
    "c",
    "d",
    "e",
  ]);
  expect(result.current.loadOlder).toBeUndefined();
  expect(result.current.notice).toBeUndefined();
  unmount();
});

test("live deltas stream before the newest page arrives and merge with its snapshot", async () => {
  const { source, ack, unsubscribe, emit } = setup();
  const head = Promise.withResolvers<{ events: SchemaCoreThreadEvent[] }>();
  const paged = { ...source, historyPage: vi.fn(() => head.promise) };
  const { result, unmount } = renderHook(() => useConversation(ref, paged));
  await act(async () => ack.resolve(unsubscribe));
  const reply = { ...event("delta", "live", 1), ItemID: "reply" };
  emit(reply);
  const texts = () => Array.from(result.current.items.values(), (e) => e.Text);
  await waitFor(() => expect(texts()).toEqual(["live"]));
  await act(async () =>
    head.resolve({
      events: [
        { ...event("user", "first", 1), ItemID: "first" },
        { ...reply, Kind: "message" },
      ],
    }),
  );
  expect(texts()).toEqual(["first", "live"]);
  unmount();
});

test.each(["cached", "busy"])(
  "an older page during an exclusive turn is %s",
  async (mode) => {
    const { source, ack, unsubscribe } = setup();
    const idle = {
      ...thread,
      history_action: "read",
      status: "ready",
      request_id: "",
    };
    const historyPage = vi.fn().mockResolvedValueOnce({
      events: [event("message", "latest", 1)],
      next: "back",
    });
    if (mode === "busy")
      historyPage.mockRejectedValueOnce(
        Object.assign(Error("busy"), {
          data: { error: { code: "thread.busy" } },
        }),
      );
    historyPage.mockResolvedValueOnce({
      events: [event("message", "earlier", 1)],
    });
    const paged = { ...source, historyPage };
    const { result, rerender, unmount } = renderHook(
      (current) => useConversation({ ...ref, current }, paged),
      { initialProps: idle },
    );
    await act(async () => ack.resolve(unsubscribe));
    rerender({
      ...idle,
      history_action: "wait",
      request_id: "busy",
      status: "generating",
    });
    await act(async () => result.current.loadOlder?.());
    expect(historyPage).toHaveBeenCalledTimes(2);
    if (mode === "busy") {
      expect(result.current.older).toBe("waiting");
      await act(async () => rerender(idle));
    }
    expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
      "earlier",
      "latest",
    ]);
    unmount();
  },
);

test("deltas and tool results coalesce across the page boundary", async () => {
  const { source, ack, unsubscribe } = setup();
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({
      events: [
        { ...event("delta", " world", 3), ItemID: "text" },
        {
          ...event("result", "", 4),
          ItemID: "tool",
          Status: "completed",
          ExitCode: 0,
        },
      ],
      next: "back",
    })
    .mockResolvedValueOnce({
      events: [
        { ...event("tool", "execute", 1), ItemID: "tool", Command: "ls" },
        { ...event("delta", "hello", 2), ItemID: "text" },
      ],
    });
  const paged = { ...source, historyPage };
  const { result, unmount } = renderHook(() => useConversation(ref, paged));
  await act(async () => ack.resolve(unsubscribe));
  result.current.reading.following = false;
  await act(async () => result.current.loadOlder?.());
  expect(result.current.reading.more).toBe(false);
  expect(Array.from(result.current.items.values())).toMatchObject([
    { Text: "execute", Command: "ls", Status: "completed", ExitCode: 0 },
    { Text: "hello world" },
  ]);
  unmount();
});

test("an invalid cursor asks for a reload instead of retrying a stale page", async () => {
  const { source, ack, unsubscribe } = setup();
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({
      events: [event("message", "latest", 1)],
      next: "stale",
    })
    .mockRejectedValueOnce({ code: -32602 });
  const paged = { ...source, historyPage };
  const { result, unmount } = renderHook(() => useConversation(ref, paged));
  await act(async () => ack.resolve(unsubscribe));
  await act(async () => result.current.loadOlder?.());
  expect(result.current.loadOlder).toBeUndefined();
  expect(result.current.notice).toMatch(/reload/i);
  unmount();
});

test("older pages stay before retired rows when a partial session unloads", async () => {
  const { source, ack, unsubscribe } = setup();
  const messages = ["a", "b", "c", "d"].map((ItemID, i) => ({
    ...event("message", ItemID, i + 1),
    ItemID,
  }));
  const idle = { ...thread, status: "ready", request_id: "" };
  source.get.mockResolvedValueOnce(idle).mockResolvedValueOnce({
    ...idle,
    status: "unloaded",
    last_run_id: "run",
    run_id: undefined,
  });
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({ events: messages.slice(2), next: "back" })
    .mockResolvedValueOnce({ events: messages.slice(2), next: "offline" })
    .mockResolvedValueOnce({ events: messages.slice(0, 2) });
  const paged = { ...source, historyPage };
  const { result, unmount } = renderHook(() => useConversation(ref, paged));
  await act(async () => ack.resolve(unsubscribe));
  await act(async () =>
    source.watchEvents.mock.calls[0][1]({
      id: ref.id,
      run_id: "",
      seq: 0n,
      gap: true,
      events: null,
    }),
  );
  await act(async () => result.current.loadOlder?.());
  expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
    "a",
    "b",
    "c",
    "d",
  ]);
  expect(result.current.notice).toBeUndefined();
  unmount();
});

test("anonymous rows at the same local index stay separate when a refreshed page advances", async () => {
  const { source, ack, unsubscribe } = setup();
  const messages = ["a", "b", "c", "d"].map((text, i) => ({
    ...event("message", text, i + 1),
    ItemID: i % 2 ? "" : text,
  }));
  const historyPage = vi
    .fn()
    .mockResolvedValueOnce({ events: messages.slice(0, 3), next: "earlier" })
    .mockResolvedValueOnce({ events: messages.slice(2), next: "back" });
  const paged = { ...source, historyPage };
  const { result, rerender, unmount } = renderHook(
    (paused) => useConversation({ ...ref, paused }, paged),
    { initialProps: false },
  );
  await act(async () => ack.resolve(unsubscribe));
  rerender(true);
  await act(async () => rerender(false));
  expect(Array.from(result.current.items.values(), (e) => e.Text)).toEqual([
    "a",
    "b",
    "c",
    "d",
  ]);
  unmount();
});
