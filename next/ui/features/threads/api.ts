import type { RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  version,
  type CoreThreadGetResult,
} from "@tariboy/core-client";
import { createContext, useEffect } from "react";
import { type Notification, usePreference } from "@tariboy/ui-sdk";
export { serverName } from "@tariboy/ui-sdk";

export const ThreadNotifications = createContext<
  ((value: Notification) => () => void) | undefined
>(undefined);

export const threadGet = {
  method: "core.thread.get",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.get,
};
export const threadPending = {
  method: "core.thread.pending",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.pending,
};
export const threadPage = {
  method: "core.thread.page",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.page,
};
export const archiveVersion = "1.11.0";
export const archivedPage = { ...threadPage, version: archiveVersion };
export const threadArchive = {
  method: "core.thread.archive",
  version: archiveVersion,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.archive,
};
export const threadRestore = {
  method: "core.thread.restore",
  version: archiveVersion,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.restore,
};
export const threadList = {
  method: "core.thread.list",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.list,
};
export const threadCreate = {
  method: "core.thread.create",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.create,
};
export const harnessList = {
  method: "core.harness.list",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.harness.list,
};
export const harnessInspect = {
  method: "core.harness.inspect",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.harness.inspect,
};

export const threadCancel = {
  method: "core.thread.cancel",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.cancel,
};

export function useSeen(
  serverId: string,
  thread: CoreThreadGetResult,
  active = false,
) {
  const revision = thread.updated_at + " " + thread.status;
  const [seen, mark] = usePreference<string | undefined>(
    "seen/" + thread.id,
    undefined,
    { scope: "server", serverId },
  );
  useEffect(() => {
    if (!seen || (active && seen !== revision)) mark(revision);
  }, [seen, active, revision]);
  return !seen || seen === revision;
}

export function matchesThread(thread: CoreThreadGetResult, filter: string) {
  const q = filter.trim().toLowerCase();
  return (
    !q ||
    [thread.title, thread.native_title].some((title) =>
      title?.toLowerCase().includes(q),
    )
  );
}

export const threadRespond = {
  method: "core.thread.respond",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.respond,
};
export const threadUpdate = {
  method: "core.thread.update",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.update,
};
export const threadUnload = {
  method: "core.thread.unload",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.unload,
};
export const threadRemove = {
  method: "core.thread.remove",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.remove,
};
