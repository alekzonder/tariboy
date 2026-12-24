import { Info } from "@tariboy/design-system";
import {
  defineModule,
  useWorkspaceWatch,
  useWatch,
  useWorkspaceContext,
  useServers,
} from "@tariboy/ui-sdk";
import { Link2 } from "lucide-react";
import { matchesThread, serverName, threadList } from "./api";
import { CreateThread } from "./create";
import { Thread } from "./conversation";
import { ThreadList, ThreadNavigation } from "./sidebar";

function ThreadDetails() {
  const { serverId, params } = useWorkspaceContext();
  const servers = useServers();
  const { data, error, isLoading } = useWatch(
    threadList,
    {},
    { serverId: serverId! },
  );
  const thread = data?.find((t) => t.id === params.id);
  if (!thread)
    return (
      <p>
        {error?.message ?? (isLoading ? "Loading thread…" : "Thread not found")}
      </p>
    );
  return (
    <section style={{ padding: "var(--tb-space-9)" }}>
      <strong>Thread details</strong>
      <Info
        rows={{
          Server: serverName(servers, serverId!),
          Directory: thread.cwd,
          Harness: thread.harness,
          Status: thread.status,
        }}
      />
    </section>
  );
}

export const threads = defineModule({
  id: "core",
  activate({ screens, slots, commands, search, attention, notifications }) {
    commands.register({
      id: "create",
      title: "New thread",
      execute: (_, nav) => nav.open("core.newThread"),
      when: (ctx) =>
        ctx.screen !== "core.newThread" &&
        !!ctx.apiAvailable?.({ api: "core", version: threadList.version }),
    });
    commands.register({
      id: "list",
      title: "Threads",
      execute: (_, nav) => nav.open("core.threads"),
      when: (ctx) => ctx.screen !== "core.threads",
    });
    commands.register({
      id: "copy",
      title: "Copy link",
      icon: Link2,
      when: (ctx) => !!ctx.resource,
      async execute(ctx, nav) {
        const path = nav.href(ctx.screen, {
          serverId: ctx.serverId,
          params: ctx.params,
        });
        await navigator.clipboard.writeText(
          new URL(path, location.origin).href,
        );
        notifications.toast({ type: "success", message: "Link copied" });
      },
    });
    search.register({
      id: "threads",
      title: "Threads",
      search(query, { servers, cached }) {
        return servers.flatMap(({ id: serverId }) =>
          (cached(threadList, {}, serverId) ?? []).flatMap((thread) => {
            const title =
              thread.title || thread.native_title || "Untitled thread";
            if (!matchesThread(thread, serverName(servers, serverId), query))
              return [];
            return [
              {
                title,
                resource: { type: "core.thread", serverId, id: thread.id },
              },
            ];
          }),
        );
      },
    });
    attention.register({
      id: "permissions",
      source: function usePermissions() {
        const { data } = useWorkspaceWatch(threadList, {});
        return data.flatMap(({ serverId, value }) =>
          (value ?? []).flatMap((thread) =>
            (thread.permissions ?? []).map((request) => ({
              id: request.PermissionID,
              title:
                (thread.title || thread.native_title || "Untitled thread") +
                " · " +
                (request.Category || "Permission"),
              resource: { serverId, type: "core.thread", id: thread.id },
            })),
          ),
        );
      },
    });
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
    slots.register("context.sections", {
      id: "details",
      title: "Thread details",
      when: (ctx) =>
        ctx.screen === "core.thread" &&
        !!ctx.apiAvailable?.({
          api: "core",
          version: threadList.version,
          serverId: ctx.serverId,
        }),
      component: ThreadDetails,
    });
    slots.register("sidebar.sections", {
      id: "recentThreads",
      title: "Recent threads",
      component: () => <ThreadList compact />,
    });
    slots.register("sidebar.navigation", {
      id: "threads",
      title: "Thread navigation",
      component: ThreadNavigation,
    });
  },
});
