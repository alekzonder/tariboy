import { EmptyState, Session } from "@tariboy/design-system";
import { defineModule, Link, useWorkspaceContext } from "@tariboy/ui-sdk";
import { CirclePlus, MessagesSquare } from "lucide-react";

function ThreadNavigation() {
  const { screen } = useWorkspaceContext();
  return (
    <nav aria-label="Threads">
      <Link
        className="item"
        screen="core.newThread"
        aria-current={screen === "core.newThread" ? "page" : undefined}
      >
        <CirclePlus aria-hidden /> New thread
      </Link>
      <Link
        className="item"
        screen="core.threads"
        aria-current={screen === "core.threads" ? "page" : undefined}
      >
        <MessagesSquare aria-hidden /> Threads
      </Link>
    </nav>
  );
}

function Threads() {
  const { screen } = useWorkspaceContext();
  return (
    <Session empty>
      <EmptyState
        title={screen === "core.newThread" ? "New thread" : "No threads yet"}
      >
        Connect a server to start a conversation.
      </EmptyState>
    </Session>
  );
}

export const threads = defineModule({
  id: "core",
  activate({ screens, slots }) {
    screens.register({
      id: "threads",
      title: "Threads",
      path: "threads",
      scope: "workspace",
      component: Threads,
    });
    screens.register({
      id: "newThread",
      title: "New thread",
      path: "threads/new",
      scope: "workspace",
      component: Threads,
    });
    screens.register({
      id: "thread",
      title: "Thread",
      path: "threads/:id",
      scope: "server",
      component: Threads,
    });
    slots.register("sidebar.navigation", {
      id: "threads",
      component: ThreadNavigation,
    });
  },
});
