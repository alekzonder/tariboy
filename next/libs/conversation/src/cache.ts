import { createConversation, type ConversationSource } from "./store.ts";

type Store = ReturnType<typeof createConversation>;
const stores = new WeakMap<ConversationSource, Map<string, Store>>();
const limit = 4 * 1024 * 1024;

export function conversation(
  source: ConversationSource,
  key: string,
  id: string,
) {
  let cache = stores.get(source);
  if (!cache) stores.set(source, (cache = new Map()));
  let store = cache.get(key);
  if (!store) {
    store = createConversation(id, source, () => trim(cache!));
    cache.set(key, store);
  } else if (!store.active()) {
    cache.delete(key);
    cache.set(key, store);
  }
  return store;
}

function trim(cache: Map<string, Store>) {
  let bytes = 0;
  for (const [key, store] of Array.from(cache).reverse()) {
    if (store.active()) continue;
    bytes += store.bytes() + key.length * 2;
    if (bytes > limit) cache.delete(key);
  }
}
