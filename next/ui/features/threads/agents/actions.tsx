import {
  Button,
  IconButton,
  Info,
  ActionsMenu,
  Panel,
  ListItem,
} from "@tariboy/design-system";
import { CalendarClock, Settings2, History } from "lucide-react";
import { serverName, useServers, useMutation } from "@tariboy/ui-sdk";
import type { CoreIterationStartParams } from "@tariboy/core-client";
import { useLayoutEffect, useRef, useState } from "react";
import { RpcError } from "@tariboy/client";
import { rejected } from "../delivery";
import {
  agentReset,
  agentStart,
  agentStop,
  iterationCancel,
  iterationStart,
  threadFork,
} from "./api";
import { resetReason, type AgentRow } from "./activity";

export function useAgentActions(
  { serverId, stale, value: { agent, latest } }: AgentRow,
  unknown: () => void,
) {
  const target = { serverId };
  const start = useMutation(iterationStart, target);
  const fork = useMutation(threadFork, target);
  const cancel = useMutation(iterationCancel, target);
  const enable = useMutation(agentStart, target);
  const stop = useMutation(agentStop, target);
  const reset = useMutation(agentReset, target);
  const busy = useRef(false);
  const [error, fail] = useState<Error>();
  const running = latest?.status === "running";
  const conflict = resetReason(agent);
  const blocked =
    stale ||
    start.isPending ||
    fork.isPending ||
    cancel.isPending ||
    enable.isPending ||
    stop.isPending ||
    reset.isPending;
  const { name } = agent;
  async function execute(write: () => Promise<unknown>) {
    if (blocked || busy.current) return;
    busy.current = true;
    fail(undefined);
    try {
      await write();
      return true;
    } catch (e) {
      if (e instanceof RpcError || rejected(e)) fail(e as Error);
      else unknown();
    } finally {
      busy.current = false;
    }
  }
  return {
    error,
    clearError: () => fail(undefined),
    blocked,
    running,
    conflict,
    run: (
      prompt: string,
      environment?: CoreIterationStartParams["environment"],
      batchId?: string,
      newThread?: boolean,
    ) => {
      if (!running && !conflict)
        return execute(() =>
          start.mutate({
            name,
            prompt,
            ...(environment && { environment }),
            ...(batchId && { attachment_batch_id: batchId }),
            ...(newThread && { new_thread: true }),
            ...(agent.session_policy === "persistent" &&
              agent.current_thread_id && {
                expected_thread_id: agent.current_thread_id,
              }),
          }),
        );
    },
    fork: (id: string, prompt: string, batchId?: string) => {
      if (!running && !conflict && prompt)
        return execute(() =>
          fork.mutate({
            id,
            prompt,
            ...(batchId && { attachment_batch_id: batchId }),
          }),
        );
    },
    stop: () => execute(() => stop.mutate({ name })),
    cancel: () => {
      if (running) void execute(() => cancel.mutate({ id: latest.id }));
    },
    automatic: () =>
      execute(() =>
        agent.running ? stop.mutate({ name }) : enable.mutate({ name }),
      ),
    reset: () => {
      if (!running) return execute(() => reset.mutate({ name }));
    },
  };
}

export function AgentControls({
  row,
  actions,
  settings,
  reset,
  history,
  logs,
  saved,
  disabled,
}: {
  row: AgentRow;
  actions: ReturnType<typeof useAgentActions>;
  settings: () => void;
  reset: () => void;
  history: () => void;
  logs?: () => void;
  saved?: () => void;
  disabled: boolean;
}) {
  const { agent, latest } = row.value;
  const server = serverName(useServers(), row.serverId);
  const { blocked, running, conflict } = actions;
  const [dialog, open] = useState<
    "Automatic runs" | "Agent details" | "Stop agent"
  >();
  const menu = useRef<HTMLDivElement>(null);
  const automaticTrigger = useRef<HTMLButtonElement>(null);
  const previous = useRef(dialog);
  useLayoutEffect(() => {
    if (!dialog && previous.current === "Automatic runs")
      automaticTrigger.current?.focus();
    previous.current = dialog;
  }, [dialog]);
  function invoke(action: () => void) {
    menu.current?.hidePopover?.();
    open(undefined);
    action();
  }
  const close = () => open(undefined);
  const seconds = agent.interval_seconds;
  const triggers = [
    agent.capabilities?.includes("mail") ? "Mail" : "",
    seconds
      ? "Every " + (seconds % 60 ? seconds + " s" : seconds / 60 + " min")
      : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const automatic = agent.running ? triggers || "Auto on" : "Manual only";
  return (
    <>
      <Button
        ref={automaticTrigger}
        className="auto-rule"
        disabled={blocked}
        aria-label={"Automatic runs: " + automatic}
        title={automatic}
        onClick={() => open("Automatic runs")}
      >
        <CalendarClock aria-hidden />
        <span>{automatic}</span>
      </Button>
      <IconButton
        icon={Settings2}
        disabled={row.stale}
        label="Agent settings"
        onClick={settings}
      />
      <ActionsMenu menu={menu}>
        {saved && (
          <ListItem disabled={disabled} onClick={() => invoke(saved)}>
            Run with saved instructions
          </ListItem>
        )}
        <ListItem onClick={() => invoke(() => open("Agent details"))}>
          Agent details
        </ListItem>
        {latest && (
          <>
            <hr />
            <ListItem onClick={() => invoke(history)}>
              <History aria-hidden />
              Run history
            </ListItem>
          </>
        )}
        {logs && <ListItem onClick={() => invoke(logs)}>View logs</ListItem>}
        {running && (
          <ListItem disabled={blocked} onClick={() => invoke(actions.cancel)}>
            Cancel iteration
          </ListItem>
        )}
        {!running &&
          !conflict &&
          (agent.current_thread_id ||
            agent.session_id ||
            agent.saved_session) && (
            <ListItem disabled={blocked} onClick={() => invoke(reset)}>
              Reset session
            </ListItem>
          )}
        {(running || agent.running) && (
          <ListItem
            disabled={blocked}
            danger
            onClick={() => invoke(() => open("Stop agent"))}
          >
            Stop agent
          </ListItem>
        )}
      </ActionsMenu>
      {dialog && (
        <Panel title={dialog} close={close}>
          {dialog === "Agent details" ? (
            <Info
              rows={{
                Agent: agent.name,
                Server: server,
                Image: agent.image,
                Harness: agent.harness,
                Model: agent.model || "Default",
                Directory: agent.cwd || "Default",
                Session: agent.session_policy || "fresh",
                Permissions: agent.permission_mode || "Default",
              }}
            />
          ) : dialog === "Automatic runs" ? (
            <>
              <Info
                rows={{
                  Status: agent.running ? "Enabled" : "Disabled",
                  Triggers: triggers || "None",
                }}
              />
              <Button onClick={() => invoke(settings)}>Edit rules</Button>
              <Button
                variant="action"
                disabled={blocked || (!agent.running && !!conflict)}
                onClick={() => invoke(actions.automatic)}
              >
                {agent.running
                  ? running
                    ? "Cancel iteration and disable automatic runs"
                    : "Disable automatic runs"
                  : "Enable automatic runs"}
              </Button>
            </>
          ) : (
            <>
              <p>
                Cancel active work and disable automatic runs for {agent.name}?
              </p>
              <Button
                variant="action"
                danger
                disabled={blocked}
                onClick={() => invoke(actions.stop)}
              >
                Stop agent
              </Button>
            </>
          )}
          <Button onClick={close}>
            {dialog === "Automatic runs" ? "Close" : "Cancel"}
          </Button>
        </Panel>
      )}
    </>
  );
}

export function ResetSession({
  actions,
  close,
}: {
  actions: ReturnType<typeof useAgentActions>;
  close: () => void;
}) {
  return (
    <Panel title="Reset session" close={close}>
      <p>
        Start a new conversation and disable automatic runs? Previous threads
        and runs will stay available.
      </p>
      <Button
        variant="action"
        disabled={actions.blocked || actions.running}
        onClick={() => {
          close();
          void actions.reset();
        }}
      >
        Reset session
      </Button>
      <Button onClick={close}>Cancel</Button>
    </Panel>
  );
}
