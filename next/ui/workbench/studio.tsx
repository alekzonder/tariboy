import { useEffect, useLayoutEffect, useState, useRef } from "react";
import type { ReactNode } from "react";
import {
  ActivityErrors,
  AgentStatus,
  NewAgentButton,
} from "../features/threads/agents";
import {
  needsYou,
  useAgentActivity,
  type AgentRow,
} from "../features/threads/agents/activity";
import { LibraryLink } from "../features/threads/library";
import { useThreadPages } from "../features/threads/pages";
import { useAgentInspector, type useLayout } from "./inspector";
import { AgentInspector } from "../features/threads/agents/history";
import {
  Search,
  Pin,
  PinOff,
  Plus,
  Bell,
  Bot,
  ArrowLeft,
  Settings2,
  Settings as Gear,
} from "lucide-react";
import {
  Skeleton,
  Button,
  IconButton,
  Panel,
  WorkspaceShell,
  ThreadPagination,
  Choice,
} from "@tariboy/design-system";
import {
  Link,
  useWorkspaceContext,
  useNavigation,
  usePreference,
  useQuery,
  useServers,
  useWatch,
  serverName,
} from "@tariboy/ui-sdk";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import type { FirstResources } from "../features/threads/library/environment";
import type { FirstAttachments } from "../features/threads/attachments";
import {
  Thread,
  InitialPrompt,
  ThreadPanel,
} from "../features/threads/conversation";
import { SessionSettings, harnessName } from "../features/threads/session";
import {
  ArchiveHost,
  ArchiveButton,
  ArchiveLink,
} from "../features/threads/archive";
import { threadGet, archiveVersion } from "../features/threads/api";
import { useWorkbench } from "../runtime/provider";
import { Preferences } from "./daemon/preferences";
import { WorkspaceMenu } from "./workspace";
import { OperationServerPicker } from "../features/operations";
import { Launch, type Project, basename } from "../features/threads/launch";

type Row = Project & { thread: CoreThreadGetResult };
function title({ thread }: Row) {
  return (
    thread.title ||
    thread.native_title ||
    harnessName(thread.harness) + " session #" + thread.id
  );
}
function when(value: string) {
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return { group: "Recent", age: "" };
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (date >= today)
    return {
      group: "Today",
      age:
        minutes < 1
          ? "Now"
          : minutes < 60
            ? minutes + "m"
            : Math.floor(minutes / 60) + "h",
    };
  today.setDate(today.getDate() - 1);
  if (date >= today)
    return {
      group: "Yesterday",
      age: date.toLocaleTimeString("en-GB", {
        hour: "2-digit",
        minute: "2-digit",
      }),
    };
  today.setDate(today.getDate() - 6);
  return {
    group: date >= today ? "Previous 7 days" : "Earlier",
    age: date.toLocaleDateString("en-US", { month: "short", day: "numeric" }),
  };
}

function usePins(serverId: string) {
  return usePreference<string[]>("pinned", [], { scope: "server", serverId });
}

function Pinnable({
  serverId,
  id,
  label,
  pinned,
  children,
}: {
  serverId: string;
  id: string;
  label: string;
  pinned: boolean;
  children: ReactNode;
}) {
  const [pins, set] = usePins(serverId);
  if (pins.includes(id) !== pinned) return null;
  return (
    <div className="pin-row">
      {children}
      <IconButton
        icon={pinned ? PinOff : Pin}
        label={(pinned ? "Unpin " : "Pin ") + label}
        onClick={() =>
          set(pinned ? pins.filter((p) => p !== id) : [...pins, id])
        }
      />
    </div>
  );
}

function ThreadRow({
  row,
  current,
  pinned = false,
}: {
  row: Row;
  current?: Row;
  pinned?: boolean;
}) {
  const { thread, serverId, server } = row;
  const state =
    thread.permissions?.length || thread.status === "permission"
      ? "Needs approval"
      : ["starting", "generating", "running"].includes(thread.status)
        ? "Working"
        : thread.status === "interrupted"
          ? "Interrupted"
          : "";
  return (
    <Pinnable
      serverId={serverId}
      id={"thread/" + thread.id}
      label={title(row) + " · " + server}
      pinned={pinned}
    >
      <div className="archive-recent">
        <Link
          screen="core.thread"
          serverId={serverId}
          params={{ id: thread.id }}
          className="item"
          title={title(row) + " · " + server + " · " + row.cwd}
          aria-current={
            serverId === current?.serverId && thread.id === current.thread.id
              ? "page"
              : undefined
          }
        >
          <span>{title(row)}</span>
          <time dateTime={thread.updated_at}>
            {when(thread.updated_at).age}
          </time>
          <small>
            {basename(row.cwd)} · {server}
          </small>
          {state && <strong data-status={thread.status}>{state}</strong>}
        </Link>
        <ArchiveButton thread={thread} serverId={serverId} title={title(row)} />
      </div>
    </Pinnable>
  );
}

function PinnedThread({
  serverId,
  id,
  current,
}: {
  serverId: string;
  id: string;
  current?: Row;
}) {
  const servers = useServers();
  const { data: thread } = useQuery(threadGet, { id }, { serverId });
  if (!thread || thread.archived_at || thread.agent) return null;
  return (
    <ThreadRow
      pinned
      current={current}
      row={{
        serverId,
        thread,
        server: serverName(servers, serverId),
        cwd: thread.cwd,
      }}
    />
  );
}

function PinnedThreads({
  serverId,
  rows,
  current,
}: {
  serverId: string;
  rows: Row[];
  current?: Row;
}) {
  const [pins] = usePins(serverId);
  return pins
    .filter((pin) => pin.startsWith("thread/"))
    .map((pin) => {
      const id = pin.slice(7);
      const row = rows.find(
        (r) => r.serverId === serverId && r.thread.id === id,
      );
      return row ? (
        <ThreadRow key={id} pinned current={current} row={row} />
      ) : (
        <PinnedThread key={id} serverId={serverId} id={id} current={current} />
      );
    });
}

function AgentLink({ row, pinned }: { row: AgentRow; pinned: boolean }) {
  const {
    serverId,
    value: {
      agent: { name },
    },
  } = row;
  const server = serverName(useServers(), serverId);
  const ctx = useWorkspaceContext();
  const selected =
    ctx.screen === "core.agent" &&
    ctx.serverId === serverId &&
    ctx.params.name === name;
  return (
    <Pinnable
      serverId={serverId}
      id={"agent/" + name}
      label={name + " · " + server}
      pinned={pinned}
    >
      <Link
        screen="core.agent"
        serverId={serverId}
        params={{ name }}
        className="item agent-link"
        title={name + " · " + server}
        aria-current={selected ? "page" : undefined}
      >
        <Bot />
        <span>{name}</span>
        <AgentStatus row={row} />
        <small>{server}</small>
      </Link>
    </Pinnable>
  );
}

function Rail({
  rows,
  current,
  search,
  pages,
}: {
  rows: Row[];
  current?: Row;
  search: () => void;
  pages: ReturnType<typeof useThreadPages>;
}) {
  const { screen, apiAvailable, serverId, params } = useWorkspaceContext();
  const servers = useServers();
  const { page, count } = pages;
  const agents = useAgentActivity();
  const rail = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (rail.current) rail.current.scrollTop = 0;
  }, [page]);
  useLayoutEffect(() => {
    rail.current
      ?.querySelector('[aria-current="page"]')
      ?.scrollIntoView?.({ block: "nearest" });
  }, [
    page,
    rows.length,
    current?.serverId,
    current?.thread.id,
    serverId,
    params.name,
    agents.rows.length,
  ]);
  function agentLinks(pinned: boolean) {
    return agents.rows.map((row) => (
      <AgentLink
        key={row.serverId + "/" + row.value.agent.name}
        row={row}
        pinned={pinned}
      />
    ));
  }
  const groups = Map.groupBy(rows, (row) => when(row.thread.updated_at).group);
  return (
    <>
      <WorkspaceMenu />
      <Button className="item studio-search" onClick={search}>
        <Search />
        Search<kbd>Ctrl K</kbd>
      </Button>
      <Link
        screen="core.needsYou"
        className="item studio-search"
        aria-current={screen === "core.needsYou" ? "page" : undefined}
      >
        <Bell />
        Needs you
        <small aria-hidden>{agents.rows.filter(needsYou).length}</small>
      </Link>
      <Link
        screen="core.agents"
        className="item studio-search"
        aria-current={screen === "core.agents" ? "page" : undefined}
      >
        <Bot />
        All agents<small aria-hidden>{agents.rows.length}</small>
      </Link>
      <LibraryLink cwd={current?.cwd} />
      {apiAvailable?.({ api: "core", version: archiveVersion }) && (
        <ArchiveLink />
      )}
      <div ref={rail} className="studio-threads">
        <nav aria-label="Pinned" className="agent-pins">
          <h2>
            <Pin />
            Pinned
          </h2>
          {servers.map(({ id }) => (
            <PinnedThreads
              key={id}
              serverId={id}
              rows={rows}
              current={current}
            />
          ))}
          {agentLinks(true)}
        </nav>
        <div className="line rail-heading">
          <h2>Threads</h2>
          <Link
            className="icon"
            aria-label="New thread"
            title="New thread"
            screen="core.newThread"
          >
            <Plus />
          </Link>
        </div>
        <nav aria-label="Recent threads">
          {Array.from(groups, ([heading, entries]) => (
            <div key={heading} className="thread-day">
              <h2>{heading}</h2>
              {entries.map((row) => (
                <ThreadRow
                  key={row.serverId + "/" + row.thread.id}
                  row={row}
                  current={current}
                />
              ))}
            </div>
          ))}
          {pages.isLoading
            ? !rows.length && <Skeleton label="Loading threads…" rows={6} />
            : !rows.length && !pages.errors.length && <p>No recent threads</p>}
          {pages.errors.map((e) => (
            <p key={e.serverId}>
              {serverName(servers, e.serverId)} · {e.error.message}
            </p>
          ))}
        </nav>
        <ThreadPagination
          disabled={pages.isLoading}
          page={page}
          count={count}
          change={pages.change}
        />
        <nav aria-label="Agents">
          <div className="line rail-heading">
            <h2>Agents</h2>
            <NewAgentButton compact />
          </div>
          <ActivityErrors errors={agents.errors} />
          {agents.loading ? (
            <Skeleton label="Loading agents…" rows={2} />
          ) : (
            !agents.rows.length && !agents.errors.length && <p>No agents yet</p>
          )}
          {agentLinks(false)}
        </nav>
      </div>
    </>
  );
}

export type StudioOptions = {
  extra?: ReactNode;
  namespace?: string;
  reset?: boolean;
};
type Props = StudioOptions & {
  layout: ReturnType<typeof useLayout>;
  tools: ReactNode;
  notices: ReactNode;
  search: () => void;
  children: ReactNode;
};

export function Studio({
  extra,
  namespace = "",
  reset,
  layout,
  tools,
  notices,
  search,
  children,
}: Props) {
  const { route, group, model, profileKey, back, forward } = useWorkbench();
  const nav = useNavigation();
  const [dialog, open] = useState(false);
  const preferences = route.screen?.path.split("/")[0] === "settings";
  const origin = useRef(route.context);
  useEffect(() => {
    if (!preferences) origin.current = route.context;
  }, [preferences, route.context]);
  const [initial, send] = useState<{
    path: string;
    text: string;
    attachments?: FirstAttachments;
    resources?: FirstResources;
    profile?: string;
  }>();
  const servers = useServers();
  const { screen, serverId, params } = route.context;
  const settingsRoute =
    screen === "core.threadAction" &&
    params.action === "settings" &&
    !route.error;
  const chat = (screen === "core.thread" && !route.error) || settingsRoute;
  const home =
    (screen === "core.threads" || screen === "core.newThread") && !route.error;
  const { data: thread, stale } = useWatch(
    threadGet,
    { id: params.id ?? "" },
    { serverId: chat && serverId ? serverId : "" },
  );
  const selected =
    chat && thread && serverId
      ? {
          serverId,
          server: serverName(servers, serverId),
          cwd: thread.cwd,
          thread,
        }
      : undefined;
  const list = useThreadPages(
    profileKey,
    selected?.thread.archived_at ? undefined : selected,
    chat && serverId && !selected?.thread.archived_at
      ? JSON.stringify([serverId, params.id])
      : undefined,
  );
  const rows = list.rows.map(({ thread, serverId }) => ({
    serverId,
    server: serverName(servers, serverId),
    cwd: thread.cwd,
    thread,
  }));
  const current =
    selected ??
    (chat
      ? rows.find((r) => r.serverId === serverId && r.thread.id === params.id)
      : undefined);
  const [navigation, sidebar] = layout.groups;
  const inspector = useAgentInspector(
    screen === "core.agent" && !route.error,
    layout,
  );
  const recent = model.recent
    .get(group.id)
    ?.find(
      (r) => r.type === "core.thread" && group.serverIds.includes(r.serverId),
    );
  const entered = useRef<string>(undefined);
  const storageKey = "tariboy.last." + namespace + "." + group.id;
  const lastId = current?.thread.archived_at ? undefined : current?.thread.id;
  useEffect(() => {
    if (!lastId || !serverId) return;
    entered.current = storageKey;
    const profile = model.connections.profile(serverId);
    if (!profile?.identity && !namespace) return;
    try {
      sessionStorage.setItem(
        storageKey,
        JSON.stringify({ serverId, id: lastId, identity: profile?.identity }),
      );
    } catch {
      /* Optional tab history. */
    }
  }, [storageKey, lastId, serverId, model, namespace]);
  useEffect(() => {
    if (entered.current === storageKey) return;
    if (screen !== "core.threads") {
      entered.current = storageKey;
      return;
    }
    let active = true;
    try {
      if (reset) sessionStorage.removeItem(storageKey);
      const last = JSON.parse(sessionStorage.getItem(storageKey) ?? "null");
      if (
        !last ||
        typeof last.id !== "string" ||
        !group.serverIds.includes(last.serverId)
      ) {
        entered.current = storageKey;
        return;
      }
      const profile = model.connections.profile(last.serverId);
      if (!profile) return;
      if (
        profile.identity !== last.identity ||
        (!profile.identity && !namespace)
      ) {
        entered.current = storageKey;
        return;
      }
      void threadGet
        .bind(profile.rpc)({ id: last.id })
        .then(
          (lastThread) => {
            if (!active || profile !== model.connections.profile(last.serverId))
              return;
            entered.current = storageKey;
            if (lastThread.archived_at) return;
            nav.open("core.thread", {
              serverId: last.serverId,
              params: { id: last.id },
            });
          },
          () => {
            if (active) entered.current = storageKey;
          },
        );
    } catch {
      entered.current = storageKey;
    }
    return () => {
      active = false;
    };
  }, [
    storageKey,
    screen,
    profileKey,
    model,
    group,
    reset,
    namespace,
    nav,
    list.isLoading,
  ]);
  useEffect(() => {
    open(false);
    if (initial?.path !== route.path) send(undefined);
  }, [route.path, profileKey]);
  const name =
    screen === "core.agent"
      ? params.name
      : home
        ? "New thread"
        : current
          ? title(current)
          : (route.screen?.title ?? "Threads");
  function closeSettings() {
    if (settingsRoute && current)
      nav.open("core.thread", {
        serverId: current.serverId,
        params: { id: current.thread.id },
      });
    else open(false);
  }
  function returnToThreads() {
    const { screen, workspaceId, serverId, params } = origin.current;
    const target =
      model.store.getState().groups.find((g) => g.id === workspaceId) ?? group;
    if (
      (screen === "core.thread" ||
        screen === "core.agent" ||
        screen === "core.library") &&
      serverId &&
      target.serverIds.includes(serverId) &&
      target.id === workspaceId
    )
      nav.open(screen, { workspaceId, serverId, params });
    else
      nav.open(
        ["core.newThread", "core.agents", "core.needsYou"].includes(screen)
          ? screen
          : "core.threads",
        {
          workspaceId: target.id,
        },
      );
  }
  if (preferences)
    return (
      <Preferences tools={tools} returnTo={returnToThreads}>
        {children}
      </Preferences>
    );
  const index = rows.findIndex(
    (r) => r.serverId === serverId && r.thread.id === params.id,
  );
  const next = rows[index + 1] ?? rows[index - 1];
  const studio = (
    <div className="studio">
      <WorkspaceShell
        panels={inspector.panels}
        title={name}
        navigationKey={route.path}
        back={back}
        forward={forward}
        sidebar={
          <>
            <Rail pages={list} rows={rows} current={current} search={search} />
            <div className="studio-modules">
              {notices}
              {sidebar.content}
            </div>
            <div className="studio-navigation">
              {navigation.content}
              <Link className="item studio-settings" screen="core.interface">
                <Gear aria-hidden /> Settings
              </Link>
            </div>
          </>
        }
        inspector={inspector.content}
        action={
          <>
            {chat && current && (
              <ArchiveButton
                thread={current.thread}
                serverId={current.serverId}
                title={title(current)}
                touch
              />
            )}
            {chat && current && !current.thread.archived_at && (
              <IconButton
                label="Thread settings"
                icon={Settings2}
                aria-haspopup="dialog"
                onClick={() => open(true)}
              />
            )}
            <div className="studio-tools">
              {back && (
                <IconButton
                  className="mobile-back"
                  label="Back to previous screen"
                  icon={ArrowLeft}
                  onClick={back}
                />
              )}
              {extra}
              {tools}
            </div>
          </>
        }
      >
        {home ? (
          <Launch
            key={profileKey}
            empty={<WorkspaceMenu empty />}
            projects={list.projects.map((p) => ({
              ...p,
              server: serverName(servers, p.serverId),
            }))}
            loading={list.isLoading}
            errors={list.errors.map((e) => serverName(servers, e.serverId))}
            recent={recent}
            launch={(serverId, id, text, attachments, resources) => {
              const target = { serverId, params: { id } };
              if (text || attachments)
                send({
                  profile: model.connections.profile(serverId)?.id,
                  path: nav.href("core.thread", target).split("?")[0],
                  text,
                  attachments,
                  resources,
                });
              nav.open("core.thread", target);
            }}
          />
        ) : settingsRoute ? (
          <Thread />
        ) : (
          <OperationServerPicker.Provider value={Choice}>
            <InitialPrompt.Provider
              value={
                chat &&
                serverId &&
                initial?.path === route.path &&
                initial.profile === model.connections.localProfile(serverId)?.id
                  ? {
                      text: initial.text,
                      attachments: initial.attachments,
                      resources: initial.resources,
                      consumed: () => send(undefined),
                    }
                  : undefined
              }
            >
              <ThreadPanel.Provider
                value={
                  chat
                    ? { open: () => open(true), preview: current?.thread }
                    : undefined
                }
              >
                <AgentInspector.Provider value={inspector.value}>
                  {children}
                </AgentInspector.Provider>
              </ThreadPanel.Provider>
            </InitialPrompt.Provider>
          </OperationServerPicker.Provider>
        )}
      </WorkspaceShell>
      {selected &&
        !selected.thread.archived_at &&
        (dialog || settingsRoute) && (
          <Panel title="Thread settings" close={closeSettings}>
            <SessionSettings
              stale={stale}
              key={JSON.stringify([
                profileKey,
                selected.serverId,
                selected.thread.id,
              ])}
              thread={selected.thread}
              serverId={selected.serverId}
              server={selected.server}
              close={closeSettings}
            />
          </Panel>
        )}
    </div>
  );
  return (
    <ArchiveHost
      profileKey={profileKey}
      next={next && { serverId: next.serverId, id: next.thread.id }}
    >
      {studio}
    </ArchiveHost>
  );
}
