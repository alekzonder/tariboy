import { useState } from "react";
import {
  Activity,
  Button,
  Failure,
  Journal,
  Panel,
  Toast,
} from "@tariboy/design-system";
import { Catalog } from "./catalog";
export default { title: "Patterns/Feedback" };
export function States() {
  const [notice, set] = useState(false);
  const [logs, show] = useState(false);
  return (
    <Catalog title="Activity and feedback">
      <div className="samples">
        {["Working", "Idle", "Stopped", "Failed", "Reset", "Paused"].map(
          (state) => (
            <Activity key={state} state={state} />
          ),
        )}
      </div>
      <Failure>
        The repository is read-only.
        <Button variant="outlined" onClick={() => show(true)}>
          View logs
        </Button>
      </Failure>
      <div className="samples">
        <Button variant="outlined" onClick={() => set(!notice)}>
          {notice ? "Dismiss" : "Show confirmation"}
        </Button>
      </div>
      {notice && <Toast>Settings saved</Toast>}
      {logs && (
        <Panel title="View logs" close={() => show(false)}>
          <Journal>
            {"10:34 core   Iteration started\n10:35 shim   Permission denied"}
          </Journal>
        </Panel>
      )}
    </Catalog>
  );
}
