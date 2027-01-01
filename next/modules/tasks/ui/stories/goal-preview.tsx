import { useState } from "react";
import {
  Button,
  Disclosure,
  ListItem,
  SettingsForm,
  Sheet,
  WorkspaceShell,
} from "@tariboy/design-system";
import { Settings2 } from "lucide-react";
import { TaskGoal } from "../src/task-goal";
import { Avatar, rank, tasks } from "./data";
import "./tokens.css";
import "./demo.css";

const assignments = tasks
  .filter(
    (t) => t.assignee === "ben" && ["Open", "In progress"].includes(t.status),
  )
  .sort(rank);
export function GoalPreview({ paused = false }: { paused?: boolean }) {
  const [open, show] = useState(true);
  const [stopped, stop] = useState(paused);
  const [pinned, pin] = useState("");
  const close = () => show(false);
  function change(key: string) {
    pin(key);
    stop(false);
  }
  return (
    <div className="tasks-demo">
      <WorkspaceShell
        title="ben"
        sidebar={
          <Disclosure title="Studio A" open>
            <ListItem active onClick={() => show(true)}>
              <Avatar name="ben" />
              ben
            </ListItem>
          </Disclosure>
        }
        action={<span className="task-source">Studio A · Demo data</span>}
      >
        <div className="task-main">
          <div className="task-top">
            <h1>ben</h1>
            <Button variant="outlined" onClick={() => show(true)}>
              <Settings2 aria-hidden /> Agent settings
            </Button>
          </div>
          <div className="catalog">
            <div className="examples">
              <h2>Reconnect recovery</h2>
              <p>
                Keep the original request ID when the client reconnects.
                Investigate duplicate starts on Studio A.
              </p>
            </div>
          </div>
        </div>
        {open && (
          <div className="studio agent-settings">
            <Sheet title="Agent settings · Demo data" close={close}>
              <SettingsForm
                submit={close}
                footer={
                  <>
                    <Button variant="outlined" onClick={close}>
                      Cancel
                    </Button>
                    <Button type="submit" variant="action" disabled>
                      Save changes
                    </Button>
                  </>
                }
              >
                <div>
                  <Disclosure title="Basics">
                    <small>ben · Studio A · session</small>
                  </Disclosure>
                  <Disclosure title="Model">
                    <small>Use the project default.</small>
                  </Disclosure>
                  <Disclosure title="Run">
                    <small>Fresh session · No interval</small>
                  </Disclosure>
                  <TaskGoal
                    agent="ben"
                    rows={assignments}
                    current={pinned || assignments[0].key}
                    pinned={pinned}
                    paused={stopped}
                    onPin={change}
                    onReset={() => change("")}
                  />
                </div>
              </SettingsForm>
            </Sheet>
          </div>
        )}
      </WorkspaceShell>
    </div>
  );
}
