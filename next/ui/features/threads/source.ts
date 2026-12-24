import { RpcError, type RpcClient } from "@tariboy/client";
import { createCoreClient } from "@tariboy/core-client";
import type { ConversationSource } from "@tariboy/conversation";
import { useRpcClient } from "@tariboy/ui-sdk";

const sources = new WeakMap<RpcClient, ConversationSource>();
export function useThreadSource(serverId: string) {
  const rpc = useRpcClient(serverId);
  let source = sources.get(rpc);
  if (!source) {
    source = createCoreClient(rpc).core.thread;
    sources.set(rpc, source);
  }
  return source;
}

export function rejected(error: unknown) {
  if (!(error instanceof RpcError)) return false;
  const data = error.data;
  const diagnostic =
    data && typeof data === "object" && "error" in data
      ? data.error
      : undefined;
  const code =
    diagnostic && typeof diagnostic === "object" && "code" in diagnostic
      ? diagnostic.code
      : undefined;
  return (
    code === "thread.busy" ||
    code === "thread.lost" ||
    error.code === -32602 ||
    error.code === -32003 ||
    [
      "Session busy",
      "harness rejected request",
      "invalid session configuration or input",
      "unsupported harness operation or setting",
    ].includes(error.message)
  );
}
