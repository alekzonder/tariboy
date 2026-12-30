import { ChevronRight, Layers, Plus } from "lucide-react";
import { Button, Checkbox } from "@tariboy/design-system";
import { defineModule, Link, useNavigation } from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { useWorkbench } from "../runtime/provider";
import { useLayout } from "./inspector";
import { Sections } from "./settings";
import { WorkspacePage } from "./workspace";

export const core = defineModule({
  id: "core",
  activate(ctx) {
    ctx.screens.register({
      id: "interface",
      title: "Interface",
      scope: "workspace",
      path: "settings",
      component: Interface,
    });
    ctx.screens.register({
      id: "workspace",
      title: "Workspace settings",
      scope: "workspace",
      path: "settings/workspace",
      component: WorkspacePage,
    });
    ctx.screens.register({
      id: "membership",
      title: "Edit membership",
      scope: "workspace",
      path: "settings/workspace/servers",
      component: WorkspacePage,
    });
    ctx.screens.register({
      id: "createWorkspace",
      title: "New workspace",
      scope: "workspace",
      path: "settings/workspace/new",
      component: WorkspacePage,
    });
    ctx.screens.register({
      id: "connection",
      title: "Connection",
      scope: "server",
      path: "settings/connection",
      component: WorkspacePage,
    });
    ctx.screens.register({
      id: "moduleSettings",
      title: "Module settings",
      scope: "server",
      path: "settings/modules/:name",
      component: () => null,
    });
    for (const [id, title] of [
      ["configuration", "Configuration"],
      ["daemon", "Daemon"],
      ["logs", "Logs"],
    ]) {
      ctx.screens.register({
        id,
        title,
        path: "settings/" + id,
        scope: "server",
        component: () => null,
      });
    }
    return threads.activate(ctx);
  },
});

function Interface() {
  const { model, group } = useWorkbench();
  const layout = useLayout(true);
  const nav = useNavigation();
  return (
    <div className="settings-page">
      <h1>Interface</h1>
      <h2>Layout</h2>
      <p>
        These preferences apply to {group.name}. Drag a panel edge in Threads to
        resize it.
      </p>
      <div className="settings-list">
        {(["sidebar", "inspector"] as const).map((panel) => (
          <Checkbox
            key={panel}
            label={
              panel === "sidebar"
                ? "Show sidebar"
                : "Show inspector when available"
            }
            checked={layout.panels[panel]}
            onChange={() => layout.panels.toggle(panel)}
          />
        ))}
      </div>
      {layout.groups.some((g) => g.rows.length > 0) && (
        <Sections modern layout={layout} />
      )}
      <div className="membership">
        <h2>Workspaces</h2>
        <Button onClick={() => nav.open("core.createWorkspace")}>
          <Plus aria-hidden />
          New workspace
        </Button>
      </div>
      <p>Choose a workspace to manage its servers.</p>
      <div className="settings-list">
        {model.store.getState().groups.map(({ id, name, serverIds }) => (
          <Link
            key={id}
            className="item"
            screen="core.workspace"
            workspaceId={id}
          >
            <Layers aria-hidden />
            <span>{name}</span>
            <small>
              {serverIds.length} {serverIds.length === 1 ? "server" : "servers"}
            </small>
            <ChevronRight aria-hidden />
          </Link>
        ))}
      </div>
    </div>
  );
}
