import {
  Component,
  createContext,
  useContext,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { WorkspaceProvider, type ResourceRef } from "@tariboy/ui-sdk";
import { useHistory, type Route } from "./navigation";
import type { Registry } from "./registry";

class Boundary extends Component<{ children: ReactNode }, { failed: boolean }> {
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
  route: Route;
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
  serverIds = [],
  selection,
  children,
}: {
  runtime: Registry;
  workspaceId?: string;
  serverIds?: readonly string[];
  selection?: ResourceRef;
  children: ReactNode;
}) {
  useSyncExternalStore(runtime.subscribe, runtime.snapshot, runtime.snapshot);
  const { route, navigation, back, forward } = useHistory(
    runtime,
    workspaceId,
    serverIds,
    selection,
  );
  if (!route) return <p role="status">Loading workspace…</p>;
  const workspace = route.context;
  const slot = (name: string, parents: string[] = []): ReactNode => {
    if (parents.includes(name)) return null;
    const widgets = runtime.widgets(name).filter((widget) => {
      try {
        return !widget.when || widget.when(workspace);
      } catch {
        return false;
      }
    });
    if (!widgets.length) return null;
    const nested = (child: string) => slot(child, [...parents, name]);
    return (
      <WorkspaceProvider value={{ workspace, navigation, slot: nested }}>
        {widgets.map(({ key, component: Widget }) => (
          <Boundary key={key}>
            <Widget />
          </Boundary>
        ))}
      </WorkspaceProvider>
    );
  };
  const screen = route.screen;
  const main = screen && (
    <Boundary key={screen.key + route.path}>
      <screen.component />
    </Boundary>
  );
  return (
    <WorkspaceProvider value={{ workspace, navigation, slot }}>
      <WorkbenchContext.Provider value={{ route, back, forward, slot, main }}>
        {children}
      </WorkbenchContext.Provider>
    </WorkspaceProvider>
  );
}
