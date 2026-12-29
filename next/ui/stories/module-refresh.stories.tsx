import { useEffect, useState } from "react";
import { useNavigation } from "@tariboy/ui-sdk";
import { createScenario } from "../playground/scenarios";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { core } from "../workbench/preferences";
import { Workbench } from "../workbench/shell";

export default { title: "Mockup/Module refresh" };

const message = "Could not refresh UI modules.";

type State = "before" | "warning" | "recovered";

function Screen({ state }: { state: State }) {
  const nav = useNavigation();
  useEffect(() => {
    nav.open("core.thread", { serverId: "A", params: { id: "1" } });
  }, []);
  return (
    <Workbench
      studio={{ namespace: "stories" }}
      modules={{
        messages: state === "before" ? [message] : [],
        reload: false,
        refreshFailed: state === "warning",
      }}
    />
  );
}

function Example({ state }: { state: State }) {
  const [fixture] = useState(() => {
    const runtime = createRegistry();
    runtime.register(core);
    const source = createScenario("studio");
    return { runtime, model: createWorkspaces(source), reset: source.reset };
  });
  useEffect(() => fixture.reset, [fixture]);
  return (
    <Provider runtime={fixture.runtime} workspaces={fixture.model}>
      <Screen state={state} />
    </Provider>
  );
}

export const RefreshFailed = () => <Example state="warning" />;
export const Before = () => <Example state="before" />;
export const Recovered = () => <Example state="recovered" />;
