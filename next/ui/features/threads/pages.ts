import { useState } from "react";
import type {
  CoreThreadGetResult as Thread,
  CoreThreadPageResult,
} from "@tariboy/core-client";
import { useWorkspaceWatch, useWhileLoading } from "@tariboy/ui-sdk";
import { threadPage } from "./api";

export const pageSize = 20;
type Row = { serverId: string; thread: Thread };
type Cursor = Row & { direction: "at" | "previous" | "next" };
function compare(a: string, b: string) {
  return a < b ? -1 : a > b ? 1 : 0;
}
function time(t: Thread) {
  return t.updated_at.replace(/Z$/, "");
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
  return { page, count, rows: candidates.slice(start, start + pageSize) };
}

export function useThreadPages(profileKey: string, selected?: Row) {
  const [manual, set] = useState<{ target: string; cursor: Cursor }>();
  const target = JSON.stringify([
    profileKey,
    selected?.serverId,
    selected?.thread.id,
  ]);
  if (manual && manual.target !== target) set(undefined);
  const cursor: Cursor | undefined =
    manual?.target === target
      ? manual.cursor
      : selected && { ...selected, direction: "at" };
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
  function change(step: -1 | 1) {
    const edge = result.rows.at(step === 1 ? -1 : 0);
    if (edge)
      set({
        target,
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
