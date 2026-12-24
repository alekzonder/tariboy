"use client";
import { useSyncExternalStore } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { createConversation, type ConversationSource } from "./store.ts";
export type { ConversationSource, ConversationItem } from "./store.ts";

type Ref = {
  serverId: string;
  profileId: string;
  id: string;
  current?: CoreThreadGetResult;
};
type Store = ReturnType<typeof createConversation>;
const stores = new WeakMap<ConversationSource, Map<string, Store>>();

export function useConversation(
  { serverId, profileId, id, current }: Ref,
  source: ConversationSource,
) {
  const key = JSON.stringify([serverId, profileId, id]);
  let cache = stores.get(source);
  if (!cache) stores.set(source, (cache = new Map()));
  let store = cache.get(key);
  if (!store) {
    store = createConversation(id, source);
    cache.set(key, store);
    for (const [old, item] of cache) {
      if (cache.size <= 8) break;
      if (!item.active() && old !== key) cache.delete(old);
    }
  }
  const state = useSyncExternalStore(
    store.subscribe,
    store.snapshot,
    store.snapshot,
  );
  // The list watch stays current even when the initial history read is slow.
  const thread = current ?? state.thread;
  return {
    ...state,
    activeTurn:
      thread?.run_id && thread.request_id
        ? { id, run_id: thread.run_id, request_id: thread.request_id }
        : undefined,
    permissions: thread?.permissions ?? [],
    send: store.send,
    dismiss: store.dismiss,
  };
}
