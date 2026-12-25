import { useEffect, useLayoutEffect, useState } from "react";
import { useStore } from "zustand";
import { Button, Choice } from "@tariboy/design-system";
import { useServers } from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { operations } from "../features/operations";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { Workbench } from "../workbench/shell";
import { FlaskConical } from "lucide-react";
import { createScenario, scenarios } from "./scenarios";

function selected() {
  const name = new URLSearchParams(location.search).get("scenario");
  return name && Object.hasOwn(scenarios, name) ? name : "multiple-servers";
}
function previewMode() {
  return new URLSearchParams(location.search).get("view") === "preview";
}
function search(name: string, preview: boolean) {
  return "?scenario=" + name + (preview ? "&view=preview" : "");
}
function start(name: string, revision = 0, preview = previewMode()) {
  const registry = createRegistry();
  registry.register(threads);
  registry.register(operations);
  if (name === "workbench")
    registry.register({
      id: "review",
      activate({ search, attention, commands, notifications, slots }) {
        const resource = { serverId: "B", type: "core.thread", id: "1" };
        search.register({
          id: "archive",
          title: "Archive",
          search() {
            throw Error("Unavailable");
          },
        });
        search.register({
          id: "pending",
          title: "Pending",
          async search(query, { servers, signal }) {
            if (
              !servers.some((s) => s.id === "B") ||
              !query.toLowerCase().includes("review")
            )
              return [];
            await new Promise((resolve) => setTimeout(resolve, 300));
            signal.throwIfAborted();
            return [{ title: "Review changes", resource }];
          },
        });
        attention.register({
          id: "actions",
          source: function useChanges() {
            return useServers().some((s) => s.id === "B")
              ? [{ title: "Review changes", id: "review", resource }]
              : [];
          },
        });
        commands.register({
          id: "check",
          title: "Check changes",
          when: (ctx) => ctx.serverId === "B",
          execute: () =>
            notifications.toast({
              type: "success",
              message: "Changes checked",
            }),
        });
        slots.register("context.sections", {
          id: "review",
          title: "Review",
          when: (ctx) => ctx.resource?.serverId === "B",
          component: () => <p>Review requested</p>,
        });
      },
    });
  const scenario = createScenario(name);
  const model = createWorkspaces({
    ...scenario,
    search: search(name, preview),
  });
  function disconnect() {
    const states = model.connections.states;
    states.setState({
      B: {
        status: "offline",
        apis: states.getState().B?.apis ?? {},
        profileId: states.getState().B?.profileId,
      },
    });
  }
  return { registry, scenario, model, revision, disconnect, preview };
}

export function Playground() {
  const [run, setRun] = useState(() => start(selected()));
  const [hidden, hide] = useState(previewMode);
  const { registry, model, scenario, revision, disconnect, preview } = run;
  const { servers } = useStore(model.store);
  const states = useStore(model.connections.states);
  const online = states.B?.status === "connected";
  useLayoutEffect(() => {
    if (!location.pathname.startsWith("/w/"))
      history.replaceState(null, "", "/w/default/threads" + model.search);
    function restore() {
      const name = selected();
      if (name !== scenario.id) setRun(start(name, revision + 1));
      else if (previewMode() !== preview) changeView(previewMode());
    }
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, [model, scenario, revision, preview]);
  function changeView(next: boolean) {
    model.search = search(scenario.id, next);
    history.replaceState(history.state, "", location.pathname + model.search);
    setRun({ ...run, preview: next });
  }
  function choose(name: string) {
    const next = start(name, revision + 1, preview);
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
      {(!preview || !hidden) && (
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
              {preview ? (
                <>
                  <Choice
                    label="View"
                    className="choice-tools"
                    value="preview"
                    change={(value) => changeView(value === "preview")}
                    options={[
                      { value: "current", label: "Current" },
                      { value: "preview", label: "Threads preview" },
                    ]}
                  />
                  <Choice
                    label="Scenario"
                    className="choice-tools"
                    value={scenario.id}
                    change={choose}
                    options={Object.entries(scenarios).map(
                      ([value, label]) => ({ value, label }),
                    )}
                  />
                </>
              ) : (
                <>
                  <label className="line">
                    View
                    <select
                      value={preview ? "preview" : "current"}
                      onChange={(e) => changeView(e.target.value === "preview")}
                    >
                      <option value="current">Current</option>
                      <option value="preview">Threads preview</option>
                    </select>
                  </label>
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
                </>
              )}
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
      )}
      <Provider key={revision} runtime={registry} workspaces={model}>
        {preview ? (
          <Workbench
            studio={{
              namespace: scenario.id,
              reset: revision > 0,
              extra: (
                <Button
                  aria-label="Playground"
                  className="studio-switch"
                  aria-expanded={!hidden}
                  onClick={() => hide(!hidden)}
                >
                  <FlaskConical />
                  <span>Playground</span>
                </Button>
              ),
            }}
          />
        ) : (
          <Workbench />
        )}
      </Provider>
    </>
  );
}
