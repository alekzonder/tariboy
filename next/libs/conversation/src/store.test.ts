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
    expect(source.get).toHaveBeenCalledTimes(2);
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
