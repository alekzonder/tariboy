import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  ChevronRight,
  Search,
  X,
} from "lucide-react";
import {
  Button,
  IconButton,
  SearchInput,
  Skeleton,
  ThreadPagination,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  Link,
  useMutation,
  useNavigation,
  useServers,
  useWorkspaceContext,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import type { CoreThreadGetResult as Thread } from "@tariboy/core-client";
import {
  archivedPage,
  archiveVersion,
  serverName,
  threadArchive,
  threadRestore,
} from "./api";
import { mergePages, pageSize, type Cursor } from "./pages";
import "./archive.css";

type Browse = { query: string; active?: boolean; cursor?: Cursor };
type Target = { serverId: string; id: string };
type Undo = Target & { reopen: boolean };
const ArchiveContext = createContext<{
  browse: Browse;
  setBrowse: (value: Browse) => void;
  moved: (target: Target) => void;
  error: (message: string) => void;
} | null>(null);

export function ArchiveHost({
  profileKey,
  children,
  next,
}: {
  profileKey: string;
  children: ReactNode;
  next?: Target;
}) {
  const [browse, setBrowse] = useState<Browse>({ query: "" });
  const [undo, setUndo] = useState<Undo>();
  const [error, setError] = useState("");
  // Reset archive state without remounting workspace settings when a server joins.
  const [profile, setProfile] = useState(profileKey);
  if (profile !== profileKey) {
    setProfile(profileKey);
    setBrowse({ query: "" });
    setUndo(undefined);
    setError("");
  }
  const { screen, serverId, params } = useWorkspaceContext();
  const nav = useNavigation();
  const current = useRef<{
    profileKey: string;
    screen: string;
    serverId?: string;
    id: string;
  } | null>(null);
  useLayoutEffect(() => {
    current.current = { profileKey, screen, serverId, id: params.id };
    if (screen === "core.archive") setUndo(undefined);
    return () => {
      current.current = null;
    };
  }, [screen, serverId, params.id, profileKey]);
  function moved(target: Target) {
    const route = current.current;
    if (route?.profileKey !== profileKey) return;
    const reopen =
      route.screen === "core.thread" &&
      route.serverId === target.serverId &&
      route.id === target.id;
    setError("");
    setUndo({ ...target, reopen });
    if (reopen) {
      if (next)
        nav.open("core.thread", {
          serverId: next.serverId,
          params: { id: next.id },
        });
      else nav.open("core.newThread");
    }
  }
  useEffect(() => {
    if (!undo) return;
    const timer = setTimeout(() => setUndo(undefined), 8000);
    return () => clearTimeout(timer);
  }, [undo]);
  return (
    <ArchiveContext.Provider
      value={{ browse, setBrowse, moved, error: setError }}
    >
      {children}
      {error ? (
        <div className="archive-undo" role="alert">
          {error}
          <IconButton
            label="Dismiss"
            icon={X}
            onClick={() => {
              setUndo(undefined);
              setError("");
            }}
          />
        </div>
      ) : (
        undo && (
          <div className="archive-undo" role="status">
            <Archive />
            <span>Thread archived</span>
            <Restore
              target={undo}
              done={() => {
                setUndo(undefined);
                if (current.current?.profileKey === profileKey && undo.reopen)
                  nav.open("core.thread", {
                    serverId: undo.serverId,
                    params: { id: undo.id },
                  });
              }}
            >
              Undo
            </Restore>
            <IconButton
              icon={X}
              label="Dismiss"
              onClick={() => setUndo(undefined)}
            />
          </div>
        )
      )}
    </ArchiveContext.Provider>
  );
}

export function ArchiveLink() {
  const { screen } = useWorkspaceContext();
  const { data, isLoading, errors } = useWorkspaceWatch(archivedPage, {
    scope: "archived",
    limit: 1,
  });
  const ctx = useContext(ArchiveContext);
  return (
    <Link
      className="item studio-search"
      screen="core.archive"
      aria-current={screen === "core.archive" ? "page" : undefined}
      onClick={() => ctx?.setBrowse({ query: "" })}
    >
      <Archive />
      Archive
      {!isLoading && !errors.length && (
        <small aria-hidden>{data.reduce((n, r) => n + r.value.total, 0)}</small>
      )}
    </Link>
  );
}

export function ArchiveButton({
  thread,
  serverId,
  title,
  touch = false,
}: {
  thread: Thread;
  serverId: string;
  title: string;
  touch?: boolean;
}) {
  const { apiAvailable } = useWorkspaceContext();
  const host = useContext(ArchiveContext);
  const { mutate, isPending } = useMutation(threadArchive, { serverId });
  if (
    !host ||
    !apiAvailable?.({ api: "core", version: archiveVersion, serverId }) ||
    thread.archived_at ||
    thread.request_id ||
    thread.permissions?.length ||
    ["starting", "running", "generating", "permission", "cancelling"].includes(
      thread.status,
    ) ||
    (thread.run_id && thread.status !== "ready")
  )
    return null;
  const id = thread.id;
  return (
    <IconButton
      icon={Archive}
      label={touch ? "Archive thread" : "Archive " + title}
      className={touch ? "archive-touch" : undefined}
      disabled={isPending}
      onClick={async () => {
        try {
          await mutate({ id });
          host.moved({ serverId, id });
        } catch {
          host.error("Could not archive thread.");
        }
      }}
    />
  );
}

function Restore({
  target: { serverId, id },
  children,
  label,
  done,
}: {
  target: Target;
  children?: ReactNode;
  label?: string;
  done?: () => void;
}) {
  const host = useContext(ArchiveContext);
  const { mutate, isPending, error } = useMutation(threadRestore, { serverId });
  async function restore() {
    try {
      await mutate({ id });
      done?.();
    } catch {
      host?.error("Could not restore thread.");
    }
  }
  if (label)
    return (
      <IconButton
        icon={ArchiveRestore}
        label={label}
        disabled={isPending}
        onClick={restore}
      />
    );
  return (
    <>
      <Button disabled={isPending} onClick={restore}>
        {children}
      </Button>
      {!host && error && <ValidationMessage>{error.message}</ValidationMessage>}
    </>
  );
}

export function ArchivedComposer() {
  const { serverId, params } = useWorkspaceContext();
  return (
    <div className="archive-read">
      <span>
        <Archive />
        Archived
      </span>
      <Restore target={{ serverId: serverId!, id: params.id }}>
        <ArchiveRestore />
        Restore thread
      </Restore>
    </div>
  );
}

export function ArchiveBack() {
  const nav = useNavigation();
  const host = useContext(ArchiveContext);
  return (
    <div className="archive-back">
      <Button
        onClick={() => {
          if (host?.browse.active) host.setBrowse({ query: host.browse.query });
          nav.open("core.archive");
        }}
      >
        <ArrowLeft />
        Back to archive
      </Button>
    </div>
  );
}

export function ArchiveBrowser() {
  const host = useContext(ArchiveContext);
  const [local, setLocal] = useState<Browse>({ query: "" });
  const { browse, setBrowse } = host ?? { browse: local, setBrowse: setLocal };
  const { query, active, cursor } = browse;
  const input = useRef<HTMLInputElement>(null);
  const servers = useServers();
  const nav = useNavigation();
  const [submitted, submit] = useState(query.trim());
  useEffect(() => {
    input.current?.focus();
  }, []);
  useEffect(() => {
    const timer = setTimeout(() => submit(query.trim()), 180);
    return () => clearTimeout(timer);
  }, [query]);
  const result = useWorkspaceWatch(archivedPage, {
    limit: pageSize,
    query: submitted,
    scope: active ? "active" : "archived",
    ...(cursor
      ? {
          anchor_time: cursor.thread.archived_at ?? cursor.thread.updated_at,
          anchor_id: cursor.thread.id,
          inclusive: cursor.direction === "next",
        }
      : {}),
  });
  const { rows, page, count, total } = mergePages(result.data, cursor);
  const loading = result.isLoading || query.trim() !== submitted;
  function change(step: -1 | 1) {
    const edge = rows.at(step === 1 ? -1 : 0);
    if (edge)
      setBrowse({
        ...browse,
        cursor: { ...edge, direction: step === 1 ? "next" : "previous" },
      });
  }
  return (
    <section className="column archive-index">
      <h1>{active ? "Search threads" : "Archived threads"}</h1>
      <div className="archive-search">
        <Search aria-hidden />
        <SearchInput
          ref={input}
          aria-label="Search threads"
          placeholder="Search by title"
          value={query}
          onChange={(e) => setBrowse({ query: e.target.value, active })}
        />
      </div>
      <div className="archive-switch">
        <Button
          aria-pressed={!!active}
          onClick={() => setBrowse({ query, active: true })}
        >
          Active
        </Button>
        <Button aria-pressed={!active} onClick={() => setBrowse({ query })}>
          Archived
        </Button>
        {!loading && (
          <small role="status">
            {total} {total === 1 ? "thread" : "threads"}
          </small>
        )}
      </div>
      {result.errors.map((e) => (
        <ValidationMessage key={e.serverId}>
          {serverName(servers, e.serverId)} · {e.error.message}
        </ValidationMessage>
      ))}
      {loading ? (
        <Skeleton label="Searching threads…" rows={3} />
      ) : !rows.length && !result.errors.length ? (
        <div className="archive-empty">
          {query ? (
            <>
              <Search />
              <h2>No matching threads</h2>
              <Button
                variant="outlined"
                onClick={() => {
                  setBrowse({ query: "", active });
                  input.current?.focus();
                }}
              >
                Clear search
              </Button>
            </>
          ) : (
            <>
              <Archive />
              <h2>{active ? "No active threads" : "Archive is empty"}</h2>
            </>
          )}
        </div>
      ) : (
        rows.map(({ serverId, thread }) => {
          const title =
            thread.title || thread.native_title || "Untitled thread";
          const stamp = thread.archived_at ?? thread.updated_at;
          return (
            <div className="archive-result" key={serverId + "/" + thread.id}>
              <Button
                onClick={() =>
                  nav.open("core.thread", {
                    serverId,
                    params: { id: thread.id },
                  })
                }
              >
                <span>
                  <strong>{title}</strong>
                  <small>
                    {thread.cwd} · {serverName(servers, serverId)}
                  </small>
                </span>
                <time dateTime={stamp}>
                  {new Date(stamp).toLocaleDateString(undefined, {
                    month: "short",
                    day: "numeric",
                  })}
                </time>
                <ChevronRight />
              </Button>
              {!active && (
                <Restore
                  target={{ serverId, id: thread.id }}
                  label={"Restore " + title}
                />
              )}
            </div>
          );
        })
      )}
      <ThreadPagination
        disabled={loading}
        page={page}
        count={count}
        change={change}
      />
    </section>
  );
}
