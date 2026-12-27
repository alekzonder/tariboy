import { useEffect, useState } from "react";
import type { RpcClient } from "@tariboy/client";
import type {
  CoreAgentActivityResult,
  CoreIterationListParams,
} from "@tariboy/core-client";
import { useNavigation } from "@tariboy/ui-sdk";
import { createScenario } from "../../playground/scenarios";
import { Provider } from "../../runtime/provider";
import { createRegistry } from "../../runtime/registry";
import { createWorkspaces } from "../../runtime/workspaces";
import { core } from "../../workbench/preferences";
import { Workbench } from "../../workbench/shell";

export default { title: "Agents/Workspace" };

const agent = {
  name: "reviewer",
  image: "team:stable",
  digest: "5fb28cba",
  running: false,
  cwd: "/projects/studio",
  harness: "codex",
  execution_mode: "session",
  session_policy: "persistent",
};
const iterations = ["42", "41"].map((id, i) => ({
  id,
  agent: agent.name,
  harness: agent.harness,
  cwd: agent.cwd,
  digest: agent.digest,
  execution_mode: agent.execution_mode,
  session_policy: agent.session_policy,
  started_at: i ? "2026-12-27T13:00:00Z" : "2026-12-27T14:00:00Z",
  trigger: i ? "mail" : "manual",
  status: "completed",
  exit_code: 0,
}));
const activity: CoreAgentActivityResult = {
  revision: BigInt(1),
  items: [
    { agent, latest: iterations[0] },
    { agent: { ...agent, name: "developer", reset_required: true } },
  ],
};

function preview() {
  const source = createScenario("multiple-servers");
  const runtime = createRegistry();
  runtime.register(core);
  const model = createWorkspaces({
    ...source,
    client(id): RpcClient {
      const client = source.client(id);
      if (id !== "A") return client;
      return {
        ...client,
        async watch<T>(...args: Parameters<typeof client.watch<T>>) {
          const [method, params, next] = args;
          if (method === "core.agent.activity") next(activity as T);
          else if (method === "core.iteration.list") {
            const { name, after } = params as CoreIterationListParams;
            next((name === agent.name && !after ? iterations : []) as T);
          } else if (method === "core.iteration.get")
            next(
              iterations.find(
                (run) => run.id === (params as { id: string }).id,
              ) as T,
            );
          else return client.watch(...args);
          return async () => {};
        },
        async call<T>(...args: Parameters<typeof client.call<T>>) {
          const [method, params] = args;
          if (method === "core.iteration.history")
            return {
              scope: "iteration",
              events: [
                {
                  Kind: "message",
                  Text:
                    (params as { id: string }).id === "42"
                      ? "The tests pass on both platforms."
                      : "Added a test for offline drafts.",
                },
              ],
            } as T;
          if (method === "core.iteration.logs") return "Review completed." as T;
          return client.call<T>(...args);
        },
      };
    },
  });
  return { runtime, model, reset: source.reset };
}

function Screen({ name }: { name?: string }) {
  const nav = useNavigation();
  useEffect(() => {
    if (name) nav.open("core.agent", { serverId: "A", params: { name } });
    else nav.open("core.agents");
  }, [name]);
  return <Workbench studio={{ namespace: "stories" }} />;
}
function Example({ name }: { name?: string }) {
  const [fixture] = useState(preview);
  useEffect(() => fixture.reset, [fixture]);
  return (
    <Provider runtime={fixture.runtime} workspaces={fixture.model}>
      <Screen name={name} />
    </Provider>
  );
}
export const Overview = () => <Example />;
export const History = () => <Example name="reviewer" />;
export const ResetRequired = () => <Example name="developer" />;
