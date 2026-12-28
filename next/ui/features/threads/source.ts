import { compatible, type RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  type CoreThreadGetResult,
  type SchemaCoreThreadEvent,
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
  if (!source) {
    const thread = createCoreClient(rpc).core.thread;
    source = thread;
    if (compatible(apis?.core, "1.14.0")) {
      source = {
        ...thread,
        history: async (params, options) => {
          const events: SchemaCoreThreadEvent[] = [];
          const seen = new Set<string>();
          let cursor: string | undefined;
          for (;;) {
            const page = await thread.historyPage(
              { ...params, cursor },
              options,
            );
            events.push(...(page.events ?? []));
            if (!page.next) return events;
            if (seen.has(page.next)) throw Error("Repeated history cursor");
            seen.add(page.next);
            cursor = page.next;
          }
        },
      };
    }
    sources.set(rpc, source);
  }
  return useConversation(
    { serverId, profileId, id, current, paused, rejected },
    source,
  );
}
