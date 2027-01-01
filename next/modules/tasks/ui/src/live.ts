import { useState, useLayoutEffect, useRef } from "react";
import {
  diagnosticFields,
  useWatch,
  useWhileLoading,
  type ReadResult,
} from "@tariboy/ui-sdk";
import {
  createTasksClient,
  version,
  type ItemsRevisionResult,
  type SchemaTasksItemsComment as Comment,
} from "@tariboy/tasks-client";
import {
  ConnectionError,
  RpcError,
  HttpError,
  type CallOptions,
  type RpcClient,
} from "@tariboy/client";

import type { Task } from "./data";

const revisions = {
  method: "tasks.items.revision",
  version,
  bind: (rpc: RpcClient) => {
    const { revision } = createTasksClient(rpc).items;
    return Object.assign(
      (_: { retry: number }, options?: CallOptions) => revision({}, options),
      {
        watch: (
          _: { retry: number },
          next: (value: ItemsRevisionResult) => void,
          error: (error: Error) => void,
        ) => revision.watch({}, next, error),
      },
    );
  },
};

export function useRevision(serverId: string, online: boolean) {
  const [retry, subscribe] = useState(0);
  const watch = useWatch(revisions, { retry }, { serverId });
  const token =
    online && !watch.stale && !watch.error ? watch.data?.revision : undefined;
  const [previous, remember] = useState(token);
  const [reload, setReload] = useState(0);
  const refresh = () => setReload((n) => n + 1);
  // A fresh subscription must invalidate reads even when its first UUID repeats.
  if (token !== previous) {
    remember(token);
    if (token) refresh();
  }
  return {
    reload,
    refresh,
    retry,
    restart: () => subscribe((n) => n + 1),
    ready: !!token,
    error: watch.error,
  };
}

function transient(error: Error | null) {
  return (
    error instanceof ConnectionError ||
    (error instanceof RpcError &&
      (error.code === -32000 ||
        (error.code === -32010 &&
          diagnosticFields(error.data).Code === "tasks.internal_error"))) ||
    (error instanceof DOMException &&
      ["TimeoutError", "AbortError"].includes(error.name)) ||
    (error instanceof HttpError &&
      (error.status >= 500 || [408, 429].includes(error.status)))
  );
}

// A later disconnect must never restore a snapshot hidden after a denial.
export function useHidden(
  online: boolean,
  ready: boolean,
  ...errors: (Error | null)[]
) {
  const [hidden, hide] = useState(false);
  if (online && errors.some((error) => error && !transient(error))) {
    if (!hidden) hide(true);
    return true;
  }
  if (ready && hidden) hide(false);
  return hidden;
}

export function useSnapshot<T>(
  key: string,
  read: ReadResult<T>,
  online: boolean,
) {
  return useWhileLoading(
    key,
    read.data,
    !online || read.isLoading || transient(read.error),
  );
}

export type Update = {
  key: string;
  time: string;
  from?: string;
  to: string;
  summary: string;
  announcementId: string;
  movement?: string;
};
function describe(
  row: Task,
  before: Task | undefined,
  delta: number,
  comment?: Comment,
) {
  const key = row.key;
  if (before && before.status !== row.status)
    return {
      from: before.status,
      to: row.status,
      summary:
        key + " changed from " + before.status + " to " + row.status + ".",
    };
  if (before && before.importance !== row.importance) {
    const from = "Importance " + String(before.importance ?? 0);
    const to = String(row.importance ?? 0);
    const movement = delta
      ? (delta > 0 ? "↑ " : "↓ ") +
        Math.abs(delta) +
        (Math.abs(delta) === 1 ? " place" : " places")
      : undefined;
    return {
      from,
      to,
      movement,
      summary:
        key +
        " importance changed from " +
        String(before.importance ?? 0) +
        " to " +
        to +
        ".",
    };
  }
  if (comment)
    return {
      to: comment.author + " commented",
      summary: key + " has a new comment.",
    };
  const to = before ? "Updated" : "Created";
  return { to, summary: key + " " + to.toLowerCase() + "." };
}

type Snapshot = {
  queue: string;
  group: Task[];
  selected?: string;
  notes: Comment[];
};
export function useLatestChange(
  snapshot: Snapshot | undefined,
  ready: boolean,
  online: boolean,
) {
  const previous = useRef<Snapshot | undefined>(undefined);
  const disconnected = useRef(false);
  const [change, setChange] = useState<Update>();
  useLayoutEffect(() => {
    if (!snapshot) {
      previous.current = undefined;
      setChange(undefined);
      return;
    }
    if (!online) {
      disconnected.current = true;
      setChange(undefined);
    }
    if (!ready) return;
    const before = previous.current;
    previous.current = snapshot;
    const reconnected = disconnected.current;
    disconnected.current = false;
    const { queue, group, selected, notes } = snapshot;
    if (!before || before.queue !== queue) {
      setChange(undefined);
      return;
    }
    const comment =
      before.selected === selected && notes.length > before.notes.length
        ? notes.at(-1)
        : undefined;
    if (!comment && before.group === group && !reconnected) return;
    const old = new Map(before.group.map((row) => [row.key, row]));
    const changed = group.filter(
      (row) =>
        !old.has(row.key) ||
        old.get(row.key)?.version !== row.version ||
        (row.key === selected && comment),
    );
    const row = changed.find((row) => row.key === selected) ?? changed[0];
    if (!row) {
      if (reconnected) setChange(undefined);
      return;
    }
    const original = old.get(row.key);
    const delta = original
      ? before.group.indexOf(original) - group.indexOf(row)
      : 0;
    const newComment = row.key === selected ? comment : undefined;
    const info = describe(row, original, delta, newComment);
    setChange({
      ...info,
      key: row.key,
      announcementId: `${row.key}:${row.version}:${newComment?.id ?? ""}`,
      time: new Date().toLocaleTimeString([], {
        hour: "2-digit",
        minute: "2-digit",
      }),
      summary: reconnected
        ? "Back online. " + row.key + " updated."
        : info.summary,
    });
  }, [snapshot, ready, online]);
  return change;
}
