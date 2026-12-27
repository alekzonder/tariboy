import { useState } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import {
  Skeleton,
  Activity,
  EmptyState,
  SearchInput,
  Session,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  Link,
  useServers,
  useConnection,
  useWorkspaceContext,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import { CirclePlus, MessagesSquare } from "lucide-react";
import { matchesThread, serverName, threadList, useSeen } from "./api";

export function ThreadNavigation() {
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

export function ThreadList({ compact = false }: { compact?: boolean }) {
  const servers = useServers();
  const { resource } = useWorkspaceContext();
  const { data, errors, isLoading } = useWorkspaceWatch(threadList, {});
  const [filter, setFilter] = useState("");
  const rows = data.flatMap(({ serverId, value }) =>
    (value ?? [])
      .filter((thread) => !thread.agent)
      .map((thread) => ({
        serverId,
        thread,
        server: serverName(servers, serverId),
      })),
  );
  const matches = rows.filter(({ thread }) => matchesThread(thread, filter));
  if (!isLoading && !compact && !rows.length && !errors.length)
    return (
      <Session empty>
        <EmptyState title="No threads yet">
          {servers.length ? (
            <Link
              screen="core.newThread"
              className="item"
              style={{ justifyContent: "center" }}
            >
              <CirclePlus aria-hidden />
              Create your first thread
            </Link>
          ) : (
            "Add a server in Workspace settings to start a conversation."
          )}
        </EmptyState>
      </Session>
    );
  if (compact && !rows.length)
    return isLoading ? <Skeleton label="Loading threads…" rows={3} /> : null;
  return (
    <div
      className={compact ? undefined : "column thread-page"}
      style={{
        marginBlock: compact ? "var(--tb-space-10)" : undefined,
        overflowWrap: "anywhere",
      }}
    >
      {!compact && (
        <>
          <div className="line">
            <h1>Threads</h1>
            <Link
              screen="core.newThread"
              className="item"
              style={{ width: "auto" }}
            >
              <CirclePlus aria-hidden />
              Create thread
            </Link>
          </div>
          {errors.map(({ serverId, error }) => (
            <ServerError key={serverId} id={serverId} message={error.message} />
          ))}
          {isLoading && (
            <Skeleton label="Loading threads…" rows={rows.length ? 1 : 6} />
          )}
          {rows.length > 0 && (
            <div className="field" style={{ marginBlock: "var(--tb-space-4)" }}>
              <SearchInput
                aria-label="Filter threads"
                value={filter}
                placeholder="Filter by title"
                onChange={(event) => setFilter(event.target.value)}
              />
            </div>
          )}
          {!isLoading && rows.length > 0 && !matches.length && (
            <p>No matching threads</p>
          )}
        </>
      )}
      {matches.map(({ serverId: id, server, thread }) => {
        const title = thread.title || thread.native_title || "Untitled thread";
        const current =
          resource?.type === "core.thread" &&
          resource.serverId === id &&
          resource.id === thread.id;
        return (
          <Link
            key={id + "/" + thread.id}
            screen="core.thread"
            serverId={id}
            params={{ id: thread.id }}
            className="item"
            aria-current={current ? "page" : undefined}
            title={[title, server, thread.cwd].join(" · ")}
          >
            <span style={{ flex: 1 }}>
              {title}
              <br />
              <small style={{ color: "var(--tb-color-secondary)" }}>
                {server} · {thread.cwd}
              </small>
            </span>
            <ThreadActivity
              thread={thread}
              serverId={id}
              compact={compact && !current}
            />
          </Link>
        );
      })}
    </div>
  );
}

function ThreadActivity({
  thread,
  serverId,
  compact,
}: {
  thread: CoreThreadGetResult;
  serverId: string;
  compact: boolean;
}) {
  const seen = useSeen(serverId, thread);
  const pending = thread.permissions?.length ?? 0;
  return (
    <Activity
      state={
        pending
          ? "permission · " + pending
          : compact && !seen && thread.status === "ready"
            ? "Updated"
            : thread.status
      }
    />
  );
}

function ServerError({ id, message }: { id: string; message: string }) {
  const { status } = useConnection(id);
  return (
    <ValidationMessage>
      {serverName(useServers(), id)} ·{" "}
      {status === "signed-out"
        ? "Sign in through Workspace settings."
        : message}
    </ValidationMessage>
  );
}
