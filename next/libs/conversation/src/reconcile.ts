import type { SchemaCoreThreadEvent as Event } from "@tariboy/core-client";

export type ConversationItem = Event | Pick<Event, "Text" | "Kind">;
export type Timeline = Map<string, ConversationItem>;
export type Gap = { before: Timeline; at: Timeline };
export type Boundary = { id: string; after: boolean };

function kind(e: Event) {
  return e.Kind === "delta" ? "message" : e.Kind === "result" ? "tool" : e.Kind;
}

function identity(run: string, e: Event, request = e.RequestID) {
  return JSON.stringify([run, e.SessionID, request, kind(e), e.ItemID]);
}

export function promptKey(requestId: string) {
  return "prompt/" + requestId;
}

function combine(prior: ConversationItem | undefined, e: ConversationItem) {
  if (e.Kind === "tool" || e.Kind === "result")
    return { ...prior, ...e, Kind: "tool", Text: e.Text || prior?.Text || "" };
  if (e.Kind === "delta" && prior) return { ...e, Text: prior.Text + e.Text };
  return e;
}

export function prepend(rows: Timeline, history: Timeline) {
  for (const [id, item] of history) {
    const earlier = rows.get(id);
    rows.set(id, earlier ? combine(earlier, item) : item);
  }
  return rows;
}

export function append(
  items: Timeline,
  events: Event[],
  run: string,
  retired: Timeline,
  nativeOffset?: number,
) {
  let last = Array.from(items.keys()).at(-1) ?? "";
  for (const [index, e] of events.entries()) {
    if (!["user", "message", "tool", "error", "plan"].includes(kind(e)))
      continue;
    let key: string;
    if (e.Kind === "user" && e.client_request_id) {
      key = promptKey(e.client_request_id);
      // Only the first acceptance replaces an ACK. A client may reuse its request ID.
      const current = items.get(key);
      const old = retired.get(key);
      if (
        (current && "Seq" in current && current.Seq !== e.Seq) ||
        (old && "Seq" in old)
      )
        key = JSON.stringify([run, "prompt", String(e.Seq)]);
    } else if (e.ItemID) key = identity(run, e);
    else
      key = JSON.stringify([
        run,
        nativeOffset !== undefined ? "history" : "live",
        e.SessionID,
        e.RequestID,
        kind(e),
        nativeOffset !== undefined ? nativeOffset + index : String(e.Seq),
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
    items.set(key, combine(items.get(key), e));
    last = key;
  }
}

// Codex exposes turn IDs. ACP exposes only neighboring item IDs, and
// an interrupted input may have no reply. Never match by text alone.
export function linkPrompts(history: Timeline, live: Timeline) {
  if (!live.size || !history.size) return;
  const turns = new Map<string, string>();
  const used = new Set<string>();
  let missing = 0;
  for (const row of live.values()) {
    if (!("ItemID" in row)) continue;
    if (row.Kind !== "user") {
      if (row.ItemID && row.RequestID) turns.set(row.ItemID, row.RequestID);
      continue;
    }
    if (row.ItemID) used.add(row.ItemID);
    else if (row.client_request_id) missing++;
  }
  if (!missing) return;
  const native = Array.from(history.values());
  const rows = Array.from(live.keys());
  for (let pass = 0; pass < 2; pass++) {
    const choices = new Map<string, Event[]>();
    // If every turn was cancelled before replying, the only anchor is the session start.
    const start =
      pass &&
      missing === native.length &&
      missing === live.size &&
      native.every((e) => e.Kind === "user")
        ? "session-start"
        : "";
    let adjacent = start;
    for (const row of native.reverse()) {
      if (!("ItemID" in row) || !row.ItemID) continue;
      // ACP can acknowledge a steer before the first reply but store it after it.
      const anchor =
        row.RequestID || (!pass && turns.get(adjacent)) || adjacent;
      if (row.Kind === "user" && anchor && !used.has(row.ItemID)) {
        const matches = choices.get(anchor) ?? [];
        matches.push(row);
        choices.set(anchor, matches);
      }
      adjacent = row.ItemID;
    }
    adjacent = start;
    for (const id of rows.reverse()) {
      const row = live.get(id)!;
      if (!("ItemID" in row)) continue;
      if (row.ItemID) {
        adjacent = row.ItemID;
        continue;
      }
      if (row.Kind !== "user") continue;
      const neighbor = adjacent;
      adjacent = "";
      if (!row.client_request_id) continue;
      for (const key of [row.RequestID, neighbor]) {
        const match = choices
          .get(key)
          ?.find(
            (candidate) =>
              !used.has(candidate.ItemID) &&
              candidate.SessionID === row.SessionID &&
              candidate.Text === row.Text,
          );
        if (!match) continue;
        adjacent = match.ItemID;
        used.add(adjacent);
        live.set(id, { ...row, ItemID: adjacent });
        if (!--missing) return;
        break;
      }
    }
  }
}

// ACP history omits the turn. Only bridge a missing turn for a unique item in this run.
function aliases(history: Timeline, live: Timeline, run: string) {
  const keys = new Map<string, string | null>();
  for (const [id, e] of live) {
    if (!("ItemID" in e) || !e.ItemID) continue;
    const exact = identity(run, e);
    if (exact !== id) {
      if (e.Kind !== "user" || !e.client_request_id) continue;
      if (history.has(exact)) keys.set(exact, id);
    }
    const candidate = identity(run, e, "");
    if (candidate !== exact && history.has(candidate))
      keys.set(candidate, keys.has(candidate) ? null : id);
  }
  return keys;
}

const terminalToolStates = new Set([
  "completed",
  "failed",
  "cancelled",
  "canceled",
  "interrupted",
  "declined",
]);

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
  boundaries?: Map<string, Boundary>,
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
    const boundary = current ? undefined : boundaries?.get(id);
    const anchor = current ? key : boundary?.id;
    if (anchor && !items.has(anchor)) {
      insertBefore(anchor);
      if (boundary?.after && pending[offset]) items.set(...pending[offset++]);
    }
    if (pending[offset]?.[0] === key) offset++;
    // A live steer may have arrived ahead of an earlier native reply.
    items.delete(key);
    items.set(key, current ? fuller(snapshot, current) : snapshot);
  }
  insertBefore();
  return items;
}

// KMP finds the longest suffix of history matching a prefix of live output in linear time.
function overlap(history: string, live: string) {
  const length = Math.min(history.length, live.length);
  const prefix = new Uint32Array(length);
  function advance(matched: number, char: string) {
    while (matched && live[matched] !== char) matched = prefix[matched - 1];
    return live[matched] === char ? matched + 1 : 0;
  }
  for (let i = 1; i < length; i++) prefix[i] = advance(prefix[i - 1], live[i]);
  let matched = 0;
  for (let i = history.length - length; i < history.length; i++)
    matched = advance(matched, history[i]);
  return matched;
}

function nativeKey(item: ConversationItem, withoutTurn = false) {
  if (!("ItemID" in item) || !item.SessionID || !item.ItemID) return;
  // Codex numbers history independently and folds deltas and results into final rows.
  // Keep the content so a reused native ID cannot hide a different command or reply.
  return JSON.stringify([
    identity("", item, withoutTurn ? "" : item.RequestID),
    item.Text,
    item.Status,
    item.Detail,
    item.Command,
    item.Call,
    item.OutputPreview,
    item.ExitCode,
    item.DurationMS?.toString(),
  ]);
}

export function nativeRows(
  events: Event[],
  run: string,
  retired: Timeline,
  offset: number,
) {
  const next: Timeline = new Map();
  append(next, events, run, retired, offset);
  if (retired.size) {
    // A resumed native snapshot may include previous runs. Never filter live events.
    linkPrompts(next, retired);
    const seen = new Map<string, string>();
    for (const [id, row] of retired) {
      for (const key of [nativeKey(row), nativeKey(row, true)])
        if (key) seen.set(key, id);
    }
    // Keep retired identities at their native positions as earlier pages arrive.
    const rows: Timeline = new Map();
    for (const [id, item] of next) {
      const key = nativeKey(item);
      const old = key && seen.get(key);
      if (old) rows.set(old, retired.get(old)!);
      else rows.set(id, item);
    }
    return rows;
  }
  return next;
}

export function mergeHistory(
  previous: Timeline,
  events: Event[],
  run: string,
  live: Timeline,
  gap: Gap | undefined,
  boundaries: Map<string, Boundary>,
  retired: Timeline,
  through?: bigint,
  partial = false,
) {
  let next = nativeRows(events, run, retired, 0);
  // A refreshed head may start inside the already loaded window.
  const first = next.keys().next().value;
  const continued = !!(
    partial &&
    first &&
    events[0]?.ItemID &&
    previous.has(first)
  );
  if (continued) {
    const prefix: Timeline = new Map();
    for (const [id, row] of previous) {
      if (id === first) break;
      prefix.set(id, row);
    }
    const count = prefix.size;
    for (const [id, row] of next) {
      const collision = prefix.has(id) && "ItemID" in row && !row.ItemID;
      prefix.set(collision ? JSON.stringify([id, count]) : id, row);
    }
    next = prefix;
  } else if (partial) previous = new Map();
  linkPrompts(next, live);
  let lagging = false;
  let advanced = false;
  // Events arriving after the snapshot started do not prove a history gap.
  function missing(item: ConversationItem) {
    if (through !== undefined && "Seq" in item && item.Seq > through)
      advanced = true;
    else lagging = true;
  }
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
  const fallback =
    !anchor && gap ? Array.from(gap.before.keys()).at(-1) : undefined;
  for (const [id, native] of history) {
    const key = keys.get(id) ?? id;
    seen.add(key);
    // Unmatched pre-gap input belongs before newly recovered rows, even if its ACK comes later.
    if (anchor === key) anchor = undefined;
    else if (!live.has(key) && !previous.has(id)) {
      if (anchor) boundaries.set(id, { id: anchor, after: false });
      else if (fallback) boundaries.set(id, { id: fallback, after: true });
    }
    const current = live.get(key);
    if (!current) continue;
    if (native.Text.length < current.Text.length) missing(current);
    if (!gap) continue;
    const before = gap.before.get(key);
    if (current.Kind === "tool" && current === before) {
      if ("Status" in current && !terminalToolStates.has(current.Status))
        live.set(key, fuller(current, native));
      continue;
    }
    const at = gap.at.get(key);
    if (current.Kind !== "delta" || !at || !current.Text.startsWith(at.Text))
      continue;
    // Match the native snapshot at the gap boundary, then replay any later deltas.
    const prefix = before?.Text ?? "";
    const suffix = at.Text.slice(prefix.length);
    if (
      !suffix ||
      !native.Text.startsWith(prefix) ||
      current.Text.startsWith(native.Text)
    )
      continue;
    const received = current.Text.slice(prefix.length);
    const shared = overlap(native.Text.slice(prefix.length + 1), received);
    if (shared >= suffix.length)
      live.set(key, { ...current, Text: native.Text + received.slice(shared) });
  }
  for (const [id, item] of live) {
    if ("Seq" in item && !seen.has(id)) missing(item);
  }
  const unstable = events.some((e) => !e.ItemID);
  return {
    history,
    continued,
    advanced,
    notice: unstable
      ? "Native history lacks stable IDs. Some messages may repeat."
      : lagging
        ? "Native history may be incomplete."
        : undefined,
  };
}
