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

function selected() {
  const name = new URLSearchParams(location.search).get("scenario");
  return name && Object.hasOwn(scenarios, name) ? name : "multiple-servers";
}
function start(name: string, revision = 0) {
  const scenario = createScenario(name);
  const model = createWorkspaces({ ...scenario, search: "?scenario=" + name });
  function disconnect() {
    const states = model.connections.states;
    states.setState({
      B: {
        status: "offline",
        apis: {},
        profileId: states.getState().B?.profileId,
      },
    });
  }
  return { scenario, model, revision, disconnect };
}

export function Playground() {
  const [run, setRun] = useState(() => start(selected()));
  const [hidden, hide] = useState(false);
  const { model, scenario, revision, disconnect } = run;
  const { servers } = useStore(model.store);
  const states = useStore(model.connections.states);
  const online = states.B?.status === "connected";
  useLayoutEffect(() => {
    if (!location.pathname.startsWith("/w/"))
      history.replaceState(null, "", "/w/default/threads" + model.search);
    function restore() {
      const name = selected();
      if (name !== scenario.id) setRun(start(name, revision + 1));
    }
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, [model, scenario, revision]);
  function choose(name: string) {
    const next = start(name, revision + 1);
    const path = "/w/default/threads" + next.model.search;
    if (name === scenario.id) history.replaceState(history.state, "", path);
    else
      history.pushState(
        { tariboyIndex: (history.state?.tariboyIndex ?? 0) + 1 },
        "",
        path,
      );
    setRun(next);
  }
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
                onChange={(event) => choose(event.target.value)}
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
            <Button variant="outlined" onClick={() => choose(scenario.id)}>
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
