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
import { useRevision, useSnapshot, useHidden } from "./live";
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
  const { profileId } = useConnection(serverId);
  return available ? (
    <GoalSection
      key={JSON.stringify([serverId, profileId, agent])}
      agent={agent}
      serverId={serverId}
    />
  ) : null;
}

function GoalSection({ agent, serverId }: { agent: string; serverId: string }) {
  const [unconfirmed, warn] = useState(false);
  const writing = useRef(false);
  const { status } = useConnection(serverId);
  const online = status === "connected";
  const { reload, refresh, ready, error, restart } = useRevision(
    serverId,
    online,
  );
  const current = useQuery(goal, { agent, reload }, { serverId });
  const tasks = useQuery(taskList, { assignee: agent, reload }, { serverId });
  const snapshot = useSnapshot(agent, current, online);
  const rows = useSnapshot(agent, tasks, online);
  const pinGoal = useMutation(pin, { serverId });
  const resetGoal = useMutation(reset, { serverId });
  const pending = pinGoal.isPending || resetGoal.isPending;
  const busy =
    pending ||
    !ready ||
    !current.data ||
    !tasks.data ||
    current.stale ||
    tasks.stale;
  const hidden = useHidden(
    online,
    ready && !!current.data && !!tasks.data,
    error,
    current.error,
    tasks.error,
  );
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
      refresh();
    }
  }

  if (
    hidden ||
    (online && (error || current.error || tasks.error)) ||
    (current.data && current.data.agent !== agent)
  )
    return (
      <ValidationMessage>
        Could not load the task goal for {agent}.{" "}
        <Button
          type="button"
          disabled={status !== "connected" || pending}
          onClick={() => {
            if (error) restart();
            refresh();
          }}
        >
          Retry
        </Button>
      </ValidationMessage>
    );
  if (!snapshot || !rows) return <Skeleton label="Loading task goal…" />;
  return (
    <>
      <TaskGoal
        agent={agent}
        rows={rows}
        current={snapshot.key}
        pinned={snapshot.pinned}
        paused={!!snapshot.paused}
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
