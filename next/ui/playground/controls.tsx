import { useEffect, useLayoutEffect, useState } from "react";
import { useStore } from "zustand";
import { Button } from "@tariboy/design-system";
import { threads } from "../features/threads";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { Workbench } from "../workbench/shell";
import { createScenario, scenarios } from "./scenarios";

const registry = createRegistry();
registry.register(threads);

function start(name: string, revision = 0) {
  const scenario = createScenario(
    Object.hasOwn(scenarios, name) ? name : "multiple-servers",
  );
  const model = createWorkspaces(scenario);
  function disconnect() {
    void model.disconnect("B");
    model.connections.states.setState({ B: { status: "offline", apis: {} } });
  }
  return { scenario, model, revision, disconnect };
}

export function Playground({ initial }: { initial: string }) {
  const [run, setRun] = useState(() => start(initial));
  const [hidden, hide] = useState(false);
  const { model, scenario, revision, disconnect } = run;
  const { servers } = useStore(model.store);
  const states = useStore(model.connections.states);
  const online = states.B?.status === "connected";
  useLayoutEffect(() => {
    history.replaceState(
      null,
      "",
      "/w/default/threads?scenario=" + scenario.id,
    );
  }, [scenario]);
  useEffect(() => {
    if (scenario.id === "connection-loss") disconnect();
    return scenario.reset;
  }, [scenario, disconnect]);

  return (
    <>
      <section aria-label="Playground" className="line">
        <Button
          variant="outlined"
          aria-expanded={!hidden}
          onClick={() => hide(!hidden)}
        >
          {hidden ? "Show controls" : "Hide controls"}
        </Button>
        {!hidden && (
          <>
            <label className="line">
              Scenario
              <select
                value={scenario.id}
                onChange={(event) =>
                  setRun(start(event.target.value, revision + 1))
                }
              >
                {Object.entries(scenarios).map(([id, name]) => (
                  <option key={id} value={id}>
                    {name}
                  </option>
                ))}
              </select>
            </label>
            {servers.some((s) => s.id === "B") && (
              <Button
                variant="outlined"
                onClick={() =>
                  online ? disconnect() : void model.reconnect("B")
                }
              >
                {online ? "Disconnect B" : "Reconnect B"}
              </Button>
            )}
            <Button
              variant="outlined"
              onClick={() => setRun(start(scenario.id, revision + 1))}
            >
              Reset
            </Button>
          </>
        )}
      </section>
      <Provider key={revision} runtime={registry} workspaces={model}>
        <Workbench />
      </Provider>
    </>
  );
}
