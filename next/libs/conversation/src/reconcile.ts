import type { SchemaCoreThreadEvent as Event } from "@tariboy/core-client";

export type ConversationItem = Event | Pick<Event, "Text" | "Kind">;
export type Timeline = Map<string, ConversationItem>;
export type Gap = { before: Timeline; at: Timeline };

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
export function reconcile(
  history: Timeline,
  live: Timeline,
  run: string,
  boundaries?: Map<string, string>,
) {
  if (!history.size) return new Map(live);
  const keys = aliases(history, live, run);
  const items: Timeline = new Map();
  const pending = Array.from(live);
  let offset = 0;
  function insertBefore(anchor?: string) {
    while (offset < pending.length && pending[offset][0] !== anchor) {
      const [id, item] = pending[offset++];
      items.set(id, item);
    }
  }
  for (const [id, snapshot] of history) {
    const key = keys.get(id) ?? id;
    const current = live.get(key);
    const anchor = current ? key : boundaries?.get(id);
    if (anchor && !items.has(anchor)) insertBefore(anchor);
    if (pending[offset]?.[0] === key) offset++;
    items.set(key, current ? fuller(snapshot, current) : snapshot);
  }
  insertBefore();
  return items;
}

export function mergeHistory(
  previous: Timeline,
  events: Event[],
  run: string,
  live: Timeline,
  gap: Gap | undefined,
  boundaries: Map<string, string>,
) {
  const next: Timeline = new Map();
  append(next, events, run, true);
  let lagging = false;
  for (const [id, old] of previous) {
    // An offline snapshot has no run until the session resumes.
    if (
      run &&
      "ItemID" in old &&
      old.ItemID &&
      id === identity("", old) &&
      next.has(identity(run, old))
    ) {
      previous.delete(id);
      continue;
    }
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
  let anchor =
    gap && Array.from(gap.at.keys()).find((id) => !gap.before.has(id));
  for (const [id, native] of history) {
    const key = keys.get(id) ?? id;
    seen.add(key);
    // Unmatched pre-gap input belongs before newly recovered rows, even if its ACK comes later.
    if (anchor === key) anchor = undefined;
    else if (anchor && !live.has(key) && !previous.has(id))
      boundaries.set(id, anchor);
    const current = live.get(key);
    if (!current) continue;
    if (native.Text.length < current.Text.length) lagging = true;
    if (!gap) continue;
    const before = gap.before.get(key);
    if (current.Kind === "tool" && current === before) {
      live.set(key, fuller(current, native));
      continue;
    }
    const at = gap.at.get(key);
    if (current.Kind !== "delta" || !at || !current.Text.startsWith(at.Text))
      continue;
    // Match the native snapshot at the gap boundary, then replay any later deltas.
    const prefix = before?.Text ?? "";
    const suffix = at.Text.slice(prefix.length);
    const later = current.Text.slice(at.Text.length);
    if (
      !suffix ||
      !native.Text.startsWith(prefix) ||
      current.Text.startsWith(native.Text)
    )
      continue;
    const index = native.Text.indexOf(
      suffix,
      Math.max(
        prefix.length + 1,
        native.Text.length - suffix.length - later.length,
      ),
    );
    if (index < 0) continue;
    const overlap = native.Text.slice(index + suffix.length);
    if (later.startsWith(overlap))
      live.set(key, {
        ...current,
        Text: native.Text + later.slice(overlap.length),
      });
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
