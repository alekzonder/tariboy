"use client";
import { useSyncExternalStore } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import type { ConversationSource } from "./store.ts";
import { conversation } from "./cache.ts";
export type { ConversationSource } from "./store.ts";
export type { ConversationItem } from "./reconcile.ts";

type Ref = {
  serverId: string;
  profileId: string;
  id: string;
  current?: CoreThreadGetResult;
};

export function useConversation(
  { serverId, profileId, id, current }: Ref,
  source: ConversationSource,
) {
  const key = JSON.stringify([serverId, profileId, id]);
  const store = conversation(source, key, id);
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
    reading: store.reading,
    send: store.send,
    dismiss: store.dismiss,
  };
}
