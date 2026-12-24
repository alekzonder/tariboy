import { useEffect, useState, useLayoutEffect, useRef } from "react";
import {
  useNavigation,
  serverName,
  type SearchSource,
  type ResourceItem,
  type ResourceRef,
} from "@tariboy/ui-sdk";
import { useWorkbench } from "./provider";

export function useCommands() {
  const {
    runtime,
    profileKey,
    route: { path },
    scope,
  } = useWorkbench();
  const navigation = useNavigation();
  const generation = useRef(0);
  useLayoutEffect(
    () => () => {
      generation.current++;
    },
    [runtime, profileKey, path],
  );
  return runtime
    .commands()
    .filter((command) => {
      try {
        const { available, workspace } = scope(command.owner);
        return available && (!command.when || command.when(workspace));
      } catch {
        return false;
      }
    })
    .map((command) => ({
      ...command,
      run: () => {
        const started = generation.current;
        return runtime.invoke(
          command,
          scope(command.owner).workspace,
          navigation,
          () => generation.current === started,
        );
      },
    }));
}

export function useSearch(
  source: SearchSource & { owner: string },
  query: string,
) {
  const { scope } = useWorkbench();
  const { workspace, data, cached } = scope(source.owner);
  const servers = data.servers();
  const [items, set] = useState<readonly ResourceItem[] | null>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    async function load() {
      try {
        const result = await source.search(query, {
          signal,
          workspace,
          servers,
          cached,
        });
        if (!signal.aborted) set(result);
      } catch {
        if (!signal.aborted) set(null);
      }
    }
    void load();
    return () => controller.abort();
  }, [source, query]);
  return items;
}

export function useResource(ref: ResourceRef) {
  const { runtime, group, model } = useWorkbench();
  const nav = useNavigation();
  const { groups, servers } = model.store.getState();
  const server = servers.find((s) => s.id === ref.serverId);
  const screen = runtime
    .screens()
    .find((s) => s.id === ref.type && s.scope === "server");
  const label = serverName(servers, ref.serverId);
  const choices = groups.filter((g) => g.serverIds.includes(ref.serverId));
  const error = !server
    ? "Unknown server"
    : !screen
      ? "Module unavailable"
      : !choices.length
        ? "Add this server to a workspace in Workspace settings."
        : undefined;
  return {
    label,
    error,
    choices: group.serverIds.includes(ref.serverId) ? [] : choices,
    open: (workspaceId = group.id) =>
      nav.open(ref.type, {
        workspaceId,
        serverId: ref.serverId,
        params: { id: ref.id },
      }),
  };
}
