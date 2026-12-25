import type { RpcClient } from "@tariboy/client";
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
  id: string,
  current: CoreThreadGetResult | undefined,
  paused: boolean,
  rejected: boolean,
) {
  const rpc = useRpcClient(serverId);
  let source = sources.get(rpc);
  if (!source) {
    source = createCoreClient(rpc).core.thread;
    sources.set(rpc, source);
  }
  return useConversation(
    { serverId, profileId, id, current, paused, rejected },
    source,
  );
}
