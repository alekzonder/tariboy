import type {
  createCoreClient,
  CoreThreadEventsParams,
  CoreThreadGetResult,
  SchemaCoreThreadEvent as Event,
} from "@tariboy/core-client";

export type ConversationSource = Pick<
  ReturnType<typeof createCoreClient>["core"]["thread"],
  "watchEvents" | "get" | "history" | "send" | "cancel"
>;
export type ConversationItem = Event | Pick<Event, "Text" | "Kind">;
type Timeline = Map<string, ConversationItem>;
type Delivery = { text: string; error?: Error };
type State = {
  ids: string[];
  items: Timeline;
  thread?: CoreThreadGetResult;
  isLoading: boolean;
  notice?: string;
  streamError?: string;
  delivery?: Delivery;
};

function append(items: Timeline, events: Event[], run: string, native = false) {
  let last = Array.from(items.keys()).at(-1);
  for (const [index, e] of events.entries()) {
    if (
      !["user", "message", "delta", "tool", "result", "error", "plan"].includes(
        e.Kind,
      )
    )
      continue;
    const kind =
      e.Kind === "delta" ? "message" : e.Kind === "result" ? "tool" : e.Kind;
    let key = e.ItemID
      ? JSON.stringify([run, e.SessionID, e.RequestID, kind, e.ItemID])
      : native
        ? "history/" + index
        : run + "/" + e.Seq;
    const previous = last && items.get(last);
    if (
      e.Kind === "delta" &&
      !e.ItemID &&
      previous &&
      "RequestID" in previous &&
      previous.Kind === "delta" &&
      !previous.ItemID &&
      previous.RequestID === e.RequestID &&
      previous.SessionID === e.SessionID
    )
      key = last!;
    const prior = items.get(key);
    items.set(
      key,
      kind === "tool"
        ? { ...prior, ...e, Kind: "tool", Text: e.Text || prior?.Text || "" }
        : e.Kind === "delta" && prior
          ? { ...e, Text: prior.Text + e.Text }
          : e,
    );
    last = key;
  }
}

export function createConversation(id: string, source: ConversationSource) {
  const listeners = new Set<() => void>();
  let live: Timeline = new Map();
  let history: Timeline = new Map();
  let state: State = { ids: [], items: new Map(), isLoading: true };
  let frame: number | undefined;
  let cursor: { run_id: string; after: bigint } | undefined;
  let epoch = 0;
  let count = 0;
  let closing: Promise<void> | undefined;
  let subscription: Promise<() => Promise<void>>;

  function publish(change: Partial<State>) {
    state = { ...state, ...change };
    listeners.forEach((fn) => fn());
  }
  function flush() {
    if (frame !== undefined) cancelAnimationFrame(frame);
    frame = undefined;
    const items = new Map([...history, ...live]);
    publish({ items, ids: Array.from(items.keys()) });
  }
  async function read(token: number) {
    const thread = await source.get({ id });
    if (token !== epoch) return;
    publish({ thread });
    const available =
      thread.session_id &&
      (thread.history === "supported" ||
        (thread.harness === "codex" && thread.history === "unknown"));
    if (!available) {
      publish({
        isLoading: false,
        notice:
          thread.status === "new" ? undefined : "Native history unavailable.",
      });
      return;
    }
    const events = await source.history({ id, run_id: thread.run_id });
    if (token !== epoch) return;
    history = new Map();
    append(history, events ?? [], thread.run_id ?? "", true);
    flush();
    publish({ isLoading: false });
  }
  function start() {
    const token = ++epoch;
    publish({ isLoading: true, notice: undefined, streamError: undefined });
    function receive(batch: CoreThreadEventsParams) {
      if (token !== epoch || batch.id !== id) return;
      if (batch.gap) publish({ notice: "Some live output may be missing." });
      cursor = { run_id: batch.run_id, after: batch.seq };
      const events = batch.events ?? [];
      append(live, events, batch.run_id);
      if (events.some((e) => e.Kind !== "delta")) flush();
      else if (events.length) frame ??= requestAnimationFrame(flush);
    }
    function fail(error: Error) {
      // The SDK also signals a gap when an empty session gets its first run.
      if (error.name === "ThreadGapError" && cursor?.run_id === "") return;
      if (token === epoch)
        publish({
          streamError:
            "Live output may be incomplete. Reopen this thread to refresh.",
        });
    }
    subscription = (closing ?? Promise.resolve()).then(() => {
      if (token !== epoch) return async () => {};
      return source.watchEvents({ id, ...cursor }, receive, fail);
    });
    void subscription.then(
      () => {
        if (token === epoch)
          void read(token).catch(() => {
            if (token === epoch)
              publish({
                isLoading: false,
                notice: "Native history unavailable.",
              });
          });
      },
      () => {
        if (token === epoch)
          publish({
            isLoading: false,
            streamError:
              "Could not subscribe to live output. Reopen this thread to retry.",
          });
      },
    );
  }
  function subscribe(fn: () => void) {
    listeners.add(fn);
    if (listeners.size === 1) start();
    return () => {
      listeners.delete(fn);
      if (listeners.size) return;
      epoch++;
      if (frame !== undefined) flush();
      closing = subscription.then((stop) => stop()).catch(() => {});
    };
  }
  async function send(text: string) {
    if (
      !listeners.size ||
      state.isLoading ||
      state.streamError ||
      !text.trim() ||
      (state.delivery && !state.delivery.error)
    )
      return;
    const position = live.size;
    publish({ delivery: { text } });
    try {
      await source.send({ id, text });
      // The current adapters do not always echo user input on the stream.
      const rows = Array.from(live);
      rows.splice(position, 0, [
        "prompt/" + count++,
        { Kind: "user", Text: text },
      ]);
      live = new Map(rows);
      flush();
      publish({ delivery: undefined });
    } catch (error) {
      publish({
        delivery: {
          text,
          error:
            error instanceof Error
              ? error
              : new Error("Delivery status unknown"),
        },
      });
    }
  }
  return {
    subscribe,
    snapshot: () => state,
    send,
    dismiss: () => publish({ delivery: undefined }),
    active: () => listeners.size > 0 || !!state.delivery,
  };
}
