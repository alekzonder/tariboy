import type { RpcClient } from "@tariboy/client";
import type {
  CoreAgentActivityParams,
  CoreAgentActivityResult as Page,
} from "@tariboy/core-client";
import { useWorkspaceWatch, type WatchOperation } from "@tariboy/ui-sdk";
import { threadGet } from "../api";
import { agentActivity } from "./api";

export type AgentRow = {
  serverId: string;
  stale: boolean;
  value: NonNullable<Page["items"]>[number];
  approval?: boolean;
};
type Snapshot = Page & {
  approvals?: string[];
  error?: Error;
  staleAgents?: string[];
};

// Run follow-up reads inside the shared, profile-scoped watch, once per server.
async function readActivity(
  client: RpcClient,
  first: Page,
  signal: AbortSignal,
) {
  const items = [...(first.items ?? [])];
  const approvals: string[] = [];
  const staleAgents: string[] = [];
  let error: Error | undefined;
  try {
    let after = first.next;
    const activity = agentActivity.bind(client);
    while (after && !signal.aborted) {
      const page = await activity({ after }, { signal });
      items.push(...(page.items ?? []));
      after = page.next;
    }
  } catch (e) {
    error = e as Error;
  }
  const active = items.flatMap(({ latest }) =>
    latest?.status === "running" && latest.thread_id ? [latest] : [],
  );
  const get = threadGet.bind(client);
  async function check() {
    while (active.length && !signal.aborted) {
      const run = active.pop()!;
      try {
        const thread = await get({ id: run.thread_id! }, { signal });
        if (thread.id !== run.thread_id || thread.run_id !== run.id)
          staleAgents.push(run.agent);
        else if (thread.permissions?.length) approvals.push(run.id);
      } catch (e) {
        staleAgents.push(run.agent);
        error ??= e as Error;
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, active.length) }, check));
  return { items, revision: first.revision, approvals, staleAgents, error };
}

export function grantsChanged(previous: string[] = [], grants: string[] = []) {
  return (
    previous.length !== grants.length ||
    grants.some((g) => !previous.includes(g))
  );
}

// A newer first page can contradict a scan before its permission reads finish.
function invalidate(snapshot: Snapshot, page?: Page) {
  if (!page || !snapshot.items) return snapshot;
  const newer = new Map(page.items?.map((item) => [item.agent.name, item]));
  const stale = new Set(snapshot.staleAgents);
  let grantsUpdated = false;
  const items = snapshot.items.map((item) => {
    const { agent, latest } = item;
    if (page.next && agent.name > page.next) return item;
    const row = newer.get(agent.name);
    if (
      !row ||
      row.latest?.id !== latest?.id ||
      row.latest?.thread_id !== latest?.thread_id ||
      row.latest?.status !== latest?.status ||
      row.agent.current_thread_id !== agent.current_thread_id ||
      resetReason(row.agent) !== resetReason(agent) ||
      row.agent.running !== agent.running ||
      row.agent.digest !== agent.digest
    ) {
      stale.add(agent.name);
    } else if (grantsChanged(agent.capabilities, row.agent.capabilities)) {
      grantsUpdated = true;
      return row;
    }
    return item;
  });
  return grantsUpdated || stale.size !== (snapshot.staleAgents?.length ?? 0)
    ? { ...snapshot, items, staleAgents: [...stale] }
    : snapshot;
}

const activity: WatchOperation<CoreAgentActivityParams, Snapshot> = {
  ...agentActivity,
  bind(client) {
    const read = agentActivity.bind(client);
    return Object.assign(read.bind(null), {
      async watch(
        params: CoreAgentActivityParams,
        next: (value: Snapshot) => void,
        fail: (error: Error) => void,
      ) {
        const controller = new AbortController();
        const { signal } = controller;
        let pending: Page | undefined;
        let published: Snapshot | undefined;
        let running = false;
        let revision = BigInt(-1);
        // A missed completion must not leave the workspace on a live conversation.
        let timer: ReturnType<typeof setTimeout>;
        signal.addEventListener("abort", () => clearTimeout(timer));
        function checkRunning() {
          if (
            signal.aborted ||
            !published?.items?.some(
              ({ latest }) => latest?.status === "running",
            )
          )
            return;
          timer = setTimeout(async () => {
            const before = revision;
            const page = await read(params, { signal }).catch(() => undefined);
            if (signal.aborted || revision !== before) return;
            if (page && page.revision > revision) void refresh(page);
            else checkRunning();
          }, 5000);
        }
        // A burst during a scan needs only one more pass, using its newest cursor.
        async function refresh(page: Page) {
          if (page.revision <= revision || signal.aborted) return;
          clearTimeout(timer);
          revision = page.revision;
          pending = page;
          if (published) {
            const checked = invalidate(published, page);
            if (checked !== published) {
              published = checked;
              next(checked);
            }
          }
          if (running) return;
          running = true;
          while (pending && !signal.aborted) {
            const first = pending;
            pending = undefined;
            const result = await readActivity(client, first, signal);
            if (signal.aborted) return;
            published = invalidate(result, pending);
            next(published);
          }
          running = false;
          checkRunning();
        }
        const stop = await read.watch(
          params,
          (page) => void refresh(page),
          (error) => {
            controller.abort();
            fail(error);
          },
        );
        return async () => {
          controller.abort();
          await stop();
        };
      },
    });
  },
};
export function useAgentActivity() {
  const { data, errors, isLoading, staleServerIds } = useWorkspaceWatch(
    activity,
    {},
  );
  const rows: AgentRow[] = data.flatMap(({ serverId, value: page }) => {
    const stale = staleServerIds.includes(serverId);
    if (!stale && page.error) errors.push({ serverId, error: page.error });
    return (page.items ?? []).map((value) => {
      const invalid = stale || !!page.staleAgents?.includes(value.agent.name);
      return {
        serverId,
        stale: invalid,
        value,
        approval:
          !invalid && value.latest && page.approvals?.includes(value.latest.id),
      };
    });
  });
  return { rows, loading: isLoading, errors };
}

export function resetReason(agent: AgentRow["value"]["agent"]) {
  if (agent.reset_required)
    return "Session reset required. Reset the session before starting another iteration.";
  if (agent.saved_session && agent.session_policy === "persistent")
    return "Persistent session paused. Restore the saved settings or explicitly reset the session.";
}
export function agentState({ value: { agent, latest }, approval }: AgentRow) {
  if (approval) return "Approval";
  if (resetReason(agent)) return "Reset";
  if (latest?.status === "failed") return "Failed";
  return latest?.status === "running" ? "Working" : "Idle";
}
export function needsYou(row: AgentRow) {
  return ["Approval", "Reset", "Failed"].includes(agentState(row));
}
export function matchesAgent({ value: { agent } }: AgentRow, query: string) {
  return [agent.name, agent.image, agent.cwd, agent.harness]
    .join(" ")
    .toLowerCase()
    .includes(query.trim().toLowerCase());
}
