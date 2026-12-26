import {
  Component,
  createContext,
  useState,
  useEffect,
  useContext,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import {
  DataProvider,
  ModuleProvider,
  WorkspaceProvider,
  type ResourceRef,
  type SearchContext,
  type DataHost,
  type ConnectionState,
} from "@tariboy/ui-sdk";
import { Skeleton } from "@tariboy/design-system";
import { useStore } from "zustand";
import { compatible } from "@tariboy/client";
import { accepts, restrict } from "./modules/catalog";
import { unavailable } from "./connections";
import {
  createWorkspaces,
  type Workspaces,
  type Workspace,
} from "./workspaces";
import { useHistory, type Route } from "./navigation";
import type { Registry, RegisteredWidget } from "./registry";

export class Boundary extends Component<
  { children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? (
      <p role="alert">This component is unavailable.</p>
    ) : (
      this.props.children
    );
  }
}

const WorkbenchContext = createContext<{
  runtime: Registry;
  profileKey: string;
  scope(owner: string): {
    available: boolean;
    data: DataHost;
    workspace: SearchContext["workspace"];
    cached: SearchContext["cached"];
  };
  renderModule(owner: string, child: ReactNode): ReactNode;
  widgets: Registry["widgets"];
  widget(entry: RegisteredWidget): ReactNode;
  route: Route;
  model: Workspaces;
  group: Workspace;
  switchWorkspace: (id: string) => void;
  back?: () => void;
  forward?: () => void;
  slot(name: string): ReactNode;
  main: ReactNode;
} | null>(null);

export function useWorkbench() {
  const ctx = useContext(WorkbenchContext);
  if (!ctx) throw new Error("Missing workbench provider");
  return ctx;
}

export function Provider({
  runtime,
  workspaceId = "default",
  serverIds,
  workspaces,
  selection,
  children,
}: {
  runtime: Registry;
  workspaceId?: string;
  serverIds?: readonly string[];
  workspaces?: Workspaces;
  selection?: ResourceRef;
  children: ReactNode;
}) {
  useSyncExternalStore(runtime.subscribe, runtime.snapshot, runtime.snapshot);
  const [model] = useState(
    () =>
      workspaces ??
      createWorkspaces(
        serverIds || workspaceId !== "default"
          ? { servers: [], workspaceId }
          : undefined,
      ),
  );
  useEffect(() => {
    const abort = new AbortController();
    void model.load(abort.signal);
    return () => {
      abort.abort();
      model.connections.close();
    };
  }, [model]);
  const state = useStore(model.store);
  const states = useStore(model.connections.states);
  const { group, route, navigation, back, forward, switchWorkspace } =
    useHistory(runtime, model, serverIds, selection);
  if (!route)
    return (
      <div className="workspace-loading">
        <Skeleton label="Loading workspace…" rows={5} />
      </div>
    );
  const workspace = route.context;
  // Workspace widgets can hold local state from any member's current profile.
  const profileKey = JSON.stringify([
    group.id,
    ...group.serverIds.map((id) => [id, states[id]?.profileId]),
  ]);
  function bind(owner: string) {
    const requirements = runtime.requirements(owner);
    const allowed = (id: string) =>
      group.serverIds.includes(id) &&
      (!requirements || accepts(requirements, states[id], true));
    const members = state.servers.filter((s) => allowed(s.id));
    const connection = (id: string): ConnectionState =>
      (allowed(id) &&
        states[id] &&
        (requirements ? restrict(requirements, states[id]) : states[id])) || {
        status: "offline",
        apis: {},
      };
    const rpc = (id: string) =>
      allowed(id) ? model.connections.rpc(id) : unavailable;
    const { cached, ...hooks } = model.queries.hooks(connection, rpc);
    const data: DataHost = {
      connection,
      rpc,
      threadAttachments: (id) =>
        compatible(connection(id).apis.core, "1.9.0")
          ? model.connections.threadAttachments(id)
          : undefined,
      servers: (req) =>
        req
          ? members.filter((s) =>
              compatible(connection(s.id).apis[req.api], req.version),
            )
          : members,
      ...hooks,
      usePreference(owner, key, initial, options) {
        const state =
          options.scope === "server" ? connection(options.serverId) : undefined;
        return model.preferences.useValue(
          group.id,
          state?.status === "connecting" && !state.apis.core
            ? undefined
            : state?.profileId,
          owner,
          key,
          initial,
          options,
        );
      },
    };
    const context = { ...workspace };
    context.apiAvailable = ({ serverId, api, version }) =>
      data
        .servers({ api, version })
        .some((s) => !serverId || s.id === serverId);
    const available =
      !requirements ||
      !Object.keys(requirements.required).length ||
      members.length > 0;
    return { available, data, cached, workspace: context };
  }
  const host = bind("core");
  const scope = (owner: string) =>
    runtime.requirements(owner) ? bind(owner) : host;
  const renderModule = (owner: string, child: ReactNode, nested = slot) => {
    const { workspace, data, available } = scope(owner);
    if (!available) return null;
    return (
      <WorkspaceProvider value={{ workspace, navigation, slot: nested }}>
        <DataProvider value={data}>
          <ModuleProvider value={owner}>{child}</ModuleProvider>
        </DataProvider>
      </WorkspaceProvider>
    );
  };
  const widgets = (name: string) =>
    runtime.widgets(name).filter((widget) => {
      try {
        const { available, workspace } = scope(widget.owner);
        return available && (!widget.when || widget.when(workspace));
      } catch {
        return false;
      }
    });
  function slot(
    name: string,
    parents: string[] = [],
    entry?: RegisteredWidget,
  ): ReactNode {
    if (parents.includes(name)) return null;
    const visible = entry ? [entry] : widgets(name);
    if (!visible.length) return null;
    const nested = (child: string) => slot(child, [...parents, name]);
    return (
      <>
        {visible.map(({ key, owner, component: Widget }) => (
          <Boundary key={key + profileKey}>
            {renderModule(owner, <Widget />, nested)}
          </Boundary>
        ))}
      </>
    );
  }
  const screen = route.screen;
  const target = screen && scope(screen.owner);
  const main = screen && target && (
    <Boundary
      key={JSON.stringify([
        screen.key,
        route.path,
        workspace.serverId ? states[workspace.serverId]?.profileId : profileKey,
      ])}
    >
      {!target.available ||
      (workspace.serverId &&
        runtime.requirements(screen.owner) &&
        !target.data.servers().some((s) => s.id === workspace.serverId)) ? (
        <p role="status">
          Required APIs unavailable. Reconnect a compatible server in Workspace
          settings.
        </p>
      ) : (
        renderModule(screen.owner, <screen.component />)
      )}
    </Boundary>
  );
  return (
    <WorkspaceProvider value={{ workspace: host.workspace, navigation, slot }}>
      <DataProvider value={host.data}>
        <WorkbenchContext.Provider
          value={{
            runtime,
            profileKey,
            scope,
            renderModule,
            widgets,
            widget: (entry) => slot(entry.slot, [], entry),
            model,
            group,
            switchWorkspace,
            route,
            back,
            forward,
            slot,
            main,
          }}
        >
          {children}
        </WorkbenchContext.Provider>
      </DataProvider>
    </WorkspaceProvider>
  );
}
