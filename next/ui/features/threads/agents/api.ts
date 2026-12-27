import type { RpcClient } from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";

export const agentActivity = {
  method: "core.agent.activity",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.activity,
};
