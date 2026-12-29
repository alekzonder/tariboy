import { useContext, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ChevronDown, MessagesSquare, Play } from "lucide-react";
import {
  Button,
  Choice,
  Panel,
  Skeleton,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  serverName,
  useConnection,
  useServers,
  useWatch,
  useMutation,
  useQuery,
  useRpcClient,
} from "@tariboy/ui-sdk";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { harnessInspect, threadGet } from "../api";
import { Thread, ThreadPanel } from "../conversation";
import { rejected, useDraft } from "../delivery";
import { useEnvironment } from "../environment";
import { ActionError, type DecisionActions } from "../permissions";
import { useAgentActions, AgentControls, ResetSession } from "./actions";
import { agentState, type AgentRow } from "./activity";
import { iterationRespond } from "./api";
import {
  AgentInspector,
  HistoryList,
  IterationView,
  RunDetails,
  threadName,
  shortId,
} from "./history";
import { AgentSettings } from "./settings";
import "./thread.css";

type Props = { row: AgentRow };
export function AgentConversation({ row }: Props) {
  const { profileId, status } = useConnection(row.serverId);
  if (!profileId) return <p>Reconnect to view this agent.</p>;
  return (
    <Workspace
      key={JSON.stringify([row.serverId, profileId, row.value.agent.name])}
      row={{ ...row, stale: row.stale || status !== "connected" }}
    />
  );
}

function Workspace({ row }: Props) {
  const {
    serverId,
    value: { agent, latest },
  } = row;
  const { name } = agent;
  const server = serverName(useServers(), serverId);
  const inspector = useContext(AgentInspector);
  const [panel, show] = useState<
    "Threads" | "Run history" | "Details" | "View logs" | "Settings"
  >();
  const [threads, pageThreads] = useState<string[]>([]);
  const [runs, pageRuns] = useState<string[]>([]);
  const [runId, inspect] = useState<string>();
  const [selected, select] = useState<string>();
  const [source, choose] = useState<string>();
  const [reset, confirmReset] = useState<string>();
  const [uncertain, warn] = useState(false);
  function unknown() {
    warn(true);
    pageRuns([]);
    show("Run history");
  }
  const actions = useAgentActions(row, unknown);
  const { running, conflict } = actions;
  const bound =
    agent.session_policy === "persistent" ? agent.current_thread_id : undefined;
  const latestId = latest?.thread_id ?? bound;
  const id = selected ?? latestId;
  const past = !!id && id !== latestId;
  const live = running && !past;
  const first = !id && !latest;
  const watch = useWatch(
    threadGet,
    { id: id ?? "" },
    { serverId: id ? serverId : "" },
  );
  // Activity can recover a completion that the thread watch missed.
  const missed = !live && !!latest && watch.data?.run_id === latest.id;
  const refresh = useQuery(
    threadGet,
    { id: id ?? "" },
    { serverId: missed ? serverId : "" },
  );
  const {
    data: current,
    stale,
    error,
  } = !id ? {} : missed && refresh.data ? refresh : watch;
  const thread =
    current?.agent === name && current.id === id ? current : undefined;
  const process = ["exec", "tmux"].includes(
    thread?.execution_mode ??
      latest?.execution_mode ??
      agent.execution_mode ??
      "",
  );
  const run = thread?.iteration_id ?? (!past ? latest?.id : undefined);
  const canFork =
    !!thread?.session_id &&
    !process &&
    thread.status !== "lost" &&
    agent.harness === thread.harness &&
    (!thread.digest || thread.digest === agent.digest);
  const fork = !!source && source === id && canFork && !running && !conflict;
  const fresh = !first && !running && !conflict && (!bound || bound !== id);
  const destination = bound ? "Saved thread" : "New thread";
  const draftKey = fork ? "fork/" + id : (live ? id : bound) || "agent/" + name;
  const [draft, setDraft, restoring] = useDraft(serverId, draftKey);
  const waiting =
    !!id &&
    (!thread ||
      (live &&
        (thread.run_id !== latest?.id || thread.reason === "canceled")) ||
      (!live && !!thread.run_id));
  const disabled =
    actions.blocked ||
    !!restoring ||
    uncertain ||
    !!error ||
    !!stale ||
    waiting;
  const env = useEnvironment({
    serverId,
    agent,
    cwd: agent.cwd ?? "",
    harness: agent.harness,
    draft,
    setDraft,
    draftKey,
    threadId: fork ? undefined : live ? id : bound,
    exportId: id,
    exportDigest: thread?.digest ?? latest?.digest,
    activity: latest?.id + ":" + latest?.status,
    live,
    disabled,
  });
  const { steer, decisions } = useLive(
    row,
    live && !disabled ? thread : undefined,
    unknown,
  );
  const close = () => show(undefined);
  const settings = () => show("Settings");
  function view(target?: string) {
    select(target === latestId ? undefined : target);
    if (!target || target === latestId) pageThreads([]);
    choose(undefined);
    close();
  }
  function start(saved = false) {
    if (disabled || running || conflict || (past && !fork)) return;
    if (fork) {
      void actions.fork(id!, draft.trim())?.then((ok) => {
        if (ok) {
          setDraft((text) => (text === draft ? "" : text));
          view();
        }
      });
      return;
    }
    env.prepare(async (environment) => {
      const sent = await actions.run(saved ? "" : draft.trim(), environment);
      if (!sent) return;
      env.clear();
      if (!saved) setDraft((text) => (text === draft ? "" : text));
      view();
    });
  }
  const list = (
    <HistoryList
      serverId={serverId}
      name={name}
      cursor={threads}
      move={pageThreads}
      selected={id}
      select={view}
    />
  );
  const logs = () => {
    inspect(run);
    show("View logs");
  };
  const state = row.stale ? "Stale" : agentState(row);
  const target = JSON.stringify([
    latest?.id,
    latest?.status,
    agent.current_thread_id,
    agent.session_id,
    agent.saved_session?.id,
    agent.running,
    agent.digest,
  ]);
  const readOnly = row.stale ? (
    "Agent status unavailable. Waiting for fresh data."
  ) : past && !fork ? (
    <>
      {running ? "The agent is working in another thread." : "Previous thread"}
      {!running && !conflict && canFork && (
        <Button variant="outlined" onClick={() => choose(id)}>
          Continue from here
        </Button>
      )}
      <Button onClick={() => view()}>
        {running ? "View active thread" : "View latest thread"}
      </Button>
    </>
  ) : live ? (
    process ? (
      "This process does not accept follow-ups."
    ) : steer && thread?.request_id ? undefined : thread?.harness ===
      "claude" ? (
      "Claude Code can accept instructions after this iteration."
    ) : (
      "Waiting for an iteration that accepts follow-ups."
    )
  ) : (
    conflict && (
      <>
        {conflict}
        <Button
          variant="outlined"
          disabled={actions.blocked}
          onClick={() => confirmReset(target)}
        >
          Reset session
        </Button>
      </>
    )
  );
  const output = first ? null : (!id || process) && run ? (
    <div className="messages" role="region" aria-label="Conversation">
      <div className="column">
        <IterationView
          key={run}
          serverId={serverId}
          id={run}
          name={name}
          past={past}
        />
      </div>
    </div>
  ) : undefined;
  const conversation =
    error && !thread ? (
      <ActionError server={server} error={error} />
    ) : current && !thread ? (
      <ValidationMessage>Thread unavailable.</ValidationMessage>
    ) : id && !thread ? (
      <Skeleton label="Loading conversation…" />
    ) : (
      <ThreadPanel.Provider value={row.stale ? undefined : { open: settings }}>
        <Thread
          key={id ?? name}
          agent={{
            serverId,
            server,
            thread: thread ?? {
              id: "agent/" + name,
              agent: name,
              status: "new",
              harness: agent.harness,
              model: agent.model,
              effort: agent.effort,
              cwd: agent.cwd ?? "",
              created_at: "",
              updated_at: "",
              resume: "unsupported",
              history: "unsupported",
            },
            env: fork ? undefined : env,
            output,
            unknown,
            draft,
            setDraft,
            paused: disabled,
            readOnly,
            cancel: actions.cancel,
            decisions: live ? decisions : undefined,
            start: running ? undefined : () => start(),
          }}
        />
      </ThreadPanel.Provider>
    );
  const title = thread
    ? threadName(thread)
    : first
      ? "New thread"
      : id
        ? "Loading thread…"
        : "Run output";
  return (
    <div className="agent-work agent-thread">
      <div className="agent-bar">
        <Button
          className="thread-switch"
          disabled={first}
          title={title}
          aria-label={"Threads: " + title}
          onClick={() => show("Threads")}
        >
          <MessagesSquare aria-hidden />
          <strong>{title}</strong>
          {!first && <ChevronDown aria-hidden />}
        </Button>
        <small className="agent-state" data-value={state}>
          {state}
        </small>
        <AgentControls
          key={target}
          row={row}
          actions={actions}
          settings={settings}
          reset={() => confirmReset(target)}
          history={() => {
            pageRuns([]);
            show("Run history");
          }}
          logs={run ? logs : undefined}
          saved={
            !past && !first && !running && !conflict && !fork
              ? () => start(true)
              : undefined
          }
          disabled={disabled || env.blocked}
        />
      </div>
      {reset === target && (
        <ResetSession actions={actions} close={() => confirmReset(undefined)} />
      )}
      {inspector?.target &&
        createPortal(
          <>
            <strong>Threads</strong>
            {list}
          </>,
          inspector.target,
        )}
      {panel === "Settings" && !row.stale ? (
        <AgentSettings initial={agent} serverId={serverId} close={close} />
      ) : (
        panel &&
        panel !== "Settings" && (
          <Panel
            title={panel === "Details" ? "Run #" + shortId(runId!) : panel}
            close={close}
          >
            {panel === "Threads" ? (
              list
            ) : panel === "Run history" ? (
              <HistoryList
                runs
                serverId={serverId}
                name={name}
                cursor={runs}
                move={pageRuns}
                select={(id) => {
                  inspect(id);
                  show("Details");
                }}
              />
            ) : (
              runId && (
                <RunDetails
                  serverId={serverId}
                  name={name}
                  id={runId}
                  logs={panel === "View logs"}
                  history={() => show("Run history")}
                  view={view}
                  toggle={() =>
                    show(panel === "Details" ? "View logs" : "Details")
                  }
                />
              )
            )}
          </Panel>
        )
      )}
      {uncertain && (
        <div className="agent-return">
          <ValidationMessage>
            Delivery status unknown. Check history before trying again.
          </ValidationMessage>
          <Button onClick={() => warn(false)}>Dismiss</Button>
        </div>
      )}
      {actions.error && <ActionError server={server} error={actions.error} />}
      {first ? (
        <div className="studio-start">
          <div className="studio-center">
            <h1>What should {name} work on?</h1>
            {conversation}
            {!conflict && (
              <Button
                className="saved-task"
                disabled={disabled || env.blocked}
                onClick={() => start(true)}
              >
                <Play aria-hidden />
                Run with saved instructions
              </Button>
            )}
          </div>
        </div>
      ) : (
        <div className="agent-chat">
          {conversation}
          {!readOnly && thread && fresh && (
            <div className="destination">
              {past ? (
                <Button onClick={() => choose(undefined)}>Cancel</Button>
              ) : (
                canFork && (
                  <Choice
                    className="picker"
                    label="Next message"
                    value={fork ? "Continue from here" : destination}
                    options={[destination, "Continue from here"]}
                    change={(value) =>
                      choose(value === "Continue from here" ? id : undefined)
                    }
                  />
                )
              )}
              <span>
                {fork
                  ? "New thread with this conversation’s context"
                  : bound
                    ? "Continues the saved thread"
                    : "Starts without previous messages"}
              </span>
            </div>
          )}
          {run && thread?.status === "failed" && (
            <Button className="failure-log" onClick={logs}>
              View logs
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

function useLive(
  row: AgentRow,
  thread: CoreThreadGetResult | undefined,
  unknown: () => void,
) {
  const {
    serverId,
    value: { agent, latest },
  } = row;
  const id = thread?.id;
  const run = latest?.id;
  const harness = thread?.harness ?? agent.harness;
  const inspect = useQuery(
    harnessInspect,
    { name: harness, mode: "session", cwd: thread?.cwd, model: thread?.model },
    {
      serverId:
        !thread || harness === "claude" || harness === "codex" ? "" : serverId,
    },
  );
  const steer =
    harness === "codex" ||
    (harness !== "claude" &&
      inspect.data?.Steering === "supported" &&
      !inspect.stale);
  const rpc = useRpcClient(serverId);
  const respond = useMutation(iterationRespond, { serverId });
  function matches(t?: CoreThreadGetResult) {
    return (
      !!t &&
      t.id === id &&
      t.run_id === run &&
      t.agent === agent.name &&
      t.reason !== "canceled"
    );
  }
  const live = useRef<CoreThreadGetResult | undefined>(undefined);
  useLayoutEffect(() => {
    live.current = thread;
    return () => {
      live.current = undefined;
    };
  }, [thread]);
  if (!thread || !run || !id) return { steer };
  const sameRequest = (t?: CoreThreadGetResult) =>
    matches(t) && t?.request_id === thread.request_id;
  const refresh = async () => {
    const fresh = await threadGet.bind(rpc)({ id });
    return sameRequest(fresh) ? fresh : { ...fresh, permissions: [] };
  };
  const decisions: DecisionActions = {
    refresh,
    isPending: respond.isPending,
    async respond({ permission, choice }) {
      const fresh = await refresh();
      const pending = (t?: CoreThreadGetResult) =>
        t?.permissions?.some(
          (p) =>
            p.PermissionID === permission &&
            p.Options?.some((o) => o.id === choice),
        );
      if (
        !sameRequest(live.current) ||
        !pending(live.current) ||
        !pending(fresh)
      )
        throw Error("Permission is no longer pending.");
      try {
        return await respond.mutate({ id: run, permission, choice });
      } catch (error) {
        if (!rejected(error)) unknown();
        throw error;
      }
    },
  };
  return { steer, decisions };
}
