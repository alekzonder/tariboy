import { useState } from "react";
import { Layers, Settings } from "lucide-react";
import { IconButton, Button, Choice } from "@tariboy/design-system";
import { useNavigation } from "@tariboy/ui-sdk";
import { useWorkbench } from "../runtime/provider";
import { WorkspaceSettings } from "./servers";

function Access({ initial }: { initial: string }) {
  const [mode, set] = useState(initial);
  return (
    <div className="studio-field">
      Access
      <Choice
        label="Access"
        value={mode}
        change={set}
        options={["Local", "Secure"]}
      />
      <input type="hidden" name="mode" value={mode} />
    </div>
  );
}

export function WorkspaceMenu({ empty = false }: { empty?: boolean }) {
  const { group, model, switchWorkspace } = useWorkbench();
  const nav = useNavigation();
  return (
    <>
      {empty ? (
        <Button variant="outlined" onClick={() => nav.open("core.workspace")}>
          <Settings />
          Manage servers
        </Button>
      ) : (
        <div className="line workspace-menu">
          <Choice
            label="Workspace"
            value={group.id}
            change={switchWorkspace}
            className="workspace-switch"
            options={model.store
              .getState()
              .groups.map((g) => ({ label: g.name, value: g.id }))}
          >
            <Layers aria-hidden />
          </Choice>
          <IconButton
            label="Workspace settings"
            icon={Settings}
            onClick={() => nav.open("core.workspace")}
          />
        </div>
      )}
    </>
  );
}

export function WorkspacePage() {
  const { route } = useWorkbench();
  return (
    <div className="settings-page workspace-page">
      <WorkspaceSettings Access={Access} detail={route.context.serverId} />
    </div>
  );
}
