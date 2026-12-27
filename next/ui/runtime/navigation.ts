import { useEffect, useState } from "react";
import type {
  LocationOptions,
  Navigation,
  ResourceRef,
  WorkspaceContext,
} from "@tariboy/ui-sdk";
import type { Registry, RegisteredScreen } from "./registry";
import type { Workspaces } from "./workspaces";

function segment(value?: string) {
  if (!value || value === "." || value === "..")
    throw new Error("Invalid route segment");
  return encodeURIComponent(value);
}

function address(
  screen: RegisteredScreen,
  workspaceId: string,
  { serverId, params }: LocationOptions,
) {
  const parts = ["w", workspaceId];
  if (screen.scope === "server") parts.push("s", serverId ?? "");
  if (screen.owner !== "core") parts.push("m", screen.owner);
  for (const part of screen.path.split("/")) {
    parts.push(part.startsWith(":") ? (params?.[part.slice(1)] ?? "") : part);
  }
  return "/" + parts.map(segment).join("/");
}

export type Route = {
  path: string;
  screen?: RegisteredScreen;
  context: WorkspaceContext;
  error?: string;
  recovery?: { name: string; context: WorkspaceContext }[];
};

function resolve(
  runtime: Registry,
  path: string,
  workspaceId: string,
  serverIds: readonly string[],
  selection?: ResourceRef,
): Route {
  const context: WorkspaceContext = { workspaceId, screen: "", params: {} };
  const missing = { path, context, error: "Screen not found" };
  let parts: string[];
  try {
    parts = path.slice(1).split("/").map(decodeURIComponent);
  } catch {
    return missing;
  }
  if (parts.includes("") || parts.shift() !== "w") return missing;
  if (parts.shift() !== workspaceId)
    return { path, context, error: "Unknown workspace" };
  if (parts[0] === "s") {
    parts.shift();
    const id = parts.shift();
    if (!id || !serverIds.includes(id))
      return { path, context, error: "Unknown server" };
    context.serverId = id;
  }
  let owner = "core";
  if (parts[0] === "m") {
    parts.shift();
    owner = parts.shift() ?? "";
    if (!owner || owner === "core") return missing;
    if (!runtime.hasModule(owner))
      return { path, context, error: "Module unavailable" };
  }
  const screens = runtime.screens().sort((a, b) => a.parameters - b.parameters);
  for (const screen of screens) {
    if (
      screen.owner !== owner ||
      (screen.scope === "server") !== !!context.serverId
    )
      continue;
    const pattern = screen.path.split("/");
    if (
      pattern.length !== parts.length ||
      !pattern.every((part, i) => part.startsWith(":") || part === parts[i])
    )
      continue;
    context.screen = screen.id;
    context.selection = selection;
    context.params = Object.fromEntries(
      pattern.flatMap((part, i) =>
        part.startsWith(":") ? [[part.slice(1), parts[i]]] : [],
      ),
    );
    if (context.serverId && context.params.id) {
      context.resource = {
        serverId: context.serverId,
        type: screen.id,
        id: context.params.id,
      };
    }
    return { path, screen, context };
  }
  return missing;
}

export function useHistory(
  runtime: Registry,
  model: Workspaces,
  serverIds?: readonly string[],
  selection?: ResourceRef,
) {
  const [position, setPosition] = useState({ path: "", index: 0, last: 0 });
  const { groups, active, ready } = model.store.getState();
  const group =
    groups.find((g) => position.path.startsWith("/w/" + g.id + "/")) ??
    groups.find((g) => g.id === active)!;
  const workspaceId = group.id;
  useEffect(() => {
    if (!ready) return;
    function restore() {
      const path = location.pathname;
      const index = history.state?.tariboyIndex ?? 0;
      setPosition((previous) => ({
        path,
        index,
        last: Math.max(index, previous.last),
      }));
    }
    restore();
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, [ready]);
  function open(path: string) {
    if (path === location.pathname) return;
    const index = (history.state?.tariboyIndex ?? 0) + 1;
    history.pushState({ tariboyIndex: index }, "", path + model.search);
    setPosition({ path, index, last: index });
  }
  function screenPath(id: string, options: LocationOptions = {}) {
    const screen = runtime.screens().find((screen) => screen.id === id);
    if (!screen) throw new Error("Unknown screen " + id);
    return address(screen, options.workspaceId ?? workspaceId, options);
  }
  const navigation: Navigation = {
    href: (id, options) => screenPath(id, options) + model.search,
    open(id, options) {
      if (options?.target === "new")
        window.open(navigation.href(id, options), "_blank", "noopener");
      else open(screenPath(id, options));
    },
  };
  const path =
    position.path === "/" ? screenPath("core.threads") : position.path;
  const route = path
    ? resolve(
        runtime,
        path,
        workspaceId,
        serverIds ?? group.serverIds,
        selection,
      )
    : null;
  if (
    route?.error === "Unknown server" ||
    route?.error === "Unknown workspace"
  ) {
    route.recovery = groups.flatMap(({ id, name, serverIds }) => {
      const target = resolve(
        runtime,
        path.replace(/^\/w\/[^/]+\//, "/w/" + segment(id) + "/"),
        id,
        serverIds,
      );
      return target.screen && target.context.serverId
        ? [{ name, context: target.context }]
        : [];
    });
  }
  useEffect(() => {
    if (route?.error === "Module unavailable") model.select(workspaceId);
    if (!route?.screen) return;
    const ref = route.context.resource;
    if (ref && route.screen.parameters === 1) {
      const previous = model.recent.get(workspaceId) ?? [];
      model.recent.set(
        workspaceId,
        [
          ref,
          ...previous.filter(
            (r) =>
              r.id !== ref.id ||
              r.serverId !== ref.serverId ||
              r.type !== ref.type,
          ),
        ].slice(0, 8),
      );
    }
    // Workspace switching and Back to threads resume the work surface.
    if (route.screen.path.split("/")[0] !== "settings")
      model.paths.set(workspaceId, { path, serverId: route.context.serverId });
    model.select(workspaceId);
    if (location.pathname === "/")
      history.replaceState(history.state, "", path + model.search);
  }, [model, path, workspaceId, route?.screen]);
  return {
    group,
    route,
    navigation,
    switchWorkspace: (id: string) =>
      open(model.paths.get(id)?.path ?? "/w/" + segment(id) + "/threads"),
    back: position.index > 0 ? () => history.back() : undefined,
    forward:
      position.index < position.last ? () => history.forward() : undefined,
  };
}
