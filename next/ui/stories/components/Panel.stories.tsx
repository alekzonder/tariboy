import { Panel, Button, Info } from "@tariboy/design-system";
import { useState } from "react";
import { Catalog } from "../catalog";
export default { title: "Components/Panel", component: Panel };
export function Dialog() {
  const [open, set] = useState(true);
  return (
    <Catalog title="Dialog">
      <div className="samples">
        <Button variant="outlined" onClick={() => set(true)}>
          View details
        </Button>
      </div>
      {open && (
        <Panel title="Iteration details" close={() => set(false)}>
          <Info
            rows={{
              Agent: "developer",
              Trigger: "Manual",
              Status: "Completed",
              Directory: "/home/agent/github/tariboy/next",
            }}
          />
        </Panel>
      )}
    </Catalog>
  );
}
