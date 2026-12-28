"use client";
import { useLayoutEffect, useSyncExternalStore } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import type { ConversationSource } from "./store.ts";
import { conversation, forget } from "./cache.ts";
export type { ConversationSource } from "./store.ts";
export type { ConversationItem } from "./reconcile.ts";

type Ref = {
  serverId: string;
  profileId: string;
  id: string;
  current?: CoreThreadGetResult;
  paused?: boolean;
  rejected?: boolean;
};

export function useConversation(
  { serverId, profileId, id, current, paused, rejected }: Ref,
  source: ConversationSource,
) {
  const key = JSON.stringify([serverId, profileId, id]);
  const store = conversation(source, key, id);
  useLayoutEffect(() => {
    if (rejected) forget(source, key);
  }, [source, key, rejected]);
  useLayoutEffect(() => store.watch(current), [store, current]);
  const state = useSyncExternalStore(
    paused ? store.observe : store.subscribe,
    store.snapshot,
    store.snapshot,
  );
  // The list watch stays current even when the initial history read is slow.
  const thread = state.confirmed ?? current ?? state.thread;
  return {
    ...state,
    thread,
    activeTurn:
      thread?.run_id && thread.request_id
        ? { id, run_id: thread.run_id, request_id: thread.request_id }
        : undefined,
    permissions: thread?.permissions ?? [],
    reading: store.reading,
    loadOlder:
      !paused && (state.older === "ready" || state.older === "retry")
        ? store.loadOlder
        : undefined,
    send: store.send,
    dismiss: store.dismiss,
  };
}
