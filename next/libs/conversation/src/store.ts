import type {
  createCoreClient,
  CoreThreadEventsParams,
  CoreThreadGetParams,
  CoreThreadHistoryPageParams,
  CoreThreadGetResult,
  CoreThreadSendParams,
} from "@tariboy/core-client";
import {
  append,
  mergeHistory,
  nativeRows,
  prepend,
  linkPrompts,
  promptKey,
  reconcile,
  type Timeline,
  type Gap,
  type Boundary,
} from "./reconcile.ts";

type Thread = ReturnType<typeof createCoreClient>["core"]["thread"];
export type ConversationSource = Pick<
  Thread,
  "watchEvents" | "history" | "send" | "cancel"
> &
  Partial<Pick<Thread, "historyPage">> & {
    get(params: CoreThreadGetParams): Promise<CoreThreadGetResult>;
  };
type Attachments = {
  batch: { batch_id: string; expires_at: string; suffix: string };
  files: File[];
  cwd: string;
};
export type Delivery = {
  requestId: string;
  text: string;
  attachments?: Attachments;
  // Connected mentions still require confirmation and validation before retry.
  resources?: { environment?: CoreThreadSendParams["environment"] };
  error?: Error;
};
type State = {
  ids: string[];
  items: Timeline;
  thread?: CoreThreadGetResult;
  isLoading: boolean;
  older?: "ready" | "loading" | "waiting" | "retry";
  notice?: string;
  streamError?: string;
  delivery?: Delivery;
  sent?: string;
  confirmed?: CoreThreadGetResult;
};

function canReadHistory(thread: CoreThreadGetResult) {
  if (!thread.session_id) return false;
  if (thread.history !== "unknown") return thread.history === "supported";
  // Core rechecks static capabilities when reading a finished agent session.
  return (
    thread.harness === "codex" ||
    (!!thread.agent &&
      !thread.run_id &&
      (!thread.execution_mode || thread.execution_mode === "session"))
  );
}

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
  let historyVersion: string | undefined;
  let whenIdle: (() => void) | undefined;
  let checking: string | undefined;
  function watch(current?: CoreThreadGetResult) {
    if (current === watched) return;
    watched = current;
    if (
      current &&
      state.thread &&
      current.updated_at !== state.thread.updated_at
    )
      publish({ thread: current });
    if (
      current &&
      !current.request_id &&
      current.status !== "starting" &&
      whenIdle &&
      listeners.size
    ) {
      const refresh = whenIdle;
      whenIdle = undefined;
      refresh();
    }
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
  function flush(notify = true) {
    if (frame !== undefined) cancelAnimationFrame(frame);
    frame = undefined;
    const current = reconcile(
      history,
      live,
      cursor?.run_id ?? state.thread?.run_id ?? "",
      boundaries,
    );
    const items = prior.size
      ? new Map([
          ...Array.from(prior).filter(([id]) => !current.has(id)),
          ...current,
        ])
      : current;
    const ids = Array.from(items.keys());
    const last = ids.at(-1);
    if (
      notify &&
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
  let older: CoreThreadHistoryPageParams | undefined;
  let offset = 0;
  async function loadOlder() {
    const params = older;
    if (
      !params ||
      !source.historyPage ||
      !listeners.size ||
      state.streamError ||
      !state.older ||
      state.older === "loading"
    )
      return;
    const token = epoch;
    const stale = () =>
      token !== epoch || params !== older || state.streamError;
    publish({ older: "loading" });
    try {
      const page = await source.historyPage(params);
      if (stale()) return;
      if (page.next === params.cursor) throw Error("Repeated history cursor");
      const events = page.events ?? [];
      // Number anonymous entries backwards so prepending never changes a visible key.
      offset -= events.length;
      const rows = nativeRows(events, params.run_id ?? "", prior, offset);
      history = prepend(rows, history);
      linkPrompts(history, live);
      older = page.next ? { ...params, cursor: page.next } : undefined;
      // A prepend only carries new activity when a live frame is pending.
      flush(frame !== undefined);
      publish({ older: older ? "ready" : undefined });
    } catch (error) {
      if (stale()) return;
      const failure = error as {
        code?: unknown;
        data?: { error?: { code?: unknown } };
        message?: unknown;
      };
      if (failure?.code === -32602) {
        older = undefined;
        historyVersion = undefined;
        publish({
          older: undefined,
          notice: "History changed. Reload the page to read earlier messages.",
        });
      } else if (
        watched?.harness === "opencode" &&
        watched.request_id &&
        (failure?.data?.error?.code === "thread.busy" ||
          failure?.message === "Session busy")
      ) {
        whenIdle ??= () => {
          if (params === older) void loadOlder();
        };
        publish({ older: "waiting" });
      } else publish({ older: "retry" });
    }
  }
  function retireRun() {
    older = undefined;
    if (frame !== undefined) flush();
    historyVersion = undefined;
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
      older: undefined,
      streamError: undefined,
      sent: undefined,
      confirmed: undefined,
    });
    async function refresh(
      initial = false,
      detached?: string,
      launching = false,
    ) {
      const request = ++read;
      // Invalidate in-flight reads while retaining the loaded window for a matching refresh.
      if (older) older = { ...older };
      if (state.older) publish({ older: undefined });
      const stale = () =>
        token !== epoch ||
        request !== read ||
        (source.historyPage && state.streamError);
      let notice: string | undefined;
      try {
        const thread = (initial && watched) || (await source.get({ id }));
        if (stale()) return;
        if (observed && observed !== thread.run_id) {
          recovery = undefined;
          flush();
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
          detached &&
          thread.status === "unloaded" &&
          thread.last_run_id === detached
        ) {
          // A clean unload changes the stream generation without losing any rows.
          recovery = undefined;
          historyVersion = thread.updated_at;
          publish({ isLoading: false, notice: undefined });
          return;
        }
        if (detached) missed = true;
        if (
          initial &&
          !missed &&
          historyVersion &&
          historyVersion === thread.updated_at &&
          !thread.request_id
        ) {
          // Legacy sources buffer the initial replay while reading full history.
          if (!state.ids.length && live.size) flush();
          publish({ isLoading: false, older: older ? "ready" : undefined });
          return;
        }
        if (
          thread.status === "starting" ||
          (thread.harness === "opencode" &&
            (thread.request_id || (thread.agent && thread.run_id)))
        ) {
          whenIdle = () =>
            void refresh(true, undefined, thread.status === "starting");
          if (!history.size && thread.session_id)
            notice = "Earlier messages will load when this turn finishes.";
        } else if (
          thread.status === "failed" &&
          !thread.session_id &&
          !state.items.size &&
          !live.size
        ) {
          // A rejected launch never opened a session or published messages.
          missed = false;
        } else if (!canReadHistory(thread)) {
          if (thread.status !== "new") notice = "Native history unavailable.";
        } else {
          if (!state.ids.length && !state.isLoading)
            publish({ isLoading: true, notice: undefined });
          const through = launching ? BigInt(0) : (cursor?.after ?? BigInt(0));
          const version = watched?.updated_at;
          const params = thread.run_id ? { id, run_id: thread.run_id } : { id };
          const page = source.historyPage
            ? await source.historyPage(params)
            : { events: await source.history(params), next: undefined };
          if (stale()) return;
          const result = mergeHistory(
            history,
            page.events ?? [],
            thread.run_id || cursor?.run_id || "",
            live,
            recovery,
            boundaries,
            prior,
            watched && !missed && (launching || watched.updated_at !== version)
              ? through
              : undefined,
            !!page.next,
          );
          if (!result.continued) {
            older = page.next ? { ...params, cursor: page.next } : undefined;
            offset = 0;
          }
          history = result.history;
          notice = result.notice;
          // A resumed shim can report ready just before accepting the input.
          if ((notice && thread.request_id) || result.advanced) {
            if (
              watched &&
              ((initial && thread.request_id) ||
                version !== watched.updated_at) &&
              !watched.request_id &&
              watched.status !== "starting"
            ) {
              void refresh(true);
              return;
            }
            whenIdle = () => void refresh(true);
          }
          historyVersion =
            thread.request_id || notice || result.advanced
              ? undefined
              : thread.updated_at;
        }
      } catch {
        notice = "Native history unavailable.";
      }
      if (stale()) return;
      recovery = undefined;
      flush();
      publish({
        isLoading: false,
        older: older ? "ready" : undefined,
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
      const cleanUnload =
        changed &&
        !batch.run_id &&
        !missed &&
        !state.isLoading &&
        !state.notice &&
        !state.thread?.request_id &&
        state.items.size
          ? run
          : undefined;
      const detached = older ? undefined : cleanUnload;
      if (changed) retireRun();
      const before = recover ? new Map(live) : undefined;
      cursor = {
        run_id: batch.run_id,
        after: batch.seq > after ? batch.seq : after,
      };
      const events = (batch.events ?? []).filter((e) => e.Seq > after);
      const size = live.size;
      append(live, events, batch.run_id, prior);
      if (live.size !== size && history.size) linkPrompts(history, live);
      if (before) recovery = { before, at: new Map(live) };
      if (source.historyPage || !state.isLoading || state.ids.length) {
        if (events.some((e) => e.Kind !== "delta")) flush();
        else if (events.length) frame ??= requestAnimationFrame(() => flush());
      }
      if (recover || resumed) {
        missed ||= recover && !cleanUnload;
        if (ready) void refresh(false, detached);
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
        isLoading: false,
        older: undefined,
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
        void refresh(true);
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
      whenIdle = undefined;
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
    resources?: Delivery["resources"],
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
    const sent = { requestId, text, attachments, resources };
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
        ...(attachments && { attachment_batch_id: attachments.batch.batch_id }),
        ...(resources?.environment && { environment: resources.environment }),
        ...turn,
      });
      if (state.delivery?.requestId !== requestId)
        return state.items.has(promptKey(requestId));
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
      return true;
    } catch (error) {
      if (state.delivery?.requestId !== requestId)
        return state.items.has(promptKey(requestId));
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
    loadOlder,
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
