import type { SchemaCoreThreadEvent as Event } from "@tariboy/core-client";

export type ConversationItem = Event | Pick<Event, "Text" | "Kind">;
export type Timeline = Map<string, ConversationItem>;

function kind(e: Event) {
  return e.Kind === "delta" ? "message" : e.Kind === "result" ? "tool" : e.Kind;
}

function identity(run: string, e: Event, request = e.RequestID) {
  return JSON.stringify([run, e.SessionID, request, kind(e), e.ItemID]);
}

export function append(
  items: Timeline,
  events: Event[],
  run: string,
  native = false,
) {
  let last = Array.from(items.keys()).at(-1) ?? "";
  for (const [index, e] of events.entries()) {
    if (!["user", "message", "tool", "error", "plan"].includes(kind(e)))
      continue;
    let key = e.ItemID
      ? identity(run, e)
      : JSON.stringify([
          run,
          native ? "history" : "live",
          e.SessionID,
          e.RequestID,
          kind(e),
          native ? index : String(e.Seq),
        ]);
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
      key = last;
    const prior = items.get(key);
    items.set(
      key,
      kind(e) === "tool"
        ? { ...prior, ...e, Kind: "tool", Text: e.Text || prior?.Text || "" }
        : e.Kind === "delta" && prior
          ? { ...e, Text: prior.Text + e.Text }
          : e,
    );
    last = key;
  }
}

// ACP history omits the turn. Only bridge a missing turn for a unique item in this run.
function aliases(history: Timeline, live: Timeline, run: string) {
  const keys = new Map<string, string | null>();
  for (const [id, e] of live) {
    if (!("ItemID" in e) || !e.ItemID || identity(run, e) !== id) continue;
    const candidate = identity(run, e, "");
    if (history.has(candidate))
      keys.set(candidate, keys.has(candidate) ? null : id);
  }
  return keys;
}

function fuller(snapshot: ConversationItem, current: ConversationItem) {
  if (current.Kind === "tool")
    return { ...snapshot, ...current, Text: current.Text || snapshot.Text };
  return snapshot.Text.length > current.Text.length &&
    snapshot.Text.startsWith(current.Text)
    ? snapshot
    : current;
}

// Keep unmatched live rows (including confirmed prompts) before their next shared item.
export function reconcile(history: Timeline, live: Timeline, run: string) {
  if (!history.size) return new Map(live);
  const keys = aliases(history, live, run);
  const items: Timeline = new Map();
  const pending = live.entries();
  for (const [id, snapshot] of history) {
    const key = keys.get(id) ?? id;
    const current = live.get(key);
    if (!current) {
      items.set(key, snapshot);
      continue;
    }
    if (!items.has(key)) {
      for (const [before, item] of pending) {
        if (before === key) break;
        items.set(before, item);
      }
    }
    items.set(key, fuller(snapshot, current));
  }
  for (const [id, item] of pending) items.set(id, item);
  return items;
}

export function mergeHistory(
  previous: Timeline,
  events: Event[],
  run: string,
  live: Timeline,
  beforeGap?: Timeline,
) {
  const next: Timeline = new Map();
  append(next, events, run, true);
  let lagging = false;
  for (const [id, old] of previous) {
    const fresh = next.get(id);
    if (!fresh) lagging = true;
    else if (
      old.Text.length > fresh.Text.length &&
      old.Text.startsWith(fresh.Text)
    ) {
      lagging = true;
      next.set(id, old);
    }
  }
  const history = lagging ? reconcile(next, previous, run) : next;
  const keys = aliases(history, live, run);
  const seen = new Set<string>();
  for (const [id, native] of history) {
    const key = keys.get(id) ?? id;
    seen.add(key);
    const current = live.get(key);
    if (!current) continue;
    if (native.Text.length < current.Text.length) lagging = true;
    if (!beforeGap || current.Kind !== "delta") continue;
    // Fill a missing middle only when both sides agree for this exact item.
    const prefix = beforeGap.get(key)?.Text ?? "";
    if (
      native.Text.length > current.Text.length &&
      native.Text.startsWith(prefix) &&
      native.Text.endsWith(current.Text.slice(prefix.length))
    )
      live.set(key, { ...current, Text: native.Text });
  }
  for (const [id, item] of live) {
    if ("Seq" in item && !seen.has(id)) lagging = true;
  }
  const unstable = events.some((e) => !e.ItemID);
  return {
    history,
    notice: unstable
      ? "Native history lacks stable IDs. Some messages may repeat."
      : lagging
        ? "Native history may be incomplete."
        : undefined,
  };
}
