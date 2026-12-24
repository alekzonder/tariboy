import { useEffect, useState } from "react";
import type {
  LocationOptions,
  Navigation,
  ResourceRef,
  WorkspaceContext,
} from "@tariboy/ui-sdk";
import type { Registry, RegisteredScreen } from "./registry";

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
  workspaceId: string,
  serverIds: readonly string[],
  selection?: ResourceRef,
) {
  const [position, setPosition] = useState({ path: "", index: 0, last: 0 });
  useEffect(() => {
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
  }, []);
  const navigation: Navigation = {
    href(id, options = {}) {
      const screen = runtime.screens().find((screen) => screen.id === id);
      if (!screen) throw new Error("Unknown screen " + id);
      return address(screen, workspaceId, options);
    },
    open(id, options) {
      const path = navigation.href(id, options);
      if (options?.target === "new") {
        window.open(path, "_blank", "noopener");
      } else if (path !== location.pathname) {
        const index = (history.state?.tariboyIndex ?? 0) + 1;
        history.pushState({ tariboyIndex: index }, "", path);
        setPosition({ path, index, last: index });
      }
    },
  };
  const path =
    position.path === "/" ? navigation.href("core.threads") : position.path;
  return {
    route: path
      ? resolve(runtime, path, workspaceId, serverIds, selection)
      : null,
    navigation,
    back: position.index > 0 ? () => history.back() : undefined,
    forward:
      position.index < position.last ? () => history.forward() : undefined,
  };
}
