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
    send: vi.fn<ConversationSource["send"]>(async ({ client_request_id }) => ({
      client_request_id,
    })),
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
  setThread({
    ...thread,
    run_id: undefined,
    status: "unloaded",
    history: "unsupported",
  });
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

test("reads supported offline history without launching a turn", async () => {
  const { open, setThread, source } = fixture();
  setThread({ ...thread, run_id: undefined, status: "unloaded" });
  source.history.mockResolvedValueOnce([item("offline", 1n)]);
  const view = await open();
  expect(source.history).toHaveBeenCalledExactlyOnceWith({ id: ref.id });
  expect(view.text()).toEqual(["offline"]);
  expect(view.result.current.notice).toBeUndefined();
  expect(source.send).not.toHaveBeenCalled();
  view.unmount();
});

test("a new run invalidates a delayed offline read", async () => {
  const { setThread, source, emit } = fixture();
  setThread({ ...thread, run_id: undefined, status: "unloaded" });
  const offline = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => offline.promise);
  const view = renderHook(() => useConversation(ref, source));
  await waitFor(() => expect(source.history).toHaveBeenCalledOnce());
  setThread(thread);
  emit([item("new", 1n, "reply", "message")]);
  await waitFor(() =>
    expect(source.history).toHaveBeenLastCalledWith({
      id: ref.id,
      run_id: "r1",
    }),
  );
  await act(async () => offline.resolve([item("stale", 1n)]));
  const { ids, items } = view.result.current;
  expect(ids.map((id) => items.get(id)?.Text)).toEqual(["new"]);
  view.unmount();
});

test("the pre-gap live rows stay ahead of the recovered reply on reopen", async () => {
  const { open, source, emit } = fixture();
  const old = item("older", 1n, "before", "message");
  source.history.mockResolvedValueOnce([old]);
  const view = await open();
  emit([item("earlier", 1n, "live", "message")]);
  await act(async () => view.result.current.send("prompt"));
  const reply = item("after", 3n, "after", "message");
  source.history.mockResolvedValue([
    old,
    item("recovered", 2n, "gap", "message"),
    reply,
  ]);
  emit([reply], true);
  const expected = ["older", "earlier", "prompt", "recovered", "after"];
  await waitFor(() => expect(view.text()).toEqual(expected));
  view.unmount();
  const reopened = await open();
  expect(reopened.text()).toEqual(expected);
  reopened.unmount();
});

test("restores the gap before replaying deltas received during the history read", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  emit([item("start ", 1n)]);
  const delayed = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => delayed.promise);
  emit([item("end", 3n)], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  emit([item("!", 4n)]);
  await act(async () =>
    delayed.resolve([item("start middle end", 1n, "out", "message")]),
  );
  expect(view.text()).toEqual(["start middle end!"]);
  view.unmount();
});

test("recovers a missed tool completion and respects a later live update", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  const tool = {
    ...item("execute", 1n, "a", "tool"),
    Command: "ls",
    Status: "running",
  };
  emit([tool, { ...tool, ItemID: "b", Seq: 2n }]);
  const delayed = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => delayed.promise);
  emit([item("done", 5n, "answer", "message")], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  emit([{ ...item("late", 6n, "b", "result"), Status: "failed" }]);
  await act(async () =>
    delayed.resolve(
      ["a", "b"].map((id) => ({
        ...item("complete", 1n, id, "result"),
        Status: "completed",
      })),
    ),
  );
  expect([...view.result.current.items.values()]).toMatchObject([
    { Text: "complete", Status: "completed", Command: "ls" },
    { Text: "late", Status: "failed", Command: "ls" },
    { Text: "done" },
  ]);
  view.unmount();
});

test("failed sends survive eviction without pinning inactive history", async () => {
  const { open, source } = fixture();
  for (const id of [ref.id, "middle", "latest"]) {
    source.history.mockResolvedValueOnce([item("x".repeat(800_000), 1n)]);
    source.send.mockRejectedValueOnce(new Error("Session busy"));
    const view = await open({ ...ref, id });
    await act(async () => view.result.current.send("retry " + id));
    view.unmount();
  }
  await act(async () => {});
  const again = renderHook(() => useConversation(ref, source));
  expect(again.result.current.ids).toHaveLength(0);
  expect(again.result.current.delivery).toMatchObject({
    text: "retry 42",
    error: expect.any(Error),
  });
  expect(source.send).toHaveBeenCalledTimes(3);
  again.unmount();
});

test("resuming the same offline session keeps one copy of its native rows", async () => {
  const { open, setThread, source, emit } = fixture();
  setThread({ ...thread, run_id: undefined, status: "unloaded" });
  const previous = item("older", 1n, "o", "message");
  source.history.mockResolvedValue([previous]);
  const view = await open();
  setThread(thread);
  emit([item("latest", 1n, "l", "message")]);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  expect(view.text()).toEqual(["older", "latest"]);
  view.unmount();
});

test.each([
  ["end", "start middle end!", "!?", "start middle end!?"],
  ["end", "start endend", "end", "start endend"],
  ["a", "start data", "!", "start data!"],
  ["a", "start data", "!!", "start data!!"],
])(
  "replays %s with snapshot %s and later text %s",
  async (suffix, snapshot, later, expected) => {
    const { open, emit, source } = fixture();
    const view = await open();
    emit([item("start ", 1n)]);
    const delayed = Promise.withResolvers<Event[]>();
    source.history.mockImplementationOnce(() => delayed.promise);
    emit([item(suffix, 3n)], true);
    await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
    emit([item(later, 4n)]);
    await act(async () =>
      delayed.resolve([item(snapshot, 1n, "out", "message")]),
    );
    expect(view.text()).toEqual([expected]);
    view.unmount();
  },
);

test("a permission-only gap inserts missing output after its prompt and before later live rows", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  await act(async () => view.result.current.send("prompt"));
  const delayed = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => delayed.promise);
  emit([item("approve", 2n, "p", "permission")], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  emit([item("later", 3n, "after", "message")]);
  await act(async () =>
    delayed.resolve([item("recovered", 1n, "reply", "message")]),
  );
  expect(view.text()).toEqual(["prompt", "recovered", "later"]);
  view.unmount();
});

test("a lagging tool snapshot cannot undo terminal live results", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  const tools = ["completed", "failed", "cancelled"].map((Status, i) => ({
    ...item("done", BigInt(i + 1), Status, "result"),
    Status,
    ExitCode: i,
  }));
  emit(tools);
  source.history.mockResolvedValueOnce(
    tools.map((e) => ({
      ...e,
      Text: "starting",
      Kind: "tool",
      Status: "running",
    })),
  );
  emit([item("reply", 5n, "answer", "message")], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  expect([...view.result.current.items.values()].slice(0, 3)).toMatchObject(
    tools.map(({ Status, ExitCode }) => ({ Status, ExitCode, Text: "done" })),
  );
  view.unmount();
});

test("matches the final repeated suffix in a long recovered message", async () => {
  const { open, emit, source } = fixture();
  const view = await open();
  emit([item("start ", 1n)]);
  const delayed = Promise.withResolvers<Event[]>();
  source.history.mockImplementationOnce(() => delayed.promise);
  emit([item("a", 3n)], true);
  await waitFor(() => expect(source.history).toHaveBeenCalledTimes(2));
  const repeated = "a".repeat(150_000);
  emit([item(repeated, 4n)]);
  const snapshot = "start " + repeated + "ba";
  await act(async () =>
    delayed.resolve([item(snapshot, 1n, "out", "message")]),
  );
  expect(view.text()[0] === snapshot + repeated).toBe(true);
  view.unmount();
});

test("Codex can identify a repeated prompt before its reply reaches history", async () => {
  const { open, source, emit } = fixture();
  const view = await open();
  const prompt = item("same", 1n, "", "user");
  emit([
    { ...prompt, client_request_id: "one" },
    item("first", 2n),
    { ...prompt, RequestID: "next", Seq: 3n, client_request_id: "two" },
  ]);
  view.unmount();
  source.history.mockResolvedValue([
    item("same", 1n, "a", "user"),
    item("first", 2n, "out", "message"),
    { ...item("same", 3n, "b", "user"), RequestID: "next" },
  ]);
  const reopened = await open();
  expect(reopened.text()).toEqual(["same", "first", "same"]);
  expect(reopened.result.current.notice).toBeUndefined();
  reopened.unmount();
});

test("a repeated follow-up in the same turn cannot hide a missing prompt", async () => {
  const { open, source, emit } = fixture();
  const view = await open();
  const prompt = item("same", 1n, "", "user");
  emit([
    { ...prompt, client_request_id: "one" },
    { ...prompt, Seq: 2n, client_request_id: "two" },
  ]);
  view.unmount();
  source.history.mockResolvedValue([item("same", 1n, "a", "user")]);
  const reopened = await open();
  expect(reopened.result.current.notice).toMatch(/incomplete/);
  expect(reopened.text()).toEqual(["same", "same"]);
  reopened.unmount();
});

test("a late prompt ID cannot take a history row with an exact match", async () => {
  const { open, source, emit } = fixture();
  const view = await open();
  emit([
    { ...item("ask", 1n, "known", "user"), client_request_id: "one" },
    { ...item("ask again", 2n, "", "user"), client_request_id: "two" },
  ]);
  view.unmount();
  source.history.mockResolvedValue([item("ask again", 1n, "known", "user")]);
  const reopened = await open();
  expect(reopened.text()).toEqual(["ask again", "ask again"]);
  expect(reopened.result.current.notice).toMatch(/incomplete/);
  reopened.unmount();
});

test("the correlated prompt keeps a native identity for history without a client ID", async () => {
  const { open, source, emit } = fixture();
  const view = await open();
  await act(async () => view.result.current.send("same"));
  const prompt = item("same", 1n, "prompt", "user");
  const { client_request_id } = source.send.mock.lastCall![0];
  emit([{ ...prompt, client_request_id }]);
  view.unmount();
  source.history.mockResolvedValue([
    { ...prompt, RequestID: "" },
    item("same", 2n, "another", "user"),
  ]);
  const next = await open();
  expect(next.text()).toEqual(["same", "same"]);
  next.unmount();
});

test("a reply after a run change cannot insert the old prompt in front of a new run's messages", async () => {
  const { open, source, emit, setThread } = fixture();
  const view = await open();
  emit([item("before", 1n, "old", "message")]);
  const reply =
    Promise.withResolvers<Awaited<ReturnType<ConversationSource["send"]>>>();
  source.send.mockImplementationOnce(() => reply.promise);
  act(() => {
    void view.result.current.send("prompt");
  });
  const { client_request_id } = source.send.mock.lastCall![0];
  setThread({ ...thread, run_id: "r2" });
  emit([item("new", 1n, "response", "message")], false, "r2");
  await act(async () => reply.resolve({ client_request_id }));
  expect(view.text()).toEqual(["before", "prompt", "new"]);
  view.unmount();
});

test("reused client IDs reconcile one ACK and preserve distinct sequences and runs", async () => {
  const { open, source, emit, setThread } = fixture();
  const view = await open();
  await act(async () => view.result.current.send("one"));
  const { client_request_id } = source.send.mock.lastCall![0];
  const first = { ...item("one", 1n, "", "user"), client_request_id };
  const second = { ...first, Text: "two", Seq: 2n };
  emit([first, second]);
  emit([second]);
  expect(view.text()).toEqual(["one", "two"]);
  setThread({ ...thread, run_id: "r2" });
  const third = { ...first, Text: "three" };
  emit([third], false, "r2");
  emit([third], false, "r2");
  await act(async () => {});
  expect(view.text()).toEqual(["one", "two", "three"]);
  view.unmount();
});

test("unloaded and resumed history preserve old rows once and never consume new live events", async () => {
  const { open, source, emit, setThread } = fixture();
  const old = item("same text", 1n, "stable", "message");
  const prompt = {
    ...item("question", 2n, "prompt", "user"),
    client_request_id: "one",
  };
  const first = await open();
  emit([old, prompt]);
  first.unmount();
  setThread({ ...thread, status: "unloaded", run_id: undefined });
  source.history.mockResolvedValue([old, prompt]);
  const view = await open();
  expect(view.text()).toEqual(["same text", "question"]);
  setThread({ ...thread, run_id: "r2" });
  emit([old], false, "r2");
  await waitFor(() => expect(view.result.current.notice).toMatch(/missing/));
  expect(view.text()).toEqual(["same text", "question", "same text"]);
  view.unmount();
});

test("history without stable item IDs remains visible across generations", async () => {
  const { open, source, emit, setThread } = fixture();
  const old = item("ambiguous", 1n, "", "message");
  const view = await open();
  emit([old]);
  setThread({ ...thread, run_id: "r2" });
  source.history.mockResolvedValue([old]);
  emit([item("current", 1n, "current", "message")], false, "r2");
  await waitFor(() =>
    expect(view.result.current.notice).toMatch(/lacks stable IDs/),
  );
  expect(view.text()).toEqual(["ambiguous", "ambiguous", "current"]);
  view.unmount();
});

test("Codex replay uses native IDs across renumbered deltas, prompts and tool results", async () => {
  const { open, source, emit, setThread } = fixture();
  const view = await open();
  const prompt = item("Check status", 1n, "prompt", "user");
  const tool = {
    ...item("commandExecution", 4n, "call", "tool"),
    Command: "git status",
    Status: "inProgress",
  };
  const result = { ...tool, Kind: "result", Seq: 5n, Status: "completed" };
  emit([
    { ...prompt, client_request_id: "client-only" },
    item("Review ", 2n),
    item("complete", 3n),
    tool,
    result,
  ]);
  setThread({ ...thread, run_id: "r2" });
  source.history.mockResolvedValue([
    prompt,
    item("Review complete", 2n, "out", "message"),
    { ...result, Kind: "tool", Seq: 3n },
  ]);
  emit([item("current", 1n, "current", "message")], false, "r2");
  await waitFor(() => expect(view.result.current.notice).toMatch(/missing/));
  expect(view.text()).toEqual([
    "Check status",
    "Review complete",
    "commandExecution",
    "current",
  ]);
  view.unmount();
});

test("replayed rows with different commands survive even when native IDs repeat", async () => {
  const { open, source, emit, setThread } = fixture();
  const view = await open();
  const tool = {
    ...item("commandExecution", 1n, "call", "tool"),
    Command: "git status",
    Status: "completed",
  };
  emit([tool]);
  setThread({ ...thread, run_id: "r2" });
  source.history.mockResolvedValue([{ ...tool, Command: "git diff" }]);
  emit([item("current", 1n, "current", "message")], false, "r2");
  await waitFor(() => expect(view.result.current.notice).toMatch(/missing/));
  const commands = Array.from(view.result.current.items.values(), (row) =>
    "Command" in row ? row.Command : undefined,
  );
  expect(commands).toEqual(["git status", "git diff", undefined]);
  view.unmount();
});

test("retired history cannot complete a current live delta with reused IDs", async () => {
  const { open, source, emit, setThread } = fixture();
  const view = await open();
  const old = item("Review complete", 1n, "out", "message");
  emit([old]);
  setThread({ ...thread, run_id: "r2" });
  source.history.mockResolvedValue([old]);
  emit([item("Review", 1n)], false, "r2");
  await waitFor(() => expect(view.result.current.notice).toMatch(/missing/));
  expect(view.text()).toEqual(["Review complete", "Review"]);
  view.unmount();
});

test.each(["opencode", "codex"])(
  "%s reconciles correlated inputs without native item IDs across reloads and resume",
  async (harness) => {
    const { open, emit, source, setThread } = fixture();
    setThread({ ...thread, harness });
    const first = await open();
    const history: Event[] = [];
    for (const n of [1, 2]) {
      const prompt = {
        ...item("repeat", BigInt(2 * n - 1), "", "user"),
        RequestID: "q" + n,
        client_request_id: "c" + n,
      };
      const answer = {
        ...item("answer" + n, BigInt(2 * n), "a" + n, "message"),
        RequestID: prompt.RequestID,
      };
      emit([prompt, answer]);
      const RequestID = harness === "opencode" ? "" : prompt.RequestID;
      history.push(
        {
          ...prompt,
          RequestID,
          ItemID: "user" + n,
          client_request_id: undefined,
        },
        { ...answer, RequestID },
      );
    }
    first.unmount();
    source.history.mockResolvedValue(history);
    const view = await open();
    expect(view.text()).toEqual(["repeat", "answer1", "repeat", "answer2"]);
    expect(view.result.current.notice).toBeUndefined();
    setThread({ ...thread, harness, run_id: "r2" });
    emit([item("current", 1n, "next", "message")], false, "r2");
    await waitFor(() => expect(source.history).toHaveBeenCalledTimes(3));
    expect(view.text()).toEqual([
      "repeat",
      "answer1",
      "repeat",
      "answer2",
      "current",
    ]);
    view.unmount();
  },
);

test("reopening an unchanged, watched conversation reuses its native history", async () => {
  const { open, source } = fixture();
  const current = {
    ...ref,
    current: { ...thread, updated_at: "2026-01-01T10:00:00Z" },
  };
  source.history.mockResolvedValue([item("cached", 1n)]);
  const first = await open(current);
  const { items, ids } = first.result.current;
  first.unmount();
  const next = await open(current);
  expect(next.text()).toEqual(["cached"]);
  expect(source.history).toHaveBeenCalledOnce();
  expect(source.get).not.toHaveBeenCalled();
  expect(next.result.current.items).toBe(items);
  expect(next.result.current.ids).toBe(ids);
  next.unmount();
});

test.each(["opencode", "codex"])(
  "%s accepts delayed replay after the native read without repeating a prompt",
  async (harness) => {
    const { open, emit, source, setThread } = fixture();
    setThread({ ...thread, harness });
    const RequestID = harness === "opencode" ? "" : "q";
    source.history.mockResolvedValue([
      { ...item("first", 1n, "u", "user"), RequestID },
      { ...item("answer", 2n, "out", "message"), RequestID },
    ]);
    const view = await open();
    emit([
      { ...item("first", 1n, "", "user"), client_request_id: "c" },
      item("answer", 2n, "out", "message"),
    ]);
    expect(view.text()).toEqual(["first", "answer"]);
    view.unmount();
  },
);

test.each([true, false])(
  "interrupted OpenCode input has no reply, followed by another input = %s",
  async (continued) => {
    const { open, source, emit, setThread } = fixture();
    setThread({ ...thread, harness: "opencode" });
    const live = [
      { ...item("reply", 1n, "anchor"), RequestID: "old" },
      { ...item("again", 2n, "", "user"), client_request_id: "first" },
      ...(continued
        ? [
            {
              ...item("again", 3n, "", "user"),
              client_request_id: "second",
              RequestID: "new",
            },
            { ...item("ok", 4n, "answer"), RequestID: "new" },
          ]
        : []),
    ];
    source.history.mockResolvedValue(
      live.map((e) => ({
        ...e,
        RequestID: "",
        client_request_id: undefined,
        ItemID: e.ItemID || "u" + e.Seq,
      })),
    );
    const view = await open();
    emit(live);
    expect(view.text()).toEqual(live.map((e) => e.Text));
    view.unmount();
  },
);

test("an idle unload keeps the displayed snapshot without an offline launch or false gap warning", async () => {
  const { source, setThread, open, emit } = fixture();
  const active = { ...thread, updated_at: "old" };
  setThread(active);
  source.history.mockResolvedValue([item("complete", 1n, "a", "message")]);
  const view = await open();
  emit([item("complete", 1n, "a", "message"), item("", 2n, "", "done")]);
  setThread({
    ...thread,
    updated_at: "next",
    status: "unloaded",
    last_run_id: "r1",
    run_id: undefined,
  });
  emit([item("", 0n, "", "done")], true, "");
  await waitFor(() =>
    expect(view.result.current.thread?.status).toBe("unloaded"),
  );
  expect(view.text()).toEqual(["complete"]);
  expect(view.result.current.notice).toBeUndefined();
  expect(source.history).toHaveBeenCalledOnce();
  view.unmount();
});

test.each(["clarify", "first"])(
  "OpenCode stores a steer between replies even if %s arrived before either reply",
  async (steer) => {
    const { open, emit, source, setThread } = fixture();
    setThread({ ...thread, harness: "opencode" });
    const live = [
      { ...item("first", 1n, "", "user"), client_request_id: "c1" },
      { ...item(steer, 2n, "", "user"), client_request_id: "c2" },
      item("original answer", 3n, "out1"),
      item("after clarification", 4n, "out2"),
    ];
    const native = [live[0], live[2], live[1], live[3]].map((e) => ({
      ...e,
      RequestID: "",
      client_request_id: undefined,
      ItemID: e.ItemID || "u" + e.Seq,
    }));
    source.history.mockResolvedValue(native);
    const view = await open();
    emit(live);
    expect(view.text()).toEqual(native.map((e) => e.Text));
    view.unmount();
  },
);

test.each([true, false])(
  "cancelled first ACP inputs with no replies, replay first = %s",
  async (replayFirst) => {
    const { open, source, emit, setThread } = fixture();
    setThread({ ...thread, harness: "opencode" });
    const cancelled = ["first", "repeat", "repeat"].map((text, i) => ({
      ...item(text, BigInt(2 * i + 2), "", "user"),
      RequestID: "q" + i,
      client_request_id: "c" + i,
    }));
    const events = cancelled.flatMap((e) => [
      e,
      {
        ...item("", e.Seq + 1n, "", "done"),
        RequestID: e.RequestID,
        Status: "cancelled",
      },
    ]);
    if (replayFirst) {
      const view = await open();
      emit(events);
      view.unmount();
    }
    source.history.mockResolvedValue(
      cancelled.map((e, i) => ({
        ...e,
        RequestID: "",
        ItemID: "u" + i,
        client_request_id: undefined,
        Seq: BigInt(i + 1),
      })),
    );
    const view = await open();
    if (!replayFirst) emit(events);
    expect(view.text()).toEqual(["first", "repeat", "repeat"]);
    emit([
      {
        ...item("repeat", 8n, "", "user"),
        client_request_id: "next",
        RequestID: "new",
      },
    ]);
    expect(view.text()).toEqual(["first", "repeat", "repeat", "repeat"]);
    view.unmount();
  },
);
