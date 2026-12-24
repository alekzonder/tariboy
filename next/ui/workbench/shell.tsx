import { WorkspaceShell, EmptyState, Session } from "@tariboy/design-system";
import { Link } from "@tariboy/ui-sdk";
import { useWorkbench } from "../runtime/provider";
import { Servers } from "./servers";

export function Workbench() {
  const { route, back, forward, slot, main } = useWorkbench();
  return (
    <WorkspaceShell
      navigationKey={route.path}
      title={route.screen?.title ?? route.error ?? route.context.screen}
      back={back}
      forward={forward}
      action={slot("workspace.toolbar")}
      sidebar={
        <>
          <Servers />
          {slot("sidebar.navigation")}
          {slot("sidebar.sections")}
        </>
      }
      inspector={slot("context.sections")}
    >
      {route.error ? (
        <Session empty>
          <EmptyState title={route.error}>
            <Link screen="core.threads">Return to Threads</Link>
          </EmptyState>
        </Session>
      ) : (
        main
      )}
    </WorkspaceShell>
  );
}
