import type { RpcClient } from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import type { Server } from "@tariboy/ui-sdk";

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

export function serverName(servers: Server[], id: string) {
  const match = servers.find((s) => s.id === id);
  if (!match) return id;
  return servers.some((s) => s.name === match.name && s.id !== id)
    ? match.name + " (" + match.url + ")"
    : match.name;
}

export const threadCancel = {
  method: "core.thread.cancel",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.cancel,
};
