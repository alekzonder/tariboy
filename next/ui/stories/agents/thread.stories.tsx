import { useEffect, useState } from "react";
import type { StoryObj } from "@storybook/react-vite";
import { useNavigation } from "@tariboy/ui-sdk";
import { Provider } from "../../runtime/provider";
import { createRegistry } from "../../runtime/registry";
import { core } from "../../workbench/preferences";
import { Workbench } from "../../workbench/shell";
import { preview, type State } from "./thread-fixture";
import { AgentConversation } from "../../features/threads/agents/conversation";
import { useAgentActivity } from "../../features/threads/agents/activity";
export default { title: "Agents/Thread" };
function Screen() {
  const nav = useNavigation();
  useEffect(
    () =>
      nav.open("core.agent", { serverId: "A", params: { name: "developer" } }),
    [],
  );
  return <Workbench studio={{ namespace: "agent-stories" }} />;
}
function Example({ state }: { state: State }) {
  const [fixture] = useState(() => {
    const runtime = createRegistry();
    runtime.register(core);
    if (state === "offline")
      runtime.screens().find((entry) => entry.id === "core.agent")!.component =
        function OfflineAgent() {
          const { rows } = useAgentActivity();
          const [stale, disconnect] = useState(false);
          useEffect(() => {
            const timer = setTimeout(() => disconnect(true), 500);
            return () => clearTimeout(timer);
          }, []);
          const row = rows.find(
            (item) => item.value.agent.name === "developer",
          );
          return row ? <AgentConversation row={{ ...row, stale }} /> : null;
        };
    return { ...preview(state), runtime };
  });
  useEffect(() => fixture.reset, [fixture]);
  return (
    <Provider runtime={fixture.runtime} workspaces={fixture.model}>
      <Screen />
    </Provider>
  );
}
export const Working = () => <Example state="working" />;
export const IdlePersistent = () => <Example state="idle" />;
export const IdleFresh = () => <Example state="fresh" />;
export const FirstTask = () => <Example state="first" />;
export const WaitingForApproval = () => <Example state="permission" />;
export const Failed = () => <Example state="failed" />;
export const ResetRequired = () => <Example state="reset" />;
export const LongContent = () => <Example state="long" />;
export const ProcessOutput = () => <Example state="process" />;
export const UploadInterrupted = () => <Example state="uploadError" />;
export const Canceled = () => <Example state="canceled" />;
export const Offline = () => <Example state="offline" />;

function open(state: State, ...steps: (string | RegExp)[]): StoryObj {
  return {
    render: () => <Example state={state} />,
    play: async ({ canvas, userEvent }) => {
      for (const name of steps)
        await userEvent.click(await canvas.findByRole("button", { name }));
    },
  };
}
export const Threads = open("working", /^Threads: Preserve/);
export const PreviousThread = open(
  "idle",
  /^Threads: Preserve/,
  /Check image validation/,
);
export const AnotherThreadActive = open(
  "working",
  /^Threads: Preserve/,
  /Check image validation/,
);
export const ContinueFromHere = open("fresh", "Branch from here");
export const AutomaticRuns = open("working", /^Automatic runs:/);
export const AgentDetails = open("idle", "Actions", "Agent details");
export const Actions = open("working", "Actions");
export const RunHistory = open("working", "Actions", "Run history");
export const RunDetails = open("working", "Actions", "Run history", /^#54/);
