import {
  useEnvironment,
  type EnvironmentControls,
} from "../library/environment";
import {
  useContext,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { ChevronDown, History, Play } from "lucide-react";
import {
  Button,
  Composer,
  ComposerArea,
  EmptyState,
  HarnessMark,
  Panel,
  SendButton,
  Session,
  Skeleton,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  serverName,
  useConnection,
  useMutation,
  useQuery,
  useRpcClient,
  useServers,
  useWatch,
} from "@tariboy/ui-sdk";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { harnessInspect, threadGet } from "../api";
import { ConversationView } from "../conversation";
import { harnessName } from "../session";
import { rejected, useDraft } from "../delivery";
import { ActionError } from "../permissions";
import { useThreadConversation } from "../source";
import { AgentControls, useAgentActions } from "./actions";
import { agentState, type AgentRow } from "./activity";
import { iterationRespond } from "./api";
import { AgentHistory, AgentInspector, IterationView } from "./history";
import { EditAgentButton } from "./settings";

type Props = { row: AgentRow };
export function AgentConversation({ row }: Props) {
  const { profileId, status } = useConnection(row.serverId);
  if (!profileId) return <p>Reconnect to view this agent.</p>;
  return (
    <Workspace
      key={JSON.stringify([row.serverId, profileId, row.value.agent.name])}
      row={{ ...row, stale: row.stale || status !== "connected" }}
      profileId={profileId}
    />
  );
}

function Workspace({ row, profileId }: Props & { profileId: string }) {
  const {
    serverId,
    value: { agent, latest },
  } = row;
  const { name } = agent;
  const server = serverName(useServers(), serverId);
  const [selected, select] = useState<string>();
  const [drawer, open] = useState(false);
  const inspector = useContext(AgentInspector);
  const [uncertain, warn] = useState(false);
  const id = selected ?? latest?.id;
  function history() {
    if (!inspector) open(true);
    else inspector.toggle();
  }
  function unknown() {
    warn(true);
    if (!inspector?.target) history();
  }
  const actions = useAgentActions(row, unknown);
  const draftThread =
    actions.running || agent.session_policy !== "persistent"
      ? latest?.thread_id
      : agent.current_thread_id;
  const [draft, setDraft, restoring] = useDraft(
    serverId,
    draftThread || "agent/" + name,
  );
  const ready = !selected && !actions.conflict && !actions.running;
  const disabled = actions.blocked || !!restoring || uncertain;
  const env = useEnvironment({
    serverId,
    agent,
    cwd: agent.cwd ?? "",
    harness: agent.harness,
    draft,
    setDraft,
    draftKey: draftThread || "agent/" + name,
    threadId:
      actions.running || agent.session_policy === "persistent"
        ? draftThread
        : undefined,
    exportId: latest?.thread_id,
    exportDigest: latest?.digest,
    activity: latest?.id + ":" + latest?.status,
    live: actions.running,
    disabled,
  });
  function run() {
    if (ready && !disabled)
      env.prepare(async (environment) => {
        if (await actions.run(draft.trim(), environment)) {
          env.clear();
          setDraft((text) => (text === draft ? "" : text));
        }
      });
  }
  const panel = (
    <AgentHistory
      serverId={serverId}
      name={name}
      selected={selected}
      latest={latest?.id}
      select={(id) => {
        select(id);
        open(false);
      }}
    />
  );
  const state = row.stale ? "Stale" : agentState(row);
  const mode = latest?.execution_mode ?? agent.execution_mode;
  return (
    <div className="agent-work">
      <div className="agent-bar">
        <Button onClick={history} aria-expanded={drawer || !!inspector?.target}>
          <History aria-hidden />
          {id ? "Iteration #" + id : "No iterations"}
          <ChevronDown />
        </Button>
        {!selected && (
          <>
            <small className="agent-state" data-value={state}>
              {state}
            </small>
            <small className="agent-image">
              {agent.image} · {agent.session_policy}
            </small>
            <AgentControls
              key={JSON.stringify([
                latest?.id,
                latest?.status,
                agent.current_thread_id,
                agent.session_id,
                agent.saved_session?.id,
                agent.running,
                agent.digest,
              ])}
              row={row}
              actions={actions}
            />
            <EditAgentButton row={row} />
            {ready && (
              <Button
                variant="outlined"
                disabled={disabled || env.blocked}
                onClick={() => void run()}
              >
                <Play />
                Run now
              </Button>
            )}
          </>
        )}
      </div>
      {inspector?.target && createPortal(panel, inspector.target)}
      {drawer && (
        <Panel title="History" close={() => open(false)}>
          {panel}
        </Panel>
      )}
      {row.stale && (
        <ValidationMessage>
          Agent status unavailable. Waiting for fresh data.
        </ValidationMessage>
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
      {!selected && actions.conflict && (
        <ValidationMessage>{actions.conflict}</ValidationMessage>
      )}
      {!selected &&
      actions.running &&
      latest?.thread_id &&
      mode !== "exec" &&
      mode !== "tmux" ? (
        <Live
          key={latest.id}
          row={row}
          profileId={profileId}
          server={server}
          draft={draft}
          setDraft={setDraft}
          actions={actions}
          env={env}
          unknown={unknown}
        />
      ) : (
        <Session>
          <div className="messages" role="region" aria-label="Conversation">
            <div className="column">
              {id ? (
                <IterationView
                  key={id}
                  serverId={serverId}
                  id={id}
                  name={name}
                  past={!!selected}
                />
              ) : (
                <EmptyState title="Ready for the first iteration">
                  {agent.prompt ||
                    "Add instructions below or run with the saved settings."}
                </EmptyState>
              )}
            </div>
          </div>
          {ready && (
            <ComposerArea
              meta={[server, agent.cwd].filter(Boolean).join(" · ")}
            >
              <Composer
                label="Message"
                value={draft}
                change={env.change}
                completion={env.completion}
                submit={() => void run()}
                disabled={actions.blocked || restoring}
                placeholder="Add instructions for this iteration"
              >
                <div className="thread-choice">
                  <HarnessMark name={harnessName(agent.harness)} />
                  <strong>{harnessName(agent.harness)}</strong>
                  <span className="thread-model">
                    {agent.model || "Default model"} ·{" "}
                    {agent.effort || "Default effort"}
                  </span>
                </div>
                <SendButton label="Send" disabled={disabled || env.blocked} />
              </Composer>
              {env.panel}
            </ComposerArea>
          )}
        </Session>
      )}
      {selected && (
        <div className="agent-return">
          <Button variant="outlined" onClick={() => select(undefined)}>
            Return to latest iteration
          </Button>
        </div>
      )}
    </div>
  );
}

function Live({
  env,
  row,
  profileId,
  server,
  draft,
  setDraft,
  actions,
  unknown,
}: Props & {
  env: EnvironmentControls;
  profileId: string;
  server: string;
  draft: string;
  setDraft: (value: string) => void;
  actions: ReturnType<typeof useAgentActions>;
  unknown: () => void;
}) {
  const {
    serverId,
    value: { latest, agent },
  } = row;
  const id = latest!.thread_id!;
  const run = latest!.id;
  const {
    data: thread,
    error,
    stale,
  } = useWatch(threadGet, { id }, { serverId });
  const harness = thread?.harness ?? agent.harness;
  const inspect = useQuery(
    harnessInspect,
    { name: harness, mode: "session", cwd: thread?.cwd, model: thread?.model },
    { serverId: harness === "claude" || harness === "codex" ? "" : serverId },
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
  const paused = row.stale || !!stale || !!error || !matches(thread);
  const model = useThreadConversation(
    serverId,
    profileId,
    id,
    thread,
    paused,
    !!error && !thread,
  );
  const live = useRef<CoreThreadGetResult | undefined>(undefined);
  useLayoutEffect(() => {
    live.current = paused ? undefined : thread;
    return () => {
      live.current = undefined;
    };
  }, [paused, thread]);
  const failure = model.delivery?.error;
  const unconfirmed = useEffectEvent(unknown);
  useEffect(() => {
    if (failure && !rejected(failure)) unconfirmed();
  }, [failure]);
  if (error) return <ActionError server={server} error={error} />;
  if (!thread) return <Skeleton label="Loading conversation…" />;
  if (!matches(thread))
    return <p role="status">Waiting for the current iteration…</p>;
  const sameRequest = (t?: CoreThreadGetResult) =>
    matches(t) && t?.request_id === thread.request_id;
  const refresh = async () => {
    const fresh = await threadGet.bind(rpc)({ id });
    return sameRequest(fresh) ? fresh : { ...fresh, permissions: [] };
  };
  return (
    <ConversationView
      env={env}
      thread={thread}
      server={server}
      model={model}
      paused={paused}
      draft={draft}
      setDraft={setDraft}
      cancel={actions.cancel}
      readOnly={
        steer && thread.request_id
          ? undefined
          : harness === "claude"
            ? "Claude Code can accept instructions after this iteration."
            : "Waiting for an iteration that accepts follow-ups."
      }
      decisions={{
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
      }}
    />
  );
}
