import { compatible, type RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  type CoreThreadGetResult,
} from "@tariboy/core-client";
import {
  useConversation,
  type ConversationSource,
} from "@tariboy/conversation";
import { useConnection, useRpcClient } from "@tariboy/ui-sdk";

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
  const { apis } = useConnection(serverId);
  let source = sources.get(rpc);
  const paged = compatible(apis?.core, "1.14.0");
  if (!source || (apis?.core && !!source.historyPage !== paged)) {
    const thread = createCoreClient(rpc).core.thread;
    source = paged ? thread : { ...thread, historyPage: undefined };
    sources.set(rpc, source);
  }
  return useConversation(
    { serverId, profileId, id, current, paused, rejected },
    source,
  );
}
