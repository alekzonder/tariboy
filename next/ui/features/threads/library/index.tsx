import { useState } from "react";
import { LibraryBig } from "lucide-react";
import {
  Link,
  useWhileLoading,
  useApiAvailable,
  useConnection,
  useNavigation,
  usePreference,
  useQuery,
  useServers,
  useWorkspaceContext,
  serverName,
} from "@tariboy/ui-sdk";
import { Button, Select, Skeleton } from "@tariboy/design-system";
import { ActionError } from "../permissions";
import { threadList } from "../api";
import { libraryList, libraryVersion } from "./api";
import { Catalog } from "./catalog";
import "./library.css";

const requirement = { api: "core", version: libraryVersion };
function useDirectory(serverId: string) {
  return usePreference("library/workingDirectory", "", {
    scope: "server",
    serverId,
    draft: true,
  });
}

export function LibraryLink({ cwd }: { cwd?: string }) {
  const { serverId, screen } = useWorkspaceContext();
  const available = useServers(requirement);
  const id = serverId
    ? available.find((s) => s.id === serverId)?.id
    : available[0]?.id;
  const [, choose] = useDirectory(id ?? "");
  return id ? (
    <Link
      screen="core.library"
      serverId={id}
      className="item studio-search"
      aria-current={screen === "core.library" ? "page" : undefined}
      onClick={() => {
        if (cwd && serverId === id) choose(cwd);
      }}
    >
      <LibraryBig />
      Library
    </Link>
  ) : null;
}

export function LibraryScreen() {
  const { serverId } = useWorkspaceContext();
  return <Library serverId={serverId!} />;
}

export function Library({ serverId }: { serverId: string }) {
  const servers = useServers();
  const available = useApiAvailable({ ...requirement, serverId });
  const { profileId, status } = useConnection(serverId);
  const nav = useNavigation();
  const server = serverName(servers, serverId);
  const picker = (
    <Select
      aria-label="Library server"
      value={serverId}
      onChange={(e) => nav.open("core.library", { serverId: e.target.value })}
      options={servers.map((s) => ({
        value: s.id,
        label: serverName(servers, s.id),
      }))}
    />
  );
  const online = status === "connected";
  return (
    <section className="lib" aria-label="Library">
      {available && online ? (
        <ServerCatalog
          key={JSON.stringify([serverId, profileId])}
          serverId={serverId}
          picker={picker}
        />
      ) : (
        <>
          <div className="lib-top">
            <h1>Library</h1>
            {picker}
          </div>
          <p role="status">
            {online
              ? "Library requires Core API 1.13 or later."
              : server + " is offline. Reconnect to browse Library."}
          </p>
        </>
      )}
    </section>
  );
}
function ServerCatalog({
  serverId,
  picker,
}: {
  serverId: string;
  picker: React.ReactNode;
}) {
  const [cwd, chooseDirectory] = useDirectory(serverId);
  const [reload, setReload] = useState(0);
  const refresh = () => setReload((n) => n + 1);
  const query = useQuery(
    libraryList,
    { cwd: cwd || undefined, reload },
    { serverId },
  );
  const { error } = query;
  const data = useWhileLoading(serverId, query.data, query.isLoading);
  const threads = useQuery(threadList, { scope: "active" }, { serverId });
  const servers = useServers();
  if (error)
    return (
      <>
        <div className="lib-top">
          <h1>Library</h1>
          {picker}
        </div>
        <ActionError server={serverName(servers, serverId)} error={error} />
        <Button onClick={refresh}>Retry</Button>
      </>
    );
  if (!data) return <Skeleton label="Loading Library…" />;
  return (
    <Catalog
      {...data}
      serverId={serverId}
      picker={picker}
      cwd={cwd}
      chooseDirectory={chooseDirectory}
      refresh={refresh}
      threads={threads.data ?? []}
      threadsError={threads.error}
    />
  );
}
