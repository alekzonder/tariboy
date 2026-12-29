import { useLayoutEffect, useRef, useState } from "react";
import { Button, Skeleton, ValidationMessage } from "@tariboy/design-system";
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
import { useFiles } from "../attachments";
import { useEnvironment } from "../environment";
import { ActionError, type DecisionActions } from "../permissions";
import { useAgentActions, AgentControls, ResetSession } from "./actions";
import type { AgentRow } from "./activity";
import { iterationRespond } from "./api";
import { IterationView, threadName } from "./history";
import { AgentLayout, useAgentHistory } from "./layout";
import { useAgentUploads, useStartUpload } from "./upload";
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
  const history = useAgentHistory();
  const body = useRef<HTMLDivElement>(null);
  const [settings, configure] = useState(false);
  const [selected, select] = useState<string>();
  const navigation = useRef(0);
  const [choice, choose] = useState<{ key: string; mode: "new" | "branch" }>();
  const [reset, confirmReset] = useState<string>();
  const [uncertain, warn] = useState(false);
  function unknown() {
    warn(true);
    history.open("Runs");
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
  const target = JSON.stringify([
    latest?.id,
    latest?.status,
    agent.current_thread_id,
    agent.session_id,
    agent.saved_session?.id,
    agent.running,
    agent.digest,
    agent.session_policy,
  ]);
  const key = JSON.stringify([target, id]);
  const destination =
    !running && !conflict && choice?.key === key ? choice.mode : undefined;
  const fork = destination === "branch" && canFork;
  const fresh = !first && !running && !conflict && !bound;
  // Preserve the live draft under its original thread. A queued manual task
  // has its own key and must survive an automatic Fresh run.
  const [pending, hold, checking] = useDraft(serverId, "pending/" + id);
  const retained = !!id && agent.session_policy === "fresh" && !!pending;
  const draftKey =
    ((live || retained) && id) ||
    (past && destination ? "from/" + id : bound) ||
    "agent/" + name;
  const [draft, setDraft, restoring] = useDraft(serverId, draftKey);
  const cwd = (live ? thread?.cwd : agent.cwd) ?? "";
  const files = useFiles(
    serverId,
    server,
    JSON.stringify([draftKey, agent.cwd ? cwd : ""]),
    cwd,
    !live,
  );
  const content = !!(draft || files.files.length || files.missing);
  useLayoutEffect(() => {
    if (
      !live ||
      !id ||
      restoring ||
      checking ||
      agent.session_policy !== "fresh"
    )
      return;
    if (content !== !!pending) hold(content ? "yes" : "");
  }, [
    live,
    id,
    restoring,
    checking,
    agent.session_policy,
    content,
    pending,
    hold,
  ]);
  useLayoutEffect(() => {
    if (destination) body.current?.querySelector("textarea")?.focus();
  }, [destination]);
  const needsChoice = fresh && !destination && retained && content;
  const supportsAgentThreads = useAgentUploads(serverId);
  const startsProcess = !["", "session"].includes(agent.execution_mode ?? "");
  const unavailable = (live ? process : startsProcess)
    ? "This process does not accept files."
    : !supportsAgentThreads
      ? "Update the server to attach files to an agent conversation."
      : files.unavailable;
  const selection = {
    ...files,
    unavailable,
    blocked: files.blocked || !!(files.files.length && unavailable),
  };
  const waiting =
    !!id &&
    (!thread ||
      (live &&
        (thread.run_id !== latest?.id || thread.reason === "canceled")) ||
      (!live && !!thread.run_id));
  const blocked =
    actions.blocked ||
    !!checking ||
    needsChoice ||
    (destination === "branch" && !canFork) ||
    (destination === "new" && !!bound && !supportsAgentThreads) ||
    !!restoring ||
    uncertain ||
    !!error ||
    !!stale ||
    waiting;
  const upload = useStartUpload({
    files: selection,
    name,
    cwd,
    target: JSON.stringify([key, destination, draft]),
    blocked,
  });
  const disabled = blocked || upload.busy;
  const env = useEnvironment({
    serverId,
    agent,
    cwd: agent.cwd ?? "",
    harness: agent.harness,
    draft,
    setDraft,
    draftKey,
    threadId: destination ? undefined : live ? id : bound,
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
  function view(target?: string) {
    navigation.current++;
    history.close();
    select(target === latestId ? undefined : target);
    choose(undefined);
  }
  function start(saved = false) {
    if (
      disabled ||
      running ||
      conflict ||
      (past && !destination) ||
      selection.blocked ||
      env.blocked
    )
      return;
    if (saved && (files.files.length || needsChoice)) return;
    const origin = navigation.current;
    function done() {
      if (!saved) setDraft((text) => (text === draft ? "" : text));
      if (retained) hold("");
      if (navigation.current !== origin) return;
      view();
    }
    if (fork) {
      void upload
        .send(draft.trim(), (prompt, batch) => actions.fork(id!, prompt, batch))
        .then((ok) => {
          if (ok) done();
        });
      return;
    }
    env.prepare(async (environment) => {
      const sent = await upload.send(
        saved ? "" : draft.trim(),
        (prompt, batch) =>
          actions.run(
            prompt,
            environment,
            batch,
            supportsAgentThreads &&
              !startsProcess &&
              (!bound || destination === "new"),
          ),
      );
      if (!sent) return;
      env.clear();
      done();
    });
  }
  const logs = () => history.open("Logs", run);
  const branch = canFork && (
    <Button
      variant="outlined"
      disabled={
        actions.blocked ||
        uncertain ||
        upload.busy ||
        (!past && env.hasSelection)
      }
      onClick={() => choose({ key, mode: "branch" })}
    >
      Branch from here
    </Button>
  );
  const newThread = (!bound || supportsAgentThreads) && (
    <Button
      variant="outlined"
      disabled={actions.blocked || uncertain || upload.busy}
      onClick={() => choose({ key, mode: "new" })}
    >
      Start new thread
    </Button>
  );
  const readOnly =
    past && !destination ? (
      <>
        {running
          ? "The agent is working in another thread."
          : "Previous thread"}
        {!running && !conflict && !process && (
          <>
            {branch}
            {newThread}
          </>
        )}
        <Button variant="outlined" onClick={() => view()}>
          {running ? "View active thread" : "View latest thread"}
        </Button>
      </>
    ) : live && process ? (
      <>
        <span>This process does not accept follow-ups.</span>
        {run && (
          <Button variant="outlined" onClick={logs}>
            View logs
          </Button>
        )}
        <Button disabled={actions.blocked} onClick={actions.cancel}>
          Cancel run
        </Button>
      </>
    ) : live && !row.stale && (!steer || !thread?.request_id) ? (
      thread?.harness === "claude" ? (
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
  const placeholder = needsChoice
    ? "Choose where to send your draft"
    : fork
      ? "Continue in a new branch"
      : fresh || destination
        ? "Describe a new task"
        : undefined;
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
      <ThreadPanel.Provider
        value={row.stale ? undefined : { open: () => configure(true) }}
      >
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
            placeholder,
            selection,
            uploading: upload.busy,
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
  const controls = (
    <AgentControls
      key={target}
      row={row}
      actions={actions}
      settings={() => configure(true)}
      reset={() => confirmReset(target)}
      history={() => history.open("Runs")}
      logs={run ? logs : undefined}
      saved={
        !past && !first && !running && !conflict && !fork
          ? () => start(true)
          : undefined
      }
      disabled={
        disabled || env.blocked || !!files.files.length || selection.blocked
      }
    />
  );
  function editDraft() {
    actions.clearError();
    warn(false);
    body.current?.querySelector("textarea")?.focus();
  }
  return (
    <AgentLayout
      row={row}
      title={title}
      selected={id}
      past={past}
      live={live}
      controls={controls}
      history={history}
      view={view}
    >
      <div
        ref={body}
        className="agent-body"
        data-first={first}
        data-held={row.stale || uncertain || needsChoice || !!actions.error}
      >
        {first && <h1>What should {name} work on?</h1>}
        {conversation}
        {first && !conflict && (
          <Button
            className="agent-saved"
            disabled={disabled || env.blocked || selection.blocked || content}
            onClick={() => start(true)}
          >
            Run saved instructions
          </Button>
        )}
        {row.stale && (
          <div className="agent-hint" role="status">
            Offline. You can keep writing.
          </div>
        )}
        {uncertain && (
          <div className="agent-hint" role="alert">
            Delivery unconfirmed. Check the history before sending again.
            <Button variant="outlined" onClick={() => history.open("Runs")}>
              Check history
            </Button>
            <Button onClick={editDraft}>I checked the history</Button>
          </div>
        )}
        {actions.error && (
          <div className="agent-hint">
            <ActionError server={server} error={actions.error} />
            {content && (
              <Button variant="outlined" onClick={editDraft}>
                Edit draft
              </Button>
            )}
          </div>
        )}
        {upload.busy && (
          <div className="agent-hint" role="status">
            Uploading files…
          </div>
        )}
        {upload.error && (
          <div className="agent-hint" role="alert">
            {upload.error}
            <Button
              variant="outlined"
              disabled={disabled || selection.blocked || env.blocked}
              onClick={() => start()}
            >
              Retry upload and send
            </Button>
          </div>
        )}
        {!readOnly &&
          thread &&
          !live &&
          (fresh || destination || (bound && bound !== id)) && (
            <div className="agent-hint" role="status">
              {needsChoice
                ? "This run ended. Choose where to send your draft."
                : fork
                  ? "New thread with this conversation’s context"
                  : destination || !bound
                    ? "New thread · Starts without previous messages"
                    : "Continues the saved thread"}
              {needsChoice && newThread}
              {destination ? (
                <Button
                  disabled={upload.busy}
                  onClick={() => choose(undefined)}
                >
                  Cancel
                </Button>
              ) : (
                branch
              )}
            </div>
          )}
        {run && thread?.status === "failed" && (
          <div className="agent-hint">
            <Button variant="outlined" onClick={logs}>
              View logs
            </Button>
          </div>
        )}
      </div>
      {reset === target && (
        <ResetSession actions={actions} close={() => confirmReset(undefined)} />
      )}
      {settings && !row.stale && (
        <AgentSettings
          initial={agent}
          serverId={serverId}
          close={() => configure(false)}
        />
      )}
    </AgentLayout>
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
