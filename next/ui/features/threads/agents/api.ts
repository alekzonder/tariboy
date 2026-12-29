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

export const iterationList = {
  method: "core.iteration.list",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.list,
};
export const iterationGet = {
  method: "core.iteration.get",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.get,
};
export const iterationHistory = {
  method: "core.iteration.history",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.history,
};
export const iterationLogs = {
  method: "core.iteration.logs",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.logs,
};
export const iterationOutput = {
  method: "core.iteration.output",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.output,
};
export const iterationStart = {
  method: "core.iteration.start",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.start,
};
export const iterationCancel = {
  method: "core.iteration.cancel",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.cancel,
};
export const iterationRespond = {
  method: "core.iteration.respond",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.iteration.respond,
};
export const agentStart = {
  method: "core.agent.start",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.start,
};
export const agentStop = {
  method: "core.agent.stop",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.agent.stop,
};
export const agentReset = {
  method: "core.agent.session.reset",
  version,
  bind: (client: RpcClient) =>
    createCoreClient(client).core.agent.session.reset,
};

export const threadFork = {
  method: "core.thread.fork",
  version,
  bind: (client: RpcClient) => createCoreClient(client).core.thread.fork,
};
