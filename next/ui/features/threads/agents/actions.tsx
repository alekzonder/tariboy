import type { CoreIterationStartParams } from "@tariboy/core-client";
import { useRef, useState } from "react";
import { Button, Info, Panel } from "@tariboy/design-system";
import { useMutation } from "@tariboy/ui-sdk";
import { RpcError } from "@tariboy/client";
import { rejected } from "../delivery";
import {
  agentReset,
  agentStart,
  agentStop,
  iterationCancel,
  iterationStart,
} from "./api";
import { resetReason, type AgentRow } from "./activity";

export function useAgentActions(
  { serverId, stale, value: { agent, latest } }: AgentRow,
  unknown: () => void,
) {
  const target = { serverId };
  const start = useMutation(iterationStart, target);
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
    blocked,
    running,
    conflict,
    run: (
      prompt: string,
      environment?: CoreIterationStartParams["environment"],
    ) => {
      if (!running && !conflict)
        return execute(() =>
          start.mutate({
            name,
            prompt,
            ...(environment && { environment }),
            ...(agent.session_policy === "persistent" &&
              agent.current_thread_id && {
                expected_thread_id: agent.current_thread_id,
              }),
          }),
        );
    },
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
}: {
  row: AgentRow;
  actions: ReturnType<typeof useAgentActions>;
}) {
  const { agent } = row.value;
  const [dialog, open] = useState<"Automatic runs" | "Reset session">();
  const close = () => open(undefined);
  const { blocked, running } = actions;
  return (
    <>
      <Button disabled={blocked} onClick={() => open("Automatic runs")}>
        {agent.running ? "Auto on" : "Manual"}
      </Button>
      {running && (
        <Button variant="outlined" disabled={blocked} onClick={actions.cancel}>
          Cancel iteration
        </Button>
      )}
      {!running &&
        (agent.reset_required ||
          agent.current_thread_id ||
          agent.saved_session ||
          agent.session_id) && (
          <Button disabled={blocked} onClick={() => open("Reset session")}>
            Reset session
          </Button>
        )}
      {dialog && (
        <Panel title={dialog} close={close}>
          {dialog === "Reset session" ? (
            <>
              <p>
                Start a new conversation and disable automatic runs? Previous
                iterations will stay available.
              </p>
              <Button
                variant="action"
                disabled={blocked || running}
                onClick={() => {
                  void actions.reset();
                  close();
                }}
              >
                Reset session
              </Button>
            </>
          ) : (
            <>
              <Info
                rows={{
                  Schedule: agent.interval_seconds
                    ? "Every " + agent.interval_seconds + " seconds"
                    : "Off",
                }}
              />
              <Button
                variant="action"
                disabled={blocked || (!agent.running && !!actions.conflict)}
                onClick={() => {
                  void actions.automatic();
                  close();
                }}
              >
                {agent.running
                  ? running
                    ? "Cancel iteration and disable automatic runs"
                    : "Disable automatic runs"
                  : "Enable automatic runs"}
              </Button>
            </>
          )}
          <Button onClick={close}>Cancel</Button>
        </Panel>
      )}
    </>
  );
}
