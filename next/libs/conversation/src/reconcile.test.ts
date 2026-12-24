import { act, renderHook, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import type {
  CoreThreadGetResult,
  SchemaCoreThreadEvent as Event,
} from "@tariboy/core-client";
import { useConversation, type ConversationSource } from "./index.ts";

const ref = { serverId: "a", profileId: "p", id: "42" };
const thread: CoreThreadGetResult = {
  id: ref.id,
  harness: "codex",
  status: "ready",
  run_id: "r1",
  session_id: "s",
  cwd: "/test",
  history: "supported",
  resume: "supported",
  created_at: "",
  updated_at: "",
};

function item(
  Text: string,
  Seq: bigint,
  ItemID = "out",
  Kind = "delta",
): Event {
  return {
    Kind,
    Text,
    Seq,
    SessionID: "s",
    RequestID: "q",
    ItemID,
    PermissionID: "",
    Choices: null,
    Status: "",
  };
}
function fixture() {
  let data = thread;
  const source = {
    watchEvents: vi.fn<ConversationSource["watchEvents"]>(
      async () => async () => {},
    ),
    get: vi.fn(async () => data),
    history: vi.fn<ConversationSource["history"]>(async () => []),
    send: vi.fn(async () => ({})),
    cancel: vi.fn(async () => ({})),
  };
  function emit(events: Event[], gap = false, run_id = "r1") {
    const [, receive, fail] = source.watchEvents.mock.lastCall!;
    act(() => {
      if (gap) fail(Object.assign(new Error(), { name: "ThreadGapError" }));
      receive({ id: ref.id, run_id, events, seq: events.at(-1)!.Seq, gap });
    });
  }
  async function open(current = ref) {
    const view = renderHook(() => useConversation(current, source));
    await waitFor(() => expect(view.result.current.isLoading).toBe(false));
    return {
      ...view,
      text() {
        const { ids, items } = view.result.current;
        return ids.map((id) => items.get(id)!.Text);
      },
    };
  }
  return {
    source,
    emit,
    open,
    setThread(next: CoreThreadGetResult) {
      data = next;
    },
  };
}

test("resumeAfterGap", async () => {
  const { open, emit, source, setThread } = fixture();
  const first = await open();
  const seq = 9007199254740993n;
  const event = item("a", seq);
  emit([event]);
  first.unmount();
  const view = await open();
  const [resume] = source.watchEvents.mock.lastCall!;
  expect(resume).toMatchObject({ run_id: "r1", after: 9007199254740993n });
  emit([event]);
  emit([event, item("b", seq + 1n), item("tail", seq + 2n, "last", "message")]);
  expect(view.text()).toEqual(["ab", "tail"]);
  const old = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => old.promise);
  emit([item("after gap", seq + 5n, "new", "message")], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(3));
  expect(view.result.current.streamError).toBeUndefined();
  setThread({ ...thread, run_id: "r2" });
  emit([item("r2", 1n, "out", "message")], true, "r2");
  await waitFor(() =>
    expect(source.history).toHaveBeenLastCalledWith({
      id: ref.id,
      run_id: "r2",
    }),
  );
  await act(async () => old.resolve([item("stale", 1n, "x", "message")]));
  expect(view.text()).toEqual(["ab", "tail", "after gap", "r2"]);
  view.unmount();
  const returned = await open();
  expect(source.watchEvents.mock.lastCall![0]).toMatchObject({
    run_id: "r2",
    after: 1n,
  });
  returned.unmount();
});

test("refreshes on a gap, buffers new output and keeps separate turns with identical text", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  const history = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => history.promise);
  emit([item("live", 3n)], true);
  await waitFor(() => expect(source.get).toHaveBeenCalledTimes(2));
  emit([item(" now", 4n), item("same", 5n, "u", "user")]);
  await act(async () =>
    history.resolve([
      { ...item("same", 1n, "u", "user"), RequestID: "previous" },
      { ...item("live", 2n, "out", "message"), RequestID: "" },
    ]),
  );
  expect(view.text()).toEqual(["same", "live now", "same"]);
  expect(view.result.current.notice).toMatch(/missing|incomplete/);
  view.unmount();
});

test("historyUnavailable", async () => {
  const { open, setThread, source } = fixture();
  setThread({ ...thread, run_id: undefined, status: "unloaded" });
  const view = await open();
  expect(view.result.current.notice).toMatch(/history unavailable/i);
  expect(source.history).not.toHaveBeenCalled();
  expect(source.send).not.toHaveBeenCalled();
  view.unmount();
});

test("a lagging read cannot shorten prior history, anonymous items stay distinct", async () => {
  const { open, source } = fixture();
  source.history.mockResolvedValueOnce([
    item("old", 1n),
    item("same", 2n, "", "user"),
    item("same", 3n, "", "user"),
  ]);
  const view = await open();
  expect(view.result.current.notice).toMatch(/stable/i);
  view.unmount();
  const next = await open();
  expect(next.text()).toEqual(["old", "same", "same"]);
  expect(next.result.current.notice).toBeTruthy();
  next.unmount();
});

test("evicts older inactive timelines by bytes while leaving observers connected", async () => {
  const { open, source } = fixture();
  const active = await open({ ...ref, id: "pinned" });
  for (const id of [ref.id, "middle", "latest"]) {
    source.history.mockResolvedValueOnce([item("x".repeat(800_000), 1n)]);
    const view = await open({ ...ref, id });
    view.unmount();
  }
  await act(async () => {});
  const again = renderHook(() => useConversation(ref, source));
  expect(again.result.current.ids).toHaveLength(0);
  const recent = renderHook(() =>
    useConversation({ ...ref, id: "middle" }, source),
  );
  expect(recent.result.current.ids).toHaveLength(1);
  recent.unmount();
  const also = await open({ ...ref, id: "pinned" });
  expect(
    source.watchEvents.mock.calls.filter(([p]) => p.id === "pinned"),
  ).toHaveLength(1);
  again.unmount();
  active.unmount();
  also.unmount();
});

test("a locally confirmed prompt keeps its place across a history refresh", async () => {
  const { open, emit, source } = fixture();
  const first = await open();
  await act(async () => first.result.current.send("prompt"));
  const answer = item("reply", 1n, "reply", "message");
  emit([answer]);
  first.unmount();
  source.history.mockResolvedValueOnce([answer]);
  const next = await open();
  expect(next.text()).toEqual(["prompt", "reply"]);
  next.unmount();
});

test("later snapshots cannot truncate a message or move a new run ahead of cached rows", async () => {
  const { open, emit, source, setThread } = fixture();
  source.history.mockResolvedValueOnce([item("complete", 1n, "h", "message")]);
  const first = await open();
  first.unmount();
  source.history.mockResolvedValueOnce([item("comp", 1n, "h", "message")]);
  const view = await open();
  expect(view.text()).toEqual(["complete"]);
  emit([item("first run", 1n, "x", "message")]);
  setThread({ ...thread, run_id: "r2", session_id: "other" });
  const reply = { ...item("next run", 1n, "x", "message"), SessionID: "other" };
  source.history.mockResolvedValueOnce([
    { ...item("between", 1n, "h", "message"), SessionID: "other" },
    reply,
  ]);
  emit([reply], true, "r2");
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(3));
  expect(view.text()).toEqual(["complete", "first run", "between", "next run"]);
  view.unmount();
});

test("incomplete native history does not silently drop live suffixes", async () => {
  const { open, emit, source } = fixture();
  const first = await open();
  emit([item("last reply", 1n, "x", "message")]);
  first.unmount();
  source.history.mockResolvedValueOnce([item("before", 1n, "h", "message")]);
  const view = await open();
  expect(view.text()).toEqual(["before", "last reply"]);
  expect(view.result.current.notice).toMatch(/incomplete|behind/);
  view.unmount();
});

test("a gap where the next event continues an item can be filled from complete native text", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  emit([item("start ", 1n)]);
  source.history.mockResolvedValueOnce([
    item("start middle end", 1n, "out", "message"),
  ]);
  emit([item("end", 3n)], true);
  await waitFor(() => expect(view.text()).toEqual(["start middle end"]));
  emit([item("!", 4n)]);
  await waitFor(() => expect(view.text()).toEqual(["start middle end!"]));
  view.unmount();
});

test("an early batch outranks a stale get, and a late history cannot follow a reopened screen", async () => {
  const { source, emit, open, setThread } = fixture();
  const firstGet = Promise.withResolvers<CoreThreadGetResult>();
  source.get.mockImplementationOnce(() => firstGet.promise);
  const old = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.get).toHaveBeenCalledOnce());
  emit([item("live r2", 1n, "reply", "message")], false, "r2");
  await act(async () => firstGet.resolve(thread));
  expect(source.history).not.toHaveBeenCalled();
  expect(old.result.current.ids).toHaveLength(1);
  old.unmount();

  const late = Promise.withResolvers<Event[]>();
  setThread({ ...thread, run_id: "r2" });
  source.history.mockImplementationOnce(() => late.promise);
  const middle = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.history).toHaveBeenCalledOnce());
  middle.unmount();
  const last = await open();
  await act(async () =>
    late.resolve([item("old screen", 1n, "stale", "message")]),
  );
  expect(last.text()).toEqual(["live r2"]);
  last.unmount();
});
