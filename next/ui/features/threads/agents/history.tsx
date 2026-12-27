import { createContext, useState } from "react";
import {
  Button,
  Info,
  Journal,
  ListItem,
  Skeleton,
  ValidationMessage,
} from "@tariboy/design-system";
import { useQuery, useWatch } from "@tariboy/ui-sdk";
import type { CoreIterationGetResult as Iteration } from "@tariboy/core-client";
import { Item } from "../conversation";
import {
  iterationGet,
  iterationHistory,
  iterationList,
  iterationLogs,
  iterationOutput,
} from "./api";

export const AgentInspector = createContext<
  { target: HTMLElement | null; toggle: () => void } | undefined
>(undefined);

type Target = { serverId: string; id: string };
function Logs({ serverId, id }: Target) {
  const { data, error, isLoading } = useQuery(
    iterationLogs,
    { id },
    { serverId },
  );
  if (error)
    return (
      <ValidationMessage>
        Could not load journal. {error.message}
      </ValidationMessage>
    );
  return isLoading ? (
    <Skeleton label="Loading journal…" />
  ) : (
    <Journal>{data || "No log entries."}</Journal>
  );
}

function Details({ serverId, id }: Target) {
  const { data: run, error } = useWatch(iterationGet, { id }, { serverId });
  if (error) return <ValidationMessage>{error.message}</ValidationMessage>;
  if (!run) return <Skeleton label="Loading iteration…" />;
  return (
    <Info
      rows={{
        Status: run.status,
        Trigger: run.trigger,
        Started: run.started_at,
        Ended: run.ended_at || "—",
        Digest: run.digest,
        Harness: run.harness || "—",
        Mode: run.execution_mode || "—",
        Model: run.model || "Default",
        Effort: run.effort || "Default",
        Permissions: run.permission_mode || "Default",
        Session: run.session_policy || "—",
        Directory: run.cwd || "—",
        ...(run.error_message && { Error: run.error_message }),
        ...(run.reason && { Reason: run.reason }),
        ...(run.delivery && { Delivery: run.delivery }),
      }}
    />
  );
}

export function AgentHistory({
  serverId,
  name,
  selected,
  select,
  latest,
}: {
  serverId: string;
  name: string;
  selected?: string;
  select: (id?: string) => void;
  latest?: string;
}) {
  const [tab, change] = useState("Iterations");
  const [cursors, page] = useState<string[]>([]);
  const after = cursors.at(-1);
  const { data, error, isLoading } = useWatch(
    iterationList,
    after ? { name, after } : { name },
    { serverId },
  );
  const last = data?.at(-1)?.id;
  const current = latest ?? (!after ? data?.[0]?.id : undefined);
  const id = selected ?? current;
  return (
    <div className="agent-history">
      <div className="agent-tabs">
        {["Iterations", "Details", "Logs"].map((t) => (
          <Button
            key={t}
            aria-pressed={tab === t}
            disabled={!id && t !== "Iterations"}
            onClick={() => change(t)}
          >
            {t}
          </Button>
        ))}
      </div>
      {tab === "Iterations" ? (
        <>
          {error && (
            <ValidationMessage>
              Could not load history. {error.message}
            </ValidationMessage>
          )}
          {isLoading && <Skeleton label="Loading iterations…" />}
          {after && (
            <Button onClick={() => page(cursors.slice(0, -1))}>
              Newer iterations
            </Button>
          )}
          {data?.map((run) => (
            <ListItem
              key={run.id}
              active={run.id === id}
              onClick={() => select(run.id === current ? undefined : run.id)}
            >
              <strong>#{run.id}</strong> <span>{run.status}</span>
              <small>
                {run.trigger} · {run.started_at}
              </small>
            </ListItem>
          ))}
          {!data?.length && !error && !isLoading && (
            <p>{after ? "No older iterations." : "No iterations yet."}</p>
          )}
          {last && (
            <Button onClick={() => page([...cursors, last])}>
              Older iterations
            </Button>
          )}
        </>
      ) : (
        id && (
          <>
            <strong>Iteration #{id}</strong>
            {tab === "Details" ? (
              <Details serverId={serverId} id={id} />
            ) : (
              <Logs serverId={serverId} id={id} />
            )}
          </>
        )
      )}
    </div>
  );
}

function Transcript({
  serverId,
  run,
  past,
}: {
  serverId: string;
  run: Iteration;
  past: boolean;
}) {
  const { id } = run;
  const { data, error, isLoading } = useQuery(
    iterationHistory,
    { id },
    { serverId },
  );
  const [expanded] = useState(() => new Set<string>());
  if (isLoading) return <Skeleton label="Loading history…" />;
  // A persistent harness may only supply the whole session, including later iterations.
  const events = data?.events?.filter(
    (e) =>
      ["user", "message", "tool", "error", "plan"].includes(e.Kind) &&
      (!past ||
        data.scope === "iteration" ||
        (!!run.turn_id && e.RequestID === run.turn_id)),
  );
  return (
    <>
      {data && <small>History scope · {data.scope}</small>}
      {events?.length ? (
        events.map((item, i) => (
          <Item key={i} id={String(i)} item={item} expanded={expanded} />
        ))
      ) : (
        <>
          <p>
            Iteration history unavailable. Showing the journal. {error?.message}
          </p>
          <Logs serverId={serverId} id={id} />
        </>
      )}
    </>
  );
}

function Output({ serverId, id }: Target) {
  const { data, error, isLoading } = useWatch(
    iterationOutput,
    { id },
    { serverId },
  );
  if (isLoading) return <Skeleton label="Loading output…" />;
  if (data?.text) return <Journal>{data.text}</Journal>;
  return (
    <>
      {error && <ValidationMessage>{error.message}</ValidationMessage>}
      <Logs serverId={serverId} id={id} />
    </>
  );
}

export function IterationView({
  serverId,
  id,
  past,
  name,
}: Target & { past: boolean; name: string }) {
  const { data: run, error } = useWatch(iterationGet, { id }, { serverId });
  if (error)
    return (
      <ValidationMessage>
        Could not load iteration. {error.message}
      </ValidationMessage>
    );
  if (!run) return <Skeleton label="Loading iteration…" />;
  if (run.id !== id || run.agent !== name)
    return <ValidationMessage>Iteration unavailable.</ValidationMessage>;
  return (
    <>
      <strong>
        {run.trigger} · {run.status} · {run.started_at}
      </strong>
      {run.error_message && (
        <ValidationMessage>{run.error_message}</ValidationMessage>
      )}
      {run.status === "running" ? (
        <Output serverId={serverId} id={id} />
      ) : run.execution_mode === "exec" || run.execution_mode === "tmux" ? (
        <Logs serverId={serverId} id={id} />
      ) : (
        <Transcript serverId={serverId} run={run} past={past} />
      )}
    </>
  );
}
