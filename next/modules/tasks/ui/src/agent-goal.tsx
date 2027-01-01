import { useRef, useState } from "react";
import { Button, Skeleton, ValidationMessage } from "@tariboy/design-system";
import { createTasksClient, version } from "@tariboy/tasks-client";
import type { CallOptions, RpcClient } from "@tariboy/client";
import {
  useApiAvailable,
  useConnection,
  useMutation,
  useQuery,
  useSlotContext,
} from "@tariboy/ui-sdk";
import { taskList } from "./api";
import { TaskGoal } from "./task-goal";

const goal = {
  method: "tasks.items.goal",
  version,
  bind:
    (rpc: RpcClient) =>
    ({ agent }: { agent: string; reload: number }, options?: CallOptions) =>
      createTasksClient(rpc).items.goal({ agent }, options),
};
const pin = {
  method: "tasks.items.pin",
  version,
  bind: (rpc: RpcClient) => createTasksClient(rpc).items.pin,
};
const reset = {
  method: "tasks.items.reset",
  version,
  bind: (rpc: RpcClient) => createTasksClient(rpc).items.reset,
};

export function AgentGoal() {
  const { agent, serverId } = useSlotContext("agent.settings.sections");
  const available = useApiAvailable({ serverId, api: "tasks", version });
  return available ? <GoalSection agent={agent} serverId={serverId} /> : null;
}

function GoalSection({ agent, serverId }: { agent: string; serverId: string }) {
  const [reload, refresh] = useState(0);
  const [unconfirmed, warn] = useState(false);
  const writing = useRef(false);
  const { status } = useConnection(serverId);
  const current = useQuery(goal, { agent, reload }, { serverId });
  const tasks = useQuery(taskList, { assignee: agent, reload }, { serverId });
  const pinGoal = useMutation(pin, { serverId });
  const resetGoal = useMutation(reset, { serverId });
  const pending = pinGoal.isPending || resetGoal.isPending;
  const busy =
    pending || status !== "connected" || current.stale || tasks.stale;
  async function change(key?: string) {
    if (busy || writing.current) return;
    writing.current = true;
    warn(false);
    try {
      if (key) await pinGoal.mutate({ agent, key });
      else await resetGoal.mutate({ agent });
    } catch {
      warn(true);
    } finally {
      writing.current = false;
      refresh((n) => n + 1);
    }
  }

  if (
    current.error ||
    tasks.error ||
    (current.data && current.data.agent !== agent)
  )
    return (
      <ValidationMessage>
        Could not load the task goal for {agent}.{" "}
        <Button
          type="button"
          disabled={status !== "connected" || pending}
          onClick={() => refresh((n) => n + 1)}
        >
          Retry
        </Button>
      </ValidationMessage>
    );
  if (!current.data || !tasks.data)
    return <Skeleton label="Loading task goal…" />;
  return (
    <>
      <TaskGoal
        agent={agent}
        rows={tasks.data}
        current={current.data.key}
        pinned={current.data.pinned}
        paused={!!current.data.paused}
        busy={busy}
        onPin={(key) => void change(key)}
        onReset={() => void change()}
      />
      {pending && <span role="status">Saving task goal…</span>}
      {unconfirmed && (
        <ValidationMessage>
          Goal change unconfirmed. Check the latest goal before trying again.
        </ValidationMessage>
      )}
    </>
  );
}
