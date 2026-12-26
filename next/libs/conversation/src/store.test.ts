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

test("an OpenCode conversation opened mid-turn loads native history when idle", async () => {
  const { source, ack, history, unsubscribe, emit } = setup();
  const active = { ...thread, harness: "opencode" };
  const view = renderHook(
    (current: CoreThreadGetResult) =>
      useConversation({ ...ref, current }, source),
    { initialProps: active },
  );
  await act(async () => ack.resolve(unsubscribe));
  emit(event("message", "working", 1));
  expect(view.result.current.isLoading).toBe(false);
  expect(source.history).not.toHaveBeenCalled();
  view.rerender({ ...active, status: "ready", request_id: "" });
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
    harness: "opencode",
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
