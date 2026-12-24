import { useEffect, useState } from "react";
import {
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
  usePreference,
  useWorkspaceContext,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import { CirclePlus, MessagesSquare } from "lucide-react";
import { matchesThread, serverName, threadList } from "./api";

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
  const { serverId, params } = useWorkspaceContext();
  const { data, errors, isLoading } = useWorkspaceWatch(threadList, {});
  const [filter, setFilter] = useState("");
  const rows = data.flatMap(({ serverId, value }) =>
    (value ?? []).map((thread) => ({
      serverId,
      thread,
      server: serverName(servers, serverId),
    })),
  );
  const matches = rows.filter(({ thread, server }) =>
    matchesThread(thread, server, filter),
  );
  if (!compact && !rows.length && !errors.length)
    return (
      <Session empty>
        <EmptyState title={isLoading ? "Loading threads…" : "No threads yet"}>
          {isLoading ? null : servers.length ? (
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
  if (compact && !rows.length) return null;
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
          {isLoading && <p role="status">Loading threads…</p>}
          {rows.length > 0 && (
            <div className="field" style={{ marginBlock: "var(--tb-space-4)" }}>
              <SearchInput
                aria-label="Filter threads"
                value={filter}
                placeholder="Filter by title, directory or server"
                onChange={(event) => setFilter(event.target.value)}
              />
            </div>
          )}
          {rows.length > 0 && !matches.length && <p>No matching threads</p>}
        </>
      )}
      {matches.map(({ serverId: id, server, thread }) => {
        const title = thread.title || thread.native_title || "Untitled thread";
        return (
          <Link
            key={id + "/" + thread.id}
            screen="core.thread"
            serverId={id}
            params={{ id: thread.id }}
            className="item"
            aria-current={
              id === serverId && params.id === thread.id ? "page" : undefined
            }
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
              id={thread.id}
              serverId={id}
              status={thread.status}
              updated={thread.updated_at}
              current={id === serverId && params.id === thread.id}
              compact={compact}
            />
          </Link>
        );
      })}
    </div>
  );
}

function ThreadActivity({
  id,
  serverId,
  status,
  updated,
  current,
  compact,
}: {
  id: string;
  serverId: string;
  status: string;
  updated: string;
  current: boolean;
  compact: boolean;
}) {
  const revision = updated + " " + status;
  const [seen, mark] = usePreference<string | undefined>(
    "seen/" + id,
    undefined,
    { scope: "server", serverId },
  );
  useEffect(() => {
    if (!seen || (current && seen !== revision)) mark(revision);
  }, [seen, current, revision]);
  return (
    <Activity
      state={
        compact && !current && seen && seen !== revision && status === "ready"
          ? "Updated"
          : status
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
