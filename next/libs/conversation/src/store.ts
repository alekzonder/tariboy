import type {
  createCoreClient,
  CoreThreadEventsParams,
  CoreThreadGetParams,
  CoreThreadGetResult,
} from "@tariboy/core-client";
import {
  append,
  mergeHistory,
  promptKey,
  reconcile,
  type Timeline,
  type Gap,
  type Boundary,
} from "./reconcile.ts";

export type ConversationSource = Pick<
  ReturnType<typeof createCoreClient>["core"]["thread"],
  "watchEvents" | "history" | "send" | "cancel"
> & { get(params: CoreThreadGetParams): Promise<CoreThreadGetResult> };
type Attachments = {
  batch: { batch_id: string; expires_at: string; suffix: string };
  files: File[];
  cwd: string;
};
export type Delivery = {
  requestId: string;
  text: string;
  attachments?: Attachments;
  error?: Error;
};
type State = {
  ids: string[];
  items: Timeline;
  thread?: CoreThreadGetResult;
  isLoading: boolean;
  notice?: string;
  streamError?: string;
  delivery?: Delivery;
  sent?: string;
  confirmed?: CoreThreadGetResult;
};

export function createConversation(
  id: string,
  source: ConversationSource,
  inactive: () => void,
  delivery?: Delivery,
) {
  const readers = new Set<() => void>();
  const listeners = new Set<() => void>();
  const reading = {
    top: 0,
    anchor: "",
    offset: 0,
    following: true,
    more: false,
    expanded: new Set<string>(),
  };
  let prior: Timeline = new Map();
  let live: Timeline = new Map();
  let history: Timeline = new Map();
  const boundaries = new Map<string, Boundary>();
  let state: State = { ids: [], items: new Map(), isLoading: true, delivery };
  let frame: number | undefined;
  let cursor: { run_id: string; after: bigint } | undefined;
  let epoch = 0;
  let watched: CoreThreadGetResult | undefined;
  let atSend: CoreThreadGetResult | undefined;
  let checking: string | undefined;
  function watch(current?: CoreThreadGetResult) {
    if (current === watched) return;
    watched = current;
    checking = undefined;
    if (state.sent || state.confirmed)
      publish({ sent: undefined, confirmed: undefined });
  }
  async function checkTurn(requestId: string) {
    try {
      const confirmed = await source.get({ id });
      if (checking === requestId) publish({ confirmed, sent: undefined });
    } catch {
      if (checking === requestId)
        publish({ sent: "Sent · Status unavailable" });
    }
  }
  let bytes: number | undefined;
  let closing: Promise<void> | undefined;
  let subscription: Promise<() => Promise<void>>;

  function publish(change: Partial<State>) {
    state = { ...state, ...change };
    bytes = undefined;
    listeners.forEach((fn) => fn());
    readers.forEach((fn) => fn());
  }
  function flush() {
    if (frame !== undefined) cancelAnimationFrame(frame);
    frame = undefined;
    const current = reconcile(
      history,
      live,
      cursor?.run_id ?? state.thread?.run_id ?? "",
      boundaries,
    );
    const items = prior.size ? new Map([...prior, ...current]) : current;
    const ids = Array.from(items.keys());
    const last = ids.at(-1);
    if (
      !reading.following &&
      last &&
      (last !== state.ids.at(-1) ||
        items.get(last)?.Text !== state.items.get(last)?.Text)
    )
      reading.more = true;
    const { delivery } = state;
    const delivered = delivery && items.has(promptKey(delivery.requestId));
    // A user event can precede both the RPC response and the turn watch.
    if (
      delivered &&
      listeners.size &&
      watched === atSend &&
      !(watched ?? state.thread)?.request_id
    ) {
      checking = delivery.requestId;
      publish({ items, ids, delivery: undefined, sent: "Sent" });
      void checkTurn(delivery.requestId);
    } else publish({ items, ids, delivery: delivered ? undefined : delivery });
  }
  function retireRun() {
    if (frame !== undefined) flush();
    prior = state.items;
    boundaries.clear();
    live = new Map();
    history = new Map();
    cursor = undefined;
  }
  function start() {
    const token = ++epoch;
    let read = 0;
    let ready = false;
    let observed: string | undefined;
    let gap = false;
    let missed = false;
    let recovery: Gap | undefined;
    checking = undefined;
    publish({
      isLoading: true,
      streamError: undefined,
      sent: undefined,
      confirmed: undefined,
    });
    async function refresh() {
      const request = ++read;
      const stale = () => token !== epoch || request !== read;
      let notice: string | undefined;
      try {
        const thread = await source.get({ id });
        if (stale()) return;
        if (observed && observed !== thread.run_id) {
          recovery = undefined;
          publish({
            isLoading: false,
            notice: "Native history may be incomplete.",
          });
          return;
        }
        const cachedRun = cursor?.run_id ?? state.thread?.run_id;
        if (thread.run_id && cachedRun && thread.run_id !== cachedRun)
          retireRun();
        publish({ thread });
        if (
          !thread.session_id ||
          !(
            thread.history === "supported" ||
            (thread.harness === "codex" && thread.history === "unknown")
          )
        ) {
          if (thread.status !== "new") notice = "Native history unavailable.";
        } else {
          const events = await source.history(
            thread.run_id ? { id, run_id: thread.run_id } : { id },
          );
          if (stale()) return;
          const result = mergeHistory(
            history,
            events ?? [],
            thread.run_id || cursor?.run_id || "",
            live,
            recovery,
            boundaries,
            prior,
          );
          history = result.history;
          notice = result.notice;
          flush();
        }
      } catch {
        notice = "Native history unavailable.";
      }
      if (stale()) return;
      recovery = undefined;
      publish({
        isLoading: false,
        notice:
          [missed && "Some live output may be missing.", notice]
            .filter(Boolean)
            .join(" ") || undefined,
      });
    }
    function receive(batch: CoreThreadEventsParams) {
      if (token !== epoch || batch.id !== id) return;
      observed = batch.run_id;
      const same = cursor?.run_id === batch.run_id;
      const after = same ? cursor!.after : BigInt(0);
      const run = cursor?.run_id ?? state.thread?.run_id;
      const changed = !!run && run !== batch.run_id;
      const resumed = !run && !!batch.run_id && !!state.thread?.session_id;
      const recover =
        gap ||
        batch.gap ||
        changed ||
        (same && batch.seq > after + BigInt(batch.events?.length ?? 0));
      gap = false;
      if (same && batch.seq <= after && !batch.gap) return;
      if (changed) retireRun();
      const before = recover ? new Map(live) : undefined;
      cursor = {
        run_id: batch.run_id,
        after: batch.seq > after ? batch.seq : after,
      };
      const events = (batch.events ?? []).filter((e) => e.Seq > after);
      append(live, events, batch.run_id, prior);
      if (before) recovery = { before, at: new Map(live) };
      if (events.some((e) => e.Kind !== "delta")) flush();
      else if (events.length) frame ??= requestAnimationFrame(flush);
      if (recover || resumed) {
        missed ||= recover;
        if (ready) void refresh();
      }
    }
    function fail(error: Error) {
      if (token !== epoch) return;
      // The SDK reports gaps just before delivering the corresponding batch.
      if (error.name === "ThreadGapError") {
        gap = cursor?.run_id !== "";
        return;
      }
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
        if (token !== epoch) return;
        ready = true;
        void refresh();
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
      const pending = closing;
      void pending.then(() => {
        if (closing === pending) closing = undefined;
        inactive();
      });
    };
  }
  async function send(
    text: string,
    attachments?: Attachments,
    turn?: { run_id: string; request_id: string },
  ) {
    if (
      !listeners.size ||
      state.isLoading ||
      state.streamError ||
      (!text.trim() && !attachments) ||
      (state.delivery && !state.delivery.error)
    )
      return;
    const requestId = crypto.randomUUID();
    const sent = { requestId, text, attachments };
    const message = attachments
      ? [text.trim(), attachments.batch.suffix].filter(Boolean).join("\n\n")
      : text;
    const timeline = live;
    const position = live.size;
    atSend = watched;
    checking = undefined;
    publish({ delivery: sent, sent: undefined });
    try {
      const ack = await source.send({
        id,
        text: message,
        client_request_id: requestId,
        ...(attachments && {
          attachment_batch_id: attachments.batch.batch_id,
          ...turn,
        }),
      });
      if (state.delivery?.requestId !== requestId) return;
      if (ack.client_request_id !== requestId)
        throw new Error("Delivery status unknown");
      const key = promptKey(requestId);
      const prompt = { Kind: "user", Text: message };
      if (timeline === live) {
        const rows = Array.from(live);
        rows.splice(position, 0, [key, prompt]);
        live = new Map(rows);
      } else {
        // The reply belongs to a run that has already left the live timeline.
        prior = new Map(prior).set(key, prompt);
      }
      flush();
    } catch (error) {
      if (state.delivery?.requestId !== requestId) return;
      publish({
        delivery: {
          ...sent,
          error:
            error instanceof Error
              ? error
              : new Error("Delivery status unknown"),
        },
      });
    } finally {
      if (!listeners.size) inactive();
    }
  }
  return {
    watch,
    subscribe,
    observe(fn: () => void) {
      readers.add(fn);
      return () => {
        readers.delete(fn);
        inactive();
      };
    },
    snapshot: () => state,
    send,
    reading,
    dismiss: () => publish({ delivery: undefined }),
    active: () =>
      readers.size > 0 ||
      listeners.size > 0 ||
      !!closing ||
      (!!state.delivery && !state.delivery.error),
    bytes: () => {
      if (bytes !== undefined) return bytes;
      let size = 0;
      // Approximate retained UTF-16 payloads, including IDs and native/live overlap.
      for (const entries of [prior, history, live]) {
        for (const [key, item] of entries)
          size +=
            key.length +
            JSON.stringify(item, (_, v) =>
              typeof v === "bigint" ? String(v) : v,
            ).length;
      }
      bytes = 2 * size + 1024;
      return bytes;
    },
  };
}
