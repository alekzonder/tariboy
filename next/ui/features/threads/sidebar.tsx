import { useState } from "react";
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
  useWatch,
  useWorkspaceContext,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import { CirclePlus, MessagesSquare } from "lucide-react";
import { serverName, threadList } from "./api";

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
    [thread.title, thread.native_title, thread.cwd, server]
      .join(" ")
      .toLowerCase()
      .includes(filter.toLowerCase()),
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
      className={compact ? undefined : "column"}
      style={{
        marginBlock: compact ? "var(--tb-space-10)" : "7vh",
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
            <div
              className="field"
              style={{ marginBlock: "var(--tb-space-16)" }}
            >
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
            <Activity state={thread.status} />
          </Link>
        );
      })}
    </div>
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

export function Thread() {
  const { serverId, params } = useWorkspaceContext();
  const servers = useServers();
  const { data, error, isLoading } = useWatch(
    threadList,
    {},
    { serverId: serverId! },
  );
  const thread = data?.find((row) => row.id === params.id);
  return (
    <Session empty>
      <div style={{ margin: "auto", overflowWrap: "anywhere" }}>
        {thread ? (
          <EmptyState
            title={thread.title || thread.native_title || "Untitled thread"}
          >
            {serverName(servers, serverId!)} · {thread.cwd} · {thread.status}
          </EmptyState>
        ) : (
          <EmptyState
            title={
              error
                ? "Server unavailable"
                : isLoading
                  ? "Loading thread…"
                  : "Thread not found"
            }
          >
            {error?.message}
          </EmptyState>
        )}
      </div>
    </Session>
  );
}
