import { useState } from "react";
import { Layers, Settings } from "lucide-react";
import { IconButton, Panel, Button, Choice } from "@tariboy/design-system";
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
  const [settings, open] = useState(false);
  return (
    <>
      {empty ? (
        <Button
          variant="outlined"
          onClick={() => open(true)}
          aria-haspopup="dialog"
        >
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
            onClick={() => open(true)}
            aria-haspopup="dialog"
          />
        </div>
      )}
      {settings && (
        <Panel title="Workspace settings" close={() => open(false)}>
          <WorkspaceSettings Access={Access} />
        </Panel>
      )}
    </>
  );
}
