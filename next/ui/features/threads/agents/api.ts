import type { RpcClient } from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";

export const agentActivity = {
  method: "core.agent.activity",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.activity,
};

export const agentCreate = {
  method: "core.agent.create",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.create,
};
export const agentUpdate = {
  method: "core.agent.update",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.update,
};
export const imageList = {
  method: "core.image.list",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.image.list,
};
export const imageInspect = {
  method: "core.image.inspect",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.image.inspect,
};
