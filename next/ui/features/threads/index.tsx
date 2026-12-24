import { defineModule } from "@tariboy/ui-sdk";
import { CreateThread } from "./create";
import { Thread } from "./conversation";
import { ThreadList, ThreadNavigation } from "./sidebar";

export const threads = defineModule({
  id: "core",
  activate({ screens, slots }) {
    screens.register({
      id: "threads",
      title: "Threads",
      path: "threads",
      scope: "workspace",
      component: ThreadList,
    });
    screens.register({
      id: "newThread",
      title: "New thread",
      path: "threads/new",
      scope: "workspace",
      component: CreateThread,
    });
    screens.register({
      id: "thread",
      title: "Thread",
      path: "threads/:id",
      scope: "server",
      component: Thread,
    });
    slots.register("sidebar.sections", {
      id: "recentThreads",
      component: () => <ThreadList compact />,
    });
    slots.register("sidebar.navigation", {
      id: "threads",
      component: ThreadNavigation,
    });
  },
});
