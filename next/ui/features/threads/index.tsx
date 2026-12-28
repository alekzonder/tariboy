import { Info, Skeleton } from "@tariboy/design-system";
import {
  defineModule,
  useSlotContext,
  Link,
  useWorkspaceWatch,
  useWatch,
  useWorkspaceContext,
  useServers,
} from "@tariboy/ui-sdk";
import { Link2 } from "lucide-react";
import { serverName, threadGet, threadList, threadPending } from "./api";
import { actions, onThread, registerThreadActions } from "./commands";
import { ThreadAction } from "./settings";
import { CreateThread, Fields } from "./create";
import { Thread } from "./conversation";
import { AgentSettings } from "./agents/settings";
import { useAgentActivity } from "./agents/activity";
import { ArchiveBrowser } from "./archive";
import { AgentScreen, AgentOverview } from "./agents";
import { ThreadList, ThreadNavigation } from "./sidebar";

function ThreadDetails() {
  const { serverId, params } = useWorkspaceContext();
  const servers = useServers();
  const {
    data: thread,
    error,
    isLoading,
  } = useWatch(threadGet, { id: params.id }, { serverId: serverId! });
  if (!thread && isLoading && !error)
    return <Skeleton label="Loading thread…" rows={5} />;
  if (!thread) return <p>{error?.message ?? "Thread not found"}</p>;
  return (
    <section style={{ padding: "var(--tb-space-9)" }}>
      <strong>Thread details</strong>
      <Info
        rows={{
          Server: serverName(servers, serverId!),
          Directory: thread.cwd,
          Harness: thread.harness,
          Status: thread.status,
          Model: thread.model || "Default",
          Effort: thread.effort || "Default",
          Policy: thread.permission_mode || "Unspecified",
          ...(thread.request_id ? { "Turn ID": thread.request_id } : {}),
          ...(thread.reason ? { Reason: thread.reason } : {}),
        }}
      />
      {Object.entries(actions).map(([action, title]) => (
        <Link
          className="item"
          key={action}
          screen="core.threadAction"
          serverId={serverId}
          params={{ id: thread.id, action }}
        >
          {title}
        </Link>
      ))}
    </section>
  );
}

export const threads = defineModule({
  id: "core",
  activate({ screens, slots, commands, attention }) {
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
      async execute(ctx, nav, notifications) {
        const path = nav.href(ctx.screen, {
          serverId: ctx.serverId,
          params: ctx.params,
        });
        await navigator.clipboard.writeText(
          new URL(path, location.origin).href,
        );
        notifications.toast({
          type: "success",
          message: "Link copied",
          display: "toast",
        });
      },
    });
    registerThreadActions(commands);
    attention.register({
      id: "permissions",
      source: function usePermissions() {
        const { data, staleServerIds } = useWorkspaceWatch(threadPending, {});
        return data
          .filter((row) => !staleServerIds.includes(row.serverId))
          .flatMap(({ serverId, value }) =>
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
      id: "agents",
      title: "All agents",
      path: "agents",
      scope: "workspace",
      component: AgentOverview,
    });
    screens.register({
      id: "needsYou",
      title: "Needs you",
      path: "needs-you",
      scope: "workspace",
      component: AgentOverview,
    });
    screens.register({
      id: "agent",
      title: "Agent",
      path: "agents/:name",
      scope: "server",
      component: AgentScreen,
    });
    slots.register("thread.fields", {
      id: "fields",
      component: function ThreadFields() {
        return <Fields {...useSlotContext("thread.fields")} />;
      },
    });
    slots.register("agent.settings", {
      id: "settings",
      component: function Settings() {
        return <AgentSettings {...useSlotContext("agent.settings")} />;
      },
    });
    slots.register("image.agents", {
      id: "agents",
      component: function ImageAgents() {
        const { serverId, digest } = useSlotContext("image.agents");
        const { rows } = useAgentActivity();
        const agents = rows.filter(
          (row) =>
            row.serverId === serverId && row.value.agent.digest === digest,
        );
        return (
          <>
            {!!agents.length && <h3>Used by</h3>}
            {agents.map(({ value: { agent } }) => (
              <Link
                key={agent.name}
                screen="core.agent"
                serverId={serverId}
                params={{ name: agent.name }}
              >
                {agent.name}
              </Link>
            ))}
          </>
        );
      },
    });
    screens.register({
      id: "archive",
      title: "Archive",
      path: "archive",
      scope: "workspace",
      component: ArchiveBrowser,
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
    screens.register({
      id: "threadAction",
      title: "Thread",
      path: "threads/:id/:action",
      scope: "server",
      component: ThreadAction,
    });
    slots.register("context.sections", {
      id: "details",
      title: "Thread details",
      when: onThread,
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
