import { CompatibilityError, RpcError, type RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  type CoreThreadGetResult,
} from "@tariboy/core-client";
import {
  useConversation,
  type ConversationSource,
} from "@tariboy/conversation";
import { useRpcClient } from "@tariboy/ui-sdk";

const sources = new WeakMap<RpcClient, ConversationSource>();
export function useThreadConversation(
  serverId: string,
  profileId: string,
  current: CoreThreadGetResult,
) {
  const rpc = useRpcClient(serverId);
  let source = sources.get(rpc);
  if (!source) {
    source = createCoreClient(rpc).core.thread;
    sources.set(rpc, source);
  }
  return useConversation(
    { serverId, profileId, id: current.id, current },
    source,
  );
}

export function rejected(error: unknown) {
  if (error instanceof CompatibilityError) return true;
  if (error instanceof RangeError)
    return error.message === "Too many pending calls";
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
    [-32601, -32602, -32003, -32005].includes(error.code) ||
    [
      "Session busy",
      "harness rejected request",
      "invalid session configuration or input",
      "unsupported harness operation or setting",
    ].includes(error.message)
  );
}
