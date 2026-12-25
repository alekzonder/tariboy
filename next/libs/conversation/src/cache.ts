import {
  createConversation,
  type ConversationSource,
  type Delivery,
} from "./store.ts";

type Store = ReturnType<typeof createConversation>;
type Cache = { stores: Map<string, Store>; failed: Map<string, Delivery> };
const caches = new WeakMap<ConversationSource, Cache>();
const limit = 4 * 1024 * 1024;

export function conversation(
  source: ConversationSource,
  key: string,
  id: string,
) {
  let cache = caches.get(source);
  if (!cache)
    caches.set(source, (cache = { stores: new Map(), failed: new Map() }));
  const { stores, failed } = cache;
  let store = stores.get(key);
  if (!store) {
    store = createConversation(id, source, () => trim(cache!), failed.get(key));
    failed.delete(key);
    stores.set(key, store);
  } else if (!store.active()) {
    stores.delete(key);
    stores.set(key, store);
  }
  return store;
}

export function forget(source: ConversationSource, key: string) {
  const cache = caches.get(source);
  cache?.stores.delete(key);
  cache?.failed.delete(key);
}

function trim({ stores, failed }: Cache) {
  let bytes = 0;
  for (const [key, store] of Array.from(stores).reverse()) {
    if (store.active()) continue;
    bytes += store.bytes() + key.length * 2;
    if (bytes <= limit) continue;
    const { delivery } = store.snapshot();
    if (delivery) failed.set(key, delivery);
    stores.delete(key);
  }
}
