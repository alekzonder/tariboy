import {
  WorkspaceShell,
  Caption,
  ListItem,
  Disclosure,
  Session,
  EmptyState,
} from "@tariboy/design-system";
import { Bot, CirclePlus } from "lucide-react";
import { useState } from "react";
export default { title: "Patterns/WorkspaceShell", component: WorkspaceShell };
export function Sidebar() {
  const [title, select] = useState("New thread");
  return (
    <WorkspaceShell
      title={title}
      sidebar={
        <>
          <ListItem onClick={() => select("New thread")}>
            <CirclePlus />
            New thread
          </ListItem>
          <Disclosure title="Agents" open>
            <ListItem
              onClick={() => select("developer")}
              active={title === "developer"}
            >
              <Bot />
              developer
            </ListItem>
          </Disclosure>
        </>
      }
    >
      <Session empty>
        <EmptyState title={title} />
      </Session>
    </WorkspaceShell>
  );
}

export function WithInspector() {
  return (
    <WorkspaceShell
      title="Threads"
      sidebar={<Caption>Threads</Caption>}
      inspector={
        <Disclosure title="Details" open>
          Default workspace
        </Disclosure>
      }
    >
      <Session empty>
        <EmptyState title="No threads yet" />
      </Session>
    </WorkspaceShell>
  );
}
