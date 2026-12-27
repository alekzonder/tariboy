import { useLayoutEffect, useState } from "react";
import type {
  CoreThreadGetResult as Thread,
  CoreThreadPageResult,
} from "@tariboy/core-client";
import { useWorkspaceWatch, useWhileLoading } from "@tariboy/ui-sdk";
import { threadPage } from "./api";

export const pageSize = 20;
type Row = { serverId: string; thread: Thread };
export type Cursor = Row & { direction: "at" | "previous" | "next" };
function compare(a: string, b: string) {
  return a < b ? -1 : a > b ? 1 : 0;
}
function time(t: Thread) {
  return (t.archived_at ?? t.updated_at).replace(/Z$/, "");
}
function order(a: Row, b: Row) {
  return (
    compare(time(b.thread), time(a.thread)) ||
    compare(a.thread.id, b.thread.id) ||
    compare(a.serverId, b.serverId)
  );
}

// Each server returns the rank of the same (time, id) key and one page
// either side. Summing ranks locates the global page without fetching its prefix.
export function mergePages(
  data: { serverId: string; value: CoreThreadPageResult }[],
  cursor?: Cursor,
) {
  let rank = 0,
    total = 0,
    offset = 0;
  const candidates = data
    .flatMap(({ serverId, value }) => {
      rank += value.rank;
      total += value.total;
      offset += value.offset;
      const items = value.items ?? [];
      if (
        cursor &&
        items.some(
          (t) => t.id === cursor.thread.id && time(t) === time(cursor.thread),
        )
      ) {
        // Server ID breaks ties between identical local IDs on two servers.
        if (cursor.direction === "next")
          rank -= Number(serverId > cursor.serverId);
        else rank += Number(serverId < cursor.serverId);
      }
      return items.map((thread) => ({ serverId, thread }));
    })
    .sort(order);
  const count = Math.max(1, Math.ceil(total / pageSize));
  const page = Math.min(
    count - 1,
    Math.max(
      0,
      Math.floor((rank - Number(cursor?.direction === "previous")) / pageSize),
    ),
  );
  const start = page * pageSize - offset;
  return {
    page,
    count,
    total,
    rows: candidates.slice(start, start + pageSize),
  };
}

export function useThreadPages(
  profileKey: string,
  selected?: Row,
  route?: string,
) {
  const target =
    route ??
    (selected && JSON.stringify([selected.serverId, selected.thread.id]));
  const [position, set] = useState<{
    profileKey: string;
    cursor: Cursor;
    manual?: string;
  }>();
  const cursor =
    position?.profileKey === profileKey ? position.cursor : undefined;
  const list = useWorkspaceWatch(
    threadPage,
    cursor
      ? {
          limit: pageSize,
          anchor_time: cursor.thread.updated_at,
          anchor_id: cursor.thread.id,
          inclusive: cursor.direction === "next",
        }
      : { limit: pageSize },
  );
  const result = mergePages(list.data, cursor);
  const prior = useWhileLoading(profileKey, result, list.isLoading);
  const answered = new Set(
    [...list.data, ...list.errors].map((item) => item.serverId),
  );
  const retained = list.isLoading
    ? prior.rows.filter((row) => !answered.has(row.serverId))
    : [];
  const display = retained.length
    ? {
        ...prior,
        rows: [...result.rows, ...retained].sort(order).slice(0, pageSize),
      }
    : result;
  // Keep the subscription while the selection is visible, including the
  // interval before its get watch has delivered a fresh timestamp.
  useLayoutEffect(() => {
    if (!target) {
      if (cursor && !position?.manual) set(undefined);
      return;
    }
    if (!selected || list.isLoading || position?.manual === target) return;
    if (
      result.rows.some(
        (r) =>
          r.serverId === selected.serverId &&
          r.thread.id === selected.thread.id,
      )
    ) {
      if (position?.manual && cursor) set({ profileKey, cursor });
      return;
    }
    if (
      cursor?.direction === "at" &&
      cursor.serverId === selected.serverId &&
      cursor.thread.id === selected.thread.id &&
      cursor.thread.updated_at === selected.thread.updated_at
    )
      return;
    set({ profileKey, cursor: { ...selected, direction: "at" } });
  }, [
    profileKey,
    position,
    target,
    selected,
    list.isLoading,
    cursor,
    result.rows,
  ]);
  function change(step: -1 | 1) {
    const edge = result.rows.at(step === 1 ? -1 : 0);
    if (edge)
      set({
        profileKey,
        manual: target ?? "home",
        cursor: { ...edge, direction: step === 1 ? "next" : "previous" },
      });
  }
  const projects = result.rows.map(({ serverId, thread }) => ({
    serverId,
    cwd: thread.cwd,
  }));
  for (const { serverId, value } of list.data)
    for (const cwd of value.projects ?? []) projects.push({ serverId, cwd });
  return {
    ...list,
    ...display,
    change,
    projects: projects
      .filter(
        (p, i) =>
          projects.findIndex(
            (other) => other.serverId === p.serverId && other.cwd === p.cwd,
          ) === i,
      )
      .slice(0, 4),
  };
}
