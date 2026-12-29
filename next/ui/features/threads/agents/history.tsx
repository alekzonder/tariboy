import { Check } from "lucide-react";
import { threadGet, threadList } from "../api";
import { createContext, useLayoutEffect, useRef, useState } from "react";
import {
  Button,
  Info,
  Journal,
  ListItem,
  Skeleton,
  ThreadPagination,
  ValidationMessage,
} from "@tariboy/design-system";
import { useQuery, useWatch } from "@tariboy/ui-sdk";
import type {
  CoreThreadGetResult as Thread,
  CoreIterationGetResult as Iteration,
} from "@tariboy/core-client";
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
function Logs({ serverId, id, retry }: Target & { retry?: () => void }) {
  const { data, error, isLoading } = useQuery(
    iterationLogs,
    { id },
    { serverId },
  );
  if (error)
    return (
      <>
        <ValidationMessage>
          Could not load journal. {error.message}
        </ValidationMessage>
        {retry && (
          <Button variant="outlined" onClick={retry}>
            Retry
          </Button>
        )}
      </>
    );
  return isLoading ? (
    <Skeleton label="Loading journal…" />
  ) : (
    <Journal>{data || "No log entries."}</Journal>
  );
}

function Details({ run }: { run: Iteration }) {
  return (
    <Info
      rows={{
        Run: run.id,
        Thread: run.thread_id ?? "—",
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

const size = 6;
export function shortId(id: string) {
  return id.replace(/^(thread|iter)_/, "").slice(0, 8);
}
function timestamp(stamp: string) {
  return /^\d{4}-\d{2}-\d{2}T/.test(stamp)
    ? new Date(stamp).toLocaleString(undefined, {
        dateStyle: "medium",
        timeStyle: "short",
      })
    : stamp;
}

export function threadName(t: Thread) {
  return (
    t.native_title ||
    (t.title !== t.agent && t.title) ||
    "Thread " + shortId(t.id)
  );
}

export function HistoryList({
  serverId,
  name,
  cursor,
  move,
  selected,
  select,
  retry,
  runs = false,
}: {
  serverId: string;
  name: string;
  cursor: string[];
  move: (ids: string[]) => void;
  selected?: string;
  select: (id: string, button: HTMLButtonElement) => void;
  retry?: () => void;
  runs?: boolean;
}) {
  const after = cursor.at(-1);
  const threads = useWatch(
    threadList,
    { agent: name, scope: "all", before: runs ? undefined : after },
    { serverId },
  );
  const iterations = useWatch(
    iterationList,
    { name, after },
    { serverId: runs ? serverId : "" },
  );
  const { data, error, isLoading } = runs ? iterations : threads;
  const items = (data ?? []).filter((t) => t.agent === name);
  const page = cursor.length;
  function title(id: string) {
    const t = threads.data?.find((t) => t.agent === name && t.id === id);
    return t ? threadName(t) : "Thread " + shortId(id);
  }
  const rows = items.slice(0, size);
  const last = rows.at(-1);
  const list = useRef<HTMLDivElement>(null);
  const paging = useRef(false);
  useLayoutEffect(() => {
    if (!paging.current || isLoading) return;
    paging.current = false;
    list.current?.querySelector("button")?.focus();
  }, [page, isLoading]);
  return (
    <div className="agent-thread-pages">
      <div ref={list} key={page} className="agent-history">
        {error && (
          <div className="inspect-error">
            <ValidationMessage>
              Could not load history. {error.message}
            </ValidationMessage>
            {retry && (
              <Button variant="outlined" onClick={retry}>
                Retry
              </Button>
            )}
          </div>
        )}
        {isLoading && <Skeleton label="Loading history…" />}
        {!error && !isLoading && !items.length && (
          <p>
            {page
              ? "No older entries."
              : runs
                ? "No runs yet."
                : "No threads yet."}
          </p>
        )}
        {rows.map((item) => (
          <ListItem
            key={item.id}
            active={item.id === selected}
            onClick={(event) => select(item.id, event.currentTarget)}
          >
            {"trigger" in item ? (
              <>
                <strong title={item.id}>
                  #{shortId(item.id)} · {item.trigger}
                </strong>
                <span data-status={item.status}>{item.status}</span>
                <small>
                  {timestamp(item.started_at)}
                  {item.thread_id && " · " + title(item.thread_id)}
                </small>
              </>
            ) : (
              <>
                <strong>{threadName(item)}</strong>
                {item.id === selected && <Check aria-hidden />}
                <small>
                  {timestamp(item.updated_at)} · {item.status}
                </small>
              </>
            )}
          </ListItem>
        ))}
      </div>
      <ThreadPagination
        label={runs ? "Run pages" : "Thread pages"}
        page={page}
        count={page + Math.max(1, Math.ceil(items.length / size))}
        more={items.length === 100}
        change={(step) => {
          paging.current = true;
          if (step < 0) move(cursor.slice(0, -1));
          else if (last) move([...cursor, last.id]);
        }}
      />
    </div>
  );
}

function LinkedThread({
  serverId,
  name,
  id,
  view,
}: Target & { name: string; view: (id: string) => void }) {
  const { data: thread } = useWatch(threadGet, { id }, { serverId });
  if (thread && (thread.agent !== name || thread.id !== id))
    return <ValidationMessage>Thread unavailable.</ValidationMessage>;
  return (
    <div className="inspect-thread">
      <small>Thread</small>
      <strong>{thread ? threadName(thread) : shortId(id)}</strong>
      <Button variant="outlined" onClick={() => view(id)}>
        Open thread
      </Button>
    </div>
  );
}

export function RunDetails({
  serverId,
  id,
  name,
  logs,
  view,
  retry,
  toggle,
}: Target & {
  name: string;
  logs: boolean;
  view: (id: string) => void;
  retry: () => void;
  toggle: () => void;
}) {
  const { data: run, error } = useWatch(iterationGet, { id }, { serverId });
  if (error)
    return (
      <>
        <ValidationMessage>{error.message}</ValidationMessage>
        <Button variant="outlined" onClick={retry}>
          Retry
        </Button>
      </>
    );
  if (!run) return <Skeleton label="Loading run…" />;
  if (run.agent !== name || run.id !== id)
    return <ValidationMessage>Run unavailable.</ValidationMessage>;
  return (
    <>
      <h3>
        Run #{shortId(id)}
        {logs && " logs"}
      </h3>
      <dl>
        <dt>Status</dt>
        <dd>{run.status}</dd>
        <dt>Trigger</dt>
        <dd>{run.trigger}</dd>
        <dt>Started</dt>
        <dd>{timestamp(run.started_at)}</dd>
        {run.ended_at && (
          <>
            <dt>Ended</dt>
            <dd>{timestamp(run.ended_at)}</dd>
          </>
        )}
      </dl>
      {run.error_message && (
        <ValidationMessage>{run.error_message}</ValidationMessage>
      )}
      {logs ? (
        <Logs serverId={serverId} id={id} retry={retry} />
      ) : (
        <>
          <div className="inspect-actions">
            {run.thread_id && (
              <LinkedThread
                serverId={serverId}
                name={name}
                id={run.thread_id}
                view={view}
              />
            )}
            <Button onClick={toggle}>View logs</Button>
          </div>
          <details>
            <summary>More details</summary>
            <Details run={run} />
          </details>
        </>
      )}
    </>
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
