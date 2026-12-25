import { createStore } from "zustand/vanilla";
import type { ResourceRef, Server } from "@tariboy/ui-sdk";
import { createConnections, type Fixture } from "./connections";
import { createQueries } from "./queries";
import { createPreferences } from "./preferences";

type Entry = Omit<Server, "id">;
export type Workspace = { id: string; name: string; serverIds: string[] };
type Registry = { servers: Server[]; groups: Workspace[]; active: string };
const key = "tariboy.workspaces";
const activeKey = "tariboy.activeWorkspace";
const uid = () => crypto.randomUUID();

function label(name: string) {
  if (!name?.trim()) throw new Error("Enter a name.");
  return name.trim();
}
export function validateServer({ name, url, mode }: Entry): Entry {
  const parsed = URL.parse(url);
  if (
    !parsed ||
    parsed.username ||
    parsed.password ||
    parsed.search ||
    parsed.hash
  )
    throw new Error(
      "Enter an absolute URL without credentials, a query or a fragment.",
    );
  const host = parsed.hostname;
  if (mode === "local") {
    if (
      parsed.protocol !== "http:" ||
      !(
        host === "localhost" ||
        host === "[::1]" ||
        /^127(\.\d+){3}$/.test(host)
      )
    )
      throw new Error("Local servers need an HTTP loopback address.");
  } else if (mode !== "secure" || parsed.protocol !== "https:")
    throw new Error("Secure servers need HTTPS.");
  return { name: label(name), url: url.trim(), mode };
}

function initial(servers: Server[], id = "default"): Registry {
  return {
    servers,
    groups: [{ id, name: "Default", serverIds: servers.map((s) => s.id) }],
    active: id,
  };
}
function restore(raw: string): Registry {
  const { servers, groups, active } = JSON.parse(raw) as Registry;
  const ids = new Set<string>();
  function check(id: string) {
    if (
      typeof id !== "string" ||
      !/^[-\w]+$/.test(id) ||
      id in Object.prototype ||
      ids.has(id)
    )
      throw new Error("Invalid saved ID");
    ids.add(id);
    return id;
  }
  const list = servers.map((s) => ({ id: check(s.id), ...validateServer(s) }));
  if (!groups.length) throw new Error("Missing workspace");
  const saved = groups.map((g) => ({
    id: check(g.id),
    name: label(g.name),
    serverIds: Array.from(
      new Set(g.serverIds.filter((id) => list.some((s) => s.id === id))),
    ),
  }));
  const selected = localStorage.getItem(activeKey) ?? active;
  return {
    servers: list,
    groups: saved,
    active: saved.find((g) => g.id === selected)?.id ?? saved[0].id,
  };
}

export type Workspaces = ReturnType<typeof createWorkspaces>;
export function createWorkspaces(
  options?: {
    servers: Server[];
    workspaceId?: string;
    search?: string;
  } & Partial<Fixture>,
) {
  const store = createStore<Registry & { ready: boolean; warning?: string }>(
    () => ({
      ...initial(options?.servers ?? [], options?.workspaceId),
      ready: !!options,
    }),
  );
  const queries = createQueries();
  const recent = new Map<string, ResourceRef[]>();
  const paths = new Map<string, { path: string; serverId?: string }>();
  const connections = createConnections(
    (id, prefix): Promise<void> => {
      queries.clear(id);
      for (const [group, refs] of recent)
        recent.set(
          group,
          refs.filter((ref) => ref.serverId !== id),
        );
      for (const [group, route] of paths)
        if (route.serverId === id) paths.delete(group);
      return preferences.clear(id, prefix);
    },
    !options,
    options?.client
      ? {
          client: options.client,
          apis: options.apis,
          threadAttachments: options.threadAttachments,
        }
      : undefined,
  );
  const preferences = createPreferences(
    !options,
    connections.localProfile,
    () =>
      store.setState({
        warning:
          "Storage for drafts and saved preferences is unavailable. Changes may not be saved or cleared on this device.",
      }),
  );
  const state = store.getState;
  let saved: string | null = null;
  let persist = !options;
  function save(change: Partial<Registry>) {
    store.setState(change);
    if (!persist) return;
    const { groups, servers, active } = state();
    try {
      if (change.groups || change.servers) {
        if (localStorage.getItem(key) !== saved) {
          persist = false;
          store.setState({
            warning:
              "Workspaces changed in another tab. Changes here are temporary. Reload to see the saved workspaces.",
          });
          return;
        }
        const next = JSON.stringify({ groups, servers });
        localStorage.setItem(key, next);
        saved = next;
      }
      if (change.active) localStorage.setItem(activeKey, active);
      return true;
    } catch {
      store.setState({
        warning: "Workspace changes are only available in this tab.",
      });
    }
  }
  function server(id: string) {
    const item = state().servers.find((s) => s.id === id);
    if (!item) throw new Error("Unknown server");
    return item;
  }
  async function load(signal: AbortSignal) {
    if (!state().ready) {
      let data: Registry | undefined;
      try {
        saved = localStorage.getItem(key);
        if (saved !== null) data = restore(saved);
      } catch {
        persist = false;
        store.setState({
          warning: "Could not read saved workspaces. Changes stay in this tab.",
          ready: true,
        });
        return;
      }
      if (!data) {
        try {
          const response = await fetch("/ui/config", {
            signal,
            cache: "no-store",
            redirect: "error",
          });
          if (response.ok) {
            const entry = (await response.json()).default_server;
            if (entry)
              data = initial([{ ...validateServer(entry), id: uid() }]);
          } else if (response.status !== 404) throw new Error("Invalid config");
        } catch {
          if (signal.aborted) return;
          store.setState({
            warning: "Could not load UI Host settings. Add a server here.",
          });
        }
        if (signal.aborted) return;
        save(data ?? initial([]));
      } else store.setState(data);
      store.setState({ ready: true });
    }
    for (const s of state().servers) void connections.start(s);
  }
  function editGroup(id: string, patch: Partial<Workspace>) {
    save({
      groups: state().groups.map((g) => (g.id === id ? { ...g, ...patch } : g)),
    });
  }
  function include(group: string, id: string, value: boolean) {
    const current = state().groups.find((g) => g.id === group)!;
    const ids = new Set(current.serverIds);
    if (value) ids.add(id);
    else ids.delete(id);
    editGroup(group, { serverIds: [...ids] });
  }
  return {
    store,
    connections,
    queries,
    preferences,
    paths,
    recent,
    search: options?.search ?? "",
    load,
    include,
    select(id: string) {
      if (state().active !== id) save({ active: id });
    },
    addGroup(name: string) {
      const id = uid();
      save({
        groups: [...state().groups, { id, name: label(name), serverIds: [] }],
      });
      return id;
    },
    rename(id: string, name: string) {
      editGroup(id, { name: label(name) });
    },
    removeGroup(id: string) {
      const groups = state().groups.filter((g) => g.id !== id);
      if (!groups.length) throw new Error("Keep at least one workspace.");
      paths.delete(id);
      recent.delete(id);
      save({ groups, active: groups[0].id });
      return groups[0].id;
    },
    saveServer(group: string, entry: Entry, id?: string) {
      const next = { id: id ?? uid(), ...validateServer(entry) };
      if (id) {
        const old = server(id);
        const committed = save({
          servers: state().servers.map((s) => (s.id === id ? next : s)),
        });
        if (old.url !== next.url || old.mode !== next.mode)
          void connections.disconnect(
            id,
            "forget",
            committed ? old.url : undefined,
          );
      } else {
        save({ servers: [...state().servers, next] });
        include(group, next.id, true);
      }
      void connections.start(next);
    },
    forget(id: string) {
      const old = server(id);
      const committed = save({
        servers: state().servers.filter((s) => s.id !== id),
        groups: state().groups.map((g) => ({
          ...g,
          serverIds: g.serverIds.filter((s) => s !== id),
        })),
      });
      void connections.disconnect(
        id,
        "forget",
        committed ? old.url : undefined,
      );
    },
    disconnect: connections.disconnect,
    reconnect: (id: string) => connections.reconnect(server(id)),
    login: (id: string, credentials: Parameters<typeof connections.start>[1]) =>
      connections.start(server(id), credentials),
  };
}
