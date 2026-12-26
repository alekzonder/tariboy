import { useEffect, useState } from "react";
import { useNavigation } from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { operations } from "../features/operations";
import { createScenario } from "../playground/scenarios";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { Workbench } from "../workbench/shell";

export default { title: "Patterns/Threads" };

function ThreadExample({
  settings,
  chat,
}: {
  settings: boolean;
  chat: boolean;
}) {
  const navigation = useNavigation();
  useEffect(() => {
    if (settings)
      navigation.open("core.threadAction", {
        serverId: "A",
        params: { id: "1", action: "settings" },
      });
    else if (chat)
      navigation.open("core.thread", { serverId: "A", params: { id: "1" } });
    else navigation.open("core.newThread");
  }, [settings, chat]);
  return <Workbench studio={{ namespace: "stories" }} />;
}

function Example({
  scenario = "studio",
  settings = false,
  chat = false,
}: {
  scenario?: string;
  settings?: boolean;
  chat?: boolean;
}) {
  const [fixture] = useState(() => {
    const registry = createRegistry();
    registry.register(threads);
    registry.register(operations);
    const source = createScenario(scenario);
    return { registry, model: createWorkspaces(source), source };
  });
  useEffect(() => fixture.source.reset, [fixture]);
  return (
    <Provider runtime={fixture.registry} workspaces={fixture.model}>
      <ThreadExample settings={settings} chat={chat} />
    </Provider>
  );
}
export const NewThread = () => <Example />;
export const Settings = () => <Example settings />;
export const PageNavigation = () => <Example scenario="hundred-threads" />;
export const Empty = () => <Example scenario="empty-list" />;

export const Switching = () => <Example chat />;
export const ModelAndEffort = () => (
  <Example settings scenario="reading-position" />
);
export const ReadingPosition = () => (
  <Example chat scenario="reading-position" />
);
