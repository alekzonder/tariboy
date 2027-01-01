import type { RpcClient, CallOptions } from "@tariboy/client";
import {
  createCoreClient,
  type CoreAgentListResult,
} from "@tariboy/core-client";
import { createTasksClient, version } from "@tariboy/tasks-client";

type Page = { offset: number; limit: number };
// RPC byte limits can truncate a non-final page.
export async function pages<T>(
  read: (page: Page) => Promise<T[] | null>,
  key: (row: T) => string | bigint,
) {
  const rows: T[] = [];
  const seen = new Set<string | bigint>();
  for (;;) {
    const page = await read({ offset: rows.length, limit: 100 });
    if (!page?.length) return rows;
    for (const row of page) {
      const id = key(row);
      if (seen.has(id))
        throw new DOMException(
          "Tasks changed during loading. Refresh and try again.",
          "AbortError",
        );
      seen.add(id);
      rows.push(row);
    }
  }
}
export const taskList = {
  method: "tasks.items.list",
  version,
  bind:
    (rpc: RpcClient) =>
    (
      { assignee }: { reload?: number; assignee?: string },
      options?: CallOptions,
    ) => {
      const { list } = createTasksClient(rpc).items;
      return pages(
        (page) => list({ ...page, assignee }, options),
        (r) => r.key,
      );
    },
};
export const agentsList = {
  method: "core.agent.list",
  version: "1.13.0",
  bind: (rpc: RpcClient) => {
    const { list } = createCoreClient(rpc).core.agent;
    return Object.assign(
      (_: { retry: number }, options?: CallOptions) => list({}, options),
      {
        watch: (
          _: { retry: number },
          next: (value: CoreAgentListResult) => void,
          error: (e: Error) => void,
        ) => list.watch({}, next, error),
      },
    );
  },
};

const labels: Record<string, string> = {
  open: "Open",
  in_progress: "In progress",
  waiting: "Waiting",
  waiting_subtasks: "Waiting for subtasks",
  done: "Done",
  cancelled: "Cancelled",
};
export function statusLabel(status: string) {
  return labels[status] ?? status;
}
export function statusCode(label: string) {
  const code = Object.keys(labels).find((key) => labels[key] === label);
  if (!code) throw Error("Unknown task status");
  return code;
}
export async function changeGrants(
  before: string[],
  after: string[],
  write: (operation: "add" | "remove", agent: string) => Promise<unknown>,
) {
  for (const agent of before)
    if (!after.includes(agent)) await write("remove", agent);
  for (const agent of after)
    if (!before.includes(agent)) await write("add", agent);
}
export const queueList = {
  method: "tasks.items.queues",
  version,
  bind: (rpc: RpcClient) => (_: { reload: number }, options?: CallOptions) => {
    const { queues } = createTasksClient(rpc).items;
    return pages(
      (page) => queues(page, options),
      (r) => r.prefix,
    );
  },
};
export const discussion = {
  method: "tasks.items.comments",
  version,
  bind:
    (rpc: RpcClient) =>
    ({ key }: { key: string; reload: number }, options?: CallOptions) => {
      if (!key) return Promise.resolve([]);
      const { comments } = createTasksClient(rpc).items;
      return pages(
        (page) => comments({ key, ...page }, options),
        (r) => r.id,
      );
    },
};
