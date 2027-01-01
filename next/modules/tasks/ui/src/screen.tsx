import { useSyncExternalStore } from "react";
import { ListChecks } from "lucide-react";
import { version } from "@tariboy/tasks-client";
import {
  Link,
  useApiAvailable,
  useConnection,
  useNavigation,
  useServers,
  useWorkspaceContext,
  serverName,
} from "@tariboy/ui-sdk";
import { Select } from "@tariboy/design-system";
import { Workspace } from "./workspace";
import "./screen.css";

const requirement = { api: "tasks", version };
const screen = "tasks.queue";
// The host mounts the mobile rail only while its drawer is open.
let rail: HTMLDivElement | null = null;
const listeners = new Set<() => void>();
function mount(node: HTMLDivElement | null) {
  rail = node;
  for (const notify of listeners) notify();
}
function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}
export function TasksLink() {
  const context = useWorkspaceContext();
  const available = useServers(requirement);
  const id =
    available.find((s) => s.id === context.serverId)?.id ?? available[0]?.id;
  const current = context.screen === screen;
  return id ? (
    <>
      <Link
        className="item studio-search"
        screen={screen}
        serverId={id}
        aria-current={current ? "page" : undefined}
      >
        <ListChecks aria-hidden />
        Tasks
      </Link>
      {current && (
        <div className="tasks-demo work-ledger tasks-rail" ref={mount} />
      )}
    </>
  ) : null;
}
export function TasksScreen() {
  const { serverId: id } = useWorkspaceContext();
  const serverId = id!;
  const servers = useServers();
  const available = useApiAvailable({ ...requirement, serverId });
  const { profileId, status } = useConnection(serverId);
  const online = status === "connected";
  const nav = useNavigation();
  const server = serverName(servers, serverId);
  const sidebar = useSyncExternalStore(subscribe, () => rail);
  const picker =
    servers.length > 1 ? (
      <Select
        aria-label="Tasks server"
        value={serverId}
        onChange={(e) => nav.open(screen, { serverId: e.target.value })}
        options={servers.map((s) => ({
          value: s.id,
          label: serverName(servers, s.id),
        }))}
      />
    ) : null;
  return (
    <div className="tasks-demo work-ledger tasks-screen">
      {status === "signed-out" || (online && !available) ? (
        <div className="task-empty" role="status">
          {picker}
          <p>
            {server} ·{" "}
            {online
              ? "Enable Tasks API 1.3 or later on this server."
              : "Sign in to open Tasks."}
          </p>
        </div>
      ) : (
        <Workspace
          key={JSON.stringify([serverId, profileId])}
          server={server}
          serverId={serverId}
          sidebar={sidebar}
          picker={picker}
          online={online}
        />
      )}
    </div>
  );
}
